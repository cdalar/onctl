package providerfc

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestEgressRulesetOnRealNetwork applies egressRuleset to a real bridge and
// checks what a confined "VM" can and cannot reach. Network namespaces stand
// in for microVMs and veth pairs for their TAP devices (both are bridge
// ports, which is all the rules look at).
//
// It needs root, iproute2, nft and python3, and changes host networking, so
// it only runs with ONCTL_NFT_TEST=1. It is not run in CI.
func TestEgressRulesetOnRealNetwork(t *testing.T) {
	if os.Getenv("ONCTL_NFT_TEST") != "1" {
		t.Skip("set ONCTL_NFT_TEST=1 (as root) to run")
	}
	const (
		br, gw     = "onctltbr0", "10.77.0.1"
		vm1, vm1IP = "onctltvm1", "10.77.0.2"
		vm2, vm2IP = "onctltvm2", "10.77.0.3"
		tap1, tap2 = "onctlttap1", "onctlttap2"
		proxyPort  = 3128
	)
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	cleanup := func() {
		_ = exec.Command("nft", "delete", "table", "bridge", egressTable(tap1)).Run()
		for _, ns := range []string{vm1, vm2} {
			_ = exec.Command("ip", "netns", "del", ns).Run()
		}
		_ = exec.Command("ip", "link", "del", br).Run()
	}
	cleanup()
	t.Cleanup(cleanup)

	run("ip", "link", "add", br, "type", "bridge")
	run("ip", "addr", "add", gw+"/24", "dev", br)
	run("ip", "link", "set", br, "up")
	for _, v := range []struct{ ns, tap, ip string }{{vm1, tap1, vm1IP}, {vm2, tap2, vm2IP}} {
		run("ip", "netns", "add", v.ns)
		run("ip", "link", "add", v.tap, "type", "veth", "peer", "name", "eth0", "netns", v.ns)
		run("ip", "link", "set", v.tap, "master", br, "up")
		run("ip", "-n", v.ns, "addr", "add", v.ip+"/24", "dev", "eth0")
		run("ip", "-n", v.ns, "link", "set", "eth0", "up")
		run("ip", "-n", v.ns, "link", "set", "lo", "up")
	}
	mac1 := run("ip", "netns", "exec", vm1, "cat", "/sys/class/net/eth0/address")

	// Host listeners: the proxy port, and another port the VM must not reach.
	for _, port := range []int{proxyPort, 8080} {
		l, err := net.Listen("tcp", fmt.Sprintf("%s:%d", gw, port))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		go acceptForever(l)
	}
	// Listeners inside the VMs: vm1's "sshd", and a service on vm2.
	for _, l := range []struct{ ns string }{{vm1}, {vm2}} {
		port := map[string]string{vm1: "22", vm2: "80"}[l.ns]
		cmd := exec.Command("ip", "netns", "exec", l.ns, "python3", "-c",
			"import socket\ns=socket.socket();s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1);s.bind(('0.0.0.0',"+port+"));s.listen()\nwhile True: s.accept()[0].close()")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	}

	// connect reports whether a TCP connection from ns (bound to src, if
	// set) to addr succeeds within a second.
	connect := func(ns, src, addr string) bool {
		host, port, _ := net.SplitHostPort(addr)
		py := fmt.Sprintf("import socket\ns=socket.socket();s.settimeout(1)\nif %q: s.bind((%q,0))\ns.connect((%q,%s))", src, src, host, port)
		args := []string{"python3", "-c", py}
		if ns != "" {
			args = append([]string{"ip", "netns", "exec", ns}, args...)
		}
		return exec.Command(args[0], args[1:]...).Run() == nil
	}
	udp53 := func(ns string) bool {
		// A UDP "connection" can't show reachability; ask for a reply from
		// a listener on the host instead.
		l, err := net.ListenPacket("udp", gw+":53")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Close() }()
		go func() {
			buf := make([]byte, 64)
			n, from, err := l.ReadFrom(buf)
			if err == nil {
				_, _ = l.WriteTo(buf[:n], from)
			}
		}()
		py := fmt.Sprintf("import socket\ns=socket.socket(socket.AF_INET,socket.SOCK_DGRAM);s.settimeout(1);s.sendto(b'q',(%q,53));s.recvfrom(64)", gw)
		return exec.Command("ip", "netns", "exec", ns, "python3", "-c", py).Run() == nil
	}

	// Before the rules: everything is reachable, so the checks below can
	// fail only because of the rules.
	if !connect(vm1, "", gw+":8080") || !connect(vm1, "", vm2IP+":80") || !udp53(vm1) {
		t.Fatal("test network is broken before any rules are applied")
	}

	if err := (LinuxNetworkManager{}).RestrictEgress(tap1, mac1, vm1IP, gw, proxyPort); err != nil {
		t.Fatal(err)
	}
	// Applying twice replaces the rules instead of failing or duplicating.
	if err := (LinuxNetworkManager{}).RestrictEgress(tap1, mac1, vm1IP, gw, proxyPort); err != nil {
		t.Fatal(err)
	}

	checks := []struct {
		name string
		ok   bool
		want bool
	}{
		{"VM reaches the proxy port", connect(vm1, "", fmt.Sprintf("%s:%d", gw, proxyPort)), true},
		{"host reaches the VM's sshd", connect("", "", vm1IP+":22"), true},
		{"VM reaches another host port", connect(vm1, "", gw+":8080"), false},
		{"VM reaches another VM", connect(vm1, "", vm2IP+":80"), false},
		{"another VM reaches the VM", connect(vm2, "", vm1IP+":22"), false},
		{"VM resolves DNS on the host", udp53(vm1), false},
		{"unconfined VM is unaffected", connect(vm2, "", gw+":8080"), true},
	}
	for _, c := range checks {
		if c.ok != c.want {
			t.Errorf("%s: got %v, want %v", c.name, c.ok, c.want)
		}
	}

	// One-way traffic into the VM from another VM (no reply needed, so the
	// from_vm rules alone would not stop it).
	if udpDelivered(t, vm2, vm1, vm1IP) {
		t.Error("another VM delivered a UDP datagram to the VM")
	}

	// Spoofing: another source IP, then another MAC, both to the proxy port.
	// The host is given a neighbour entry for the spoofed address, as if its
	// cache held one, so only the source-IP rule (not ARP) can stop it.
	run("ip", "-n", vm1, "addr", "add", "10.77.0.9/24", "dev", "eth0")
	run("ip", "neigh", "replace", "10.77.0.9", "lladdr", mac1, "dev", br, "nud", "permanent")
	if connect(vm1, "10.77.0.9", fmt.Sprintf("%s:%d", gw, proxyPort)) {
		t.Error("VM reached the proxy from a spoofed source IP")
	}
	run("ip", "-n", vm1, "link", "set", "eth0", "address", "02:00:00:00:00:99")
	if connect(vm1, "", fmt.Sprintf("%s:%d", gw, proxyPort)) {
		t.Error("VM reached the proxy from a spoofed MAC")
	}

	if err := (LinuxNetworkManager{}).RemoveEgressRestriction(tap1); err != nil {
		t.Fatal(err)
	}
	if err := (LinuxNetworkManager{}).RemoveEgressRestriction(tap1); err != nil {
		t.Fatalf("removing twice: %v", err)
	}
}

// udpDelivered reports whether a datagram sent from ns to dstIP arrives at a
// listener in dstNS.
func udpDelivered(t *testing.T, ns, dstNS, dstIP string) bool {
	t.Helper()
	recv := exec.Command("ip", "netns", "exec", dstNS, "python3", "-c",
		"import socket,sys\ns=socket.socket(socket.AF_INET,socket.SOCK_DGRAM);s.bind(('0.0.0.0',9999));s.settimeout(2)\ntry: s.recvfrom(64)\nexcept socket.timeout: sys.exit(1)")
	if err := recv.Start(); err != nil {
		t.Fatal(err)
	}
	send := fmt.Sprintf("import socket,time\ntime.sleep(0.5)\ns=socket.socket(socket.AF_INET,socket.SOCK_DGRAM)\nfor _ in range(3): s.sendto(b'x',(%q,9999))", dstIP)
	_ = exec.Command("ip", "netns", "exec", ns, "python3", "-c", send).Run()
	return recv.Wait() == nil
}

func acceptForever(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		_ = c.Close()
	}
}
