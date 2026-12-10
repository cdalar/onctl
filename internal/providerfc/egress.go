package providerfc

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// egressTable is the nftables table holding one microVM's egress rules. One
// table per VM, so adding and removing a VM's rules never touches another's.
func egressTable(tap string) string {
	return "onctl_egress_" + tap
}

// egressRuleset returns the nft script that confines the microVM behind tap
// to sandbox-proxy. It is a bridge-family table, so it sees frames per TAP
// port before the host routes them:
//
//   - frames from the VM with another MAC or IPv4 source are dropped, so
//     the VM cannot pose as another sandbox (sandbox-proxy can identify
//     sandboxes by source IP);
//   - the VM may reach only the proxy port on the bridge address, and send
//     replies from its sshd to the host (onctl reaches VMs over SSH);
//   - everything else from the VM is dropped: the internet, DNS, other VMs,
//     IPv6;
//   - frames bridged to the VM from other VMs are dropped. Host-originated
//     traffic (SSH from the host, proxy replies) is not bridged and passes.
func egressRuleset(tap, mac, ip, gateway string, proxyPort int) string {
	t, i := egressTable(tap), fmt.Sprintf("iifname %q", tap)
	return fmt.Sprintf(`table bridge %[1]s {
	chain from_vm {
		type filter hook prerouting priority -200; policy accept;
		%[2]s ether saddr != %[3]s drop
		%[2]s ether type arp arp saddr ip != %[4]s drop
		%[2]s ether type arp accept
		%[2]s ether type ip ip saddr != %[4]s drop
		%[2]s ip daddr %[5]s tcp dport %[6]d accept
		%[2]s ip daddr %[5]s tcp sport 22 accept
		%[2]s drop
	}
	chain to_vm {
		type filter hook forward priority -200; policy accept;
		oifname %[7]q ether type arp accept
		oifname %[7]q drop
	}
}
`, t, i, strings.ToLower(mac), ip, gateway, proxyPort, tap)
}

// RestrictEgress replaces any existing egress rules for tap with the ones
// from egressRuleset, atomically (nft applies a script as one transaction).
func (LinuxNetworkManager) RestrictEgress(tap, mac, ip, gateway string, proxyPort int) error {
	script := egressRuleset(tap, mac, ip, gateway, proxyPort)
	if tableExists(egressTable(tap)) {
		script = fmt.Sprintf("delete table bridge %s\n", egressTable(tap)) + script
	}
	cmd := exec.Command("nft", "-f", "-")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("nft: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// RemoveEgressRestriction deletes tap's egress rules. No rules is not an
// error.
func (LinuxNetworkManager) RemoveEgressRestriction(tap string) error {
	if !tableExists(egressTable(tap)) {
		return nil
	}
	if out, err := exec.Command("nft", "delete", "table", "bridge", egressTable(tap)).CombinedOutput(); err != nil {
		return fmt.Errorf("nft delete table: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func tableExists(table string) bool {
	return exec.Command("nft", "list", "table", "bridge", table).Run() == nil
}

// guestCABundle is where Debian-family images keep the system CA bundle that
// OpenSSL, curl, git and (through the env below) Node and Python read.
const guestCABundle = "/etc/ssl/certs/ca-certificates.crt"

// ConfigureEgress makes the guest at rootfsPath trust caPEM and send its
// traffic to proxyURL, editing the image offline with debugfs:
//
//   - caPEM is appended to the system CA bundle, and also written to
//     /usr/local/share/ca-certificates so a later update-ca-certificates
//     run in the guest keeps it;
//   - /etc/environment (read by PAM for every SSH session) gets the proxy
//     and CA variables the common tools read.
func (DebugfsRootfsPreparer) ConfigureEgress(rootfsPath string, caPEM []byte, proxyURL string) error {
	bundle, err := readDebugfsFile(rootfsPath, guestCABundle)
	if err != nil {
		return fmt.Errorf("read guest CA bundle: %w", err)
	}
	if len(bundle) == 0 {
		// Writing only our CA would make the guest distrust every real site.
		return fmt.Errorf("guest image has no CA bundle at %s (install ca-certificates in the image)", guestCABundle)
	}
	env, err := readDebugfsFile(rootfsPath, "/etc/environment") // missing: nil, created below
	if err != nil {
		return fmt.Errorf("read guest /etc/environment: %w", err)
	}
	env = append(env, []byte(egressEnvironment(proxyURL))...)

	files := map[string][]byte{
		"bundle": append(withNewline(bundle), withNewline(caPEM)...),
		"ca":     caPEM,
		"env":    env,
	}
	tmp := map[string]string{}
	for name, content := range files {
		f, err := os.CreateTemp("", "onctl-egress-"+name+"-*")
		if err != nil {
			return err
		}
		defer func() { _ = os.Remove(f.Name()) }()
		if _, err := f.Write(content); err != nil {
			_ = f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		tmp[name] = f.Name()
	}
	script := fmt.Sprintf(
		"rm %[1]s\nwrite %[2]s %[1]s\nsif %[1]s mode 0100644\n"+
			"mkdir /usr\nmkdir /usr/local\nmkdir /usr/local/share\nmkdir /usr/local/share/ca-certificates\n"+
			"rm /usr/local/share/ca-certificates/sandbox-proxy.crt\nwrite %[3]s /usr/local/share/ca-certificates/sandbox-proxy.crt\nsif /usr/local/share/ca-certificates/sandbox-proxy.crt mode 0100644\n"+
			"rm /etc/environment\nwrite %[4]s /etc/environment\nsif /etc/environment mode 0100644\n",
		guestCABundle, tmp["bundle"], tmp["ca"], tmp["env"],
	)
	if err := runDebugfsScript(rootfsPath, script); err != nil {
		return err
	}
	// debugfs exits 0 even when a command in the script fails, so check
	// that each file now holds what was written.
	for path, name := range map[string]string{
		guestCABundle: "bundle",
		"/usr/local/share/ca-certificates/sandbox-proxy.crt": "ca",
		"/etc/environment": "env",
	} {
		got, err := readDebugfsFile(rootfsPath, path)
		if err != nil {
			return err
		}
		if string(got) != string(files[name]) {
			return fmt.Errorf("writing %s into the guest image failed", path)
		}
	}
	return nil
}

// egressEnvironment is the /etc/environment block for a guest behind
// sandbox-proxy. Both spellings of the proxy variables, since tools differ
// in which they read. The CA variables point at the system bundle, which
// includes the proxy CA, so tools that bring their own roots (Node,
// Python requests) trust it too.
func egressEnvironment(proxyURL string) string {
	var b strings.Builder
	b.WriteString("# onctl: egress through sandbox-proxy\n")
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		fmt.Fprintf(&b, "%s=%s\n", k, proxyURL)
	}
	for _, k := range []string{"NO_PROXY", "no_proxy"} {
		fmt.Fprintf(&b, "%s=localhost,127.0.0.1\n", k)
	}
	for _, k := range []string{"SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS", "REQUESTS_CA_BUNDLE", "GIT_SSL_CAINFO"} {
		fmt.Fprintf(&b, "%s=%s\n", k, guestCABundle)
	}
	return b.String()
}

func withNewline(b []byte) []byte {
	if len(b) > 0 && b[len(b)-1] != '\n' {
		return append(b, '\n')
	}
	return b
}
