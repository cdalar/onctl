package offlinebundle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cdalar/onctl/internal/providerfc"
	"github.com/cdalar/onctl/pkg/harness"
	"github.com/klauspost/compress/zstd"
)

const proxyName = "sandbox-proxy"

// Where things go on the host. The images' are onctl.yaml's defaults
// (fc.kernelImage, fc.rootfsImage), the proxy's are providerfc's.
const (
	binDir      = "/usr/local/bin"
	imagesDir   = "/opt/fc/images"
	proxyConfig = "/etc/sandbox-proxy/config.yaml"
	proxyCA     = "/etc/sandbox-proxy/ca.crt"
	proxyUnit   = "/etc/systemd/system/sandbox-proxy.service"
	natName     = "onctl-nat"
	natRules    = "/etc/onctl/boxes-nat.nft"
	natUnit     = "/etc/systemd/system/onctl-nat.service"
)

// hostTools are the programs the fc provider and onctl agent run, and the
// Debian and the RHEL package each comes in.
var hostTools = []struct{ bin, deb, rpm string }{
	{"ip", "iproute2", "iproute"},
	{"mkfs.ext4", "e2fsprogs", "e2fsprogs"},
	{"debugfs", "e2fsprogs", "e2fsprogs"},
	{"resize2fs", "e2fsprogs", "e2fsprogs"},
	{"nft", "nftables", "nftables"},
	{"ssh", "openssh-client", "openssh-clients"},
	{"git", "git", "git"},
}

// proxyConfigYAML listens where onctl expects the proxy: the bridge's
// address and port 3128.
const proxyConfigYAML = `# Written by onctl host install, which doesn't overwrite it.
listen: 172.16.0.1:3128
audit_log: /var/log/sandbox-proxy/audit.jsonl
ca: # created when the proxy first starts; boxes trust ca.crt
  cert: /etc/sandbox-proxy/ca.crt
  key: /etc/sandbox-proxy/ca.key
sandboxes_dir: /run/sandbox-proxy/sandboxes.d # onctl writes one file per box
# Your own CA, when the Git server or the LLM has a certificate from one:
# upstream_ca: /etc/sandbox-proxy/internal-ca.pem
`

// proxyUnitFile makes the bridge, as onctl would for the first box, since
// the proxy can't listen on its address before it exists. /run/sandbox-proxy
// is kept over a restart: running boxes' policies are in it.
const proxyUnitFile = `# Written by onctl host install.
[Unit]
Description=Egress proxy for onctl's boxes
After=network.target

[Service]
ExecStartPre=/bin/sh -c 'ip link show fcbr0 >/dev/null 2>&1 || { ip link add name fcbr0 type bridge && ip addr add 172.16.0.1/24 dev fcbr0 && ip link set fcbr0 up; }'
ExecStart=/usr/local/bin/sandbox-proxy -config /etc/sandbox-proxy/config.yaml
Restart=always
RestartSec=2
ConfigurationDirectory=sandbox-proxy
LogsDirectory=sandbox-proxy
LogsDirectoryMode=0700
RuntimeDirectory=sandbox-proxy
RuntimeDirectoryMode=0700
RuntimeDirectoryPreserve=yes

[Install]
WantedBy=multi-user.target
`

// natRulesFile hides boxes behind the host's own address on their way out
// of the bridge. The first two lines make loading it again replace the
// table.
const natRulesFile = `# Written by onctl host install.
table ip onctl_nat
delete table ip onctl_nat
table ip onctl_nat {
	chain postrouting {
		type nat hook postrouting priority srcnat; policy accept;
		ip saddr 172.16.0.0/24 oifname != "fcbr0" masquerade
	}
}
`

// natUnitFile turns the host's forwarding on and loads natRulesFile, at
// every boot: neither outlives one.
const natUnitFile = `# Written by onctl host install.
[Unit]
Description=Internet access for onctl's boxes
After=network.target

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/sh -c 'echo 1 > /proc/sys/net/ipv4/ip_forward && nft -f /etc/onctl/boxes-nat.nft'
ExecStop=/bin/sh -c 'nft delete table ip onctl_nat'

[Install]
WantedBy=multi-user.target
`

// Installer installs a bundle on this host.
type Installer struct {
	// Root is put before every path; empty but in tests.
	Root string
	// AgentDir is where onctl looks for agents' binaries, HarnessDir for
	// harnesses it fetched.
	AgentDir, HarnessDir string
	Progress             io.Writer
	// LookPath and Run are exec's; variables for tests.
	LookPath func(string) (string, error)
	Run      func(ctx context.Context, name string, args ...string) error
}

// NewInstaller installs for real.
func NewInstaller(agentDir, harnessDir string, progress io.Writer) Installer {
	return Installer{AgentDir: agentDir, HarnessDir: harnessDir, Progress: progress, LookPath: exec.LookPath, Run: run}
}

func run(ctx context.Context, name string, args ...string) error {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (i Installer) say(format string, args ...any) {
	_, _ = fmt.Fprintf(i.Progress, format+"\n", args...)
}

// Install sets the host up from the bundle at path. The host and the whole
// bundle are checked first: a missing package or a damaged copy leaves the
// host as it was.
func (i Installer) Install(ctx context.Context, path, machine string) (Manifest, error) {
	if err := i.checkTools(); err != nil {
		return Manifest{}, err
	}
	i.say("Checking %s...", path)
	m, err := Verify(path)
	if err != nil {
		return m, err
	}
	if m.Arch != machine {
		return m, fmt.Errorf("the bundle is for %s, this host is %s", m.Arch, machine)
	}
	withProxy := m.Has(proxyName + packed)
	if withProxy {
		if _, err := os.Stat(i.Root + "/run/systemd/system"); err != nil {
			return m, errors.New("this host doesn't run systemd, which keeps the egress proxy running")
		}
	}

	rootfs := false
	_, err = walk(path, func(f File, r io.Reader) error {
		switch f.Kind {
		case KindBinary:
			return i.put(filepath.Join(i.Root+binDir, f.Name), r, 0o755)
		case KindAgent:
			return i.put(filepath.Join(i.AgentDir, f.Name), r, 0o755)
		case KindHarnesses:
			if err := harness.ExtractTar(r, i.HarnessDir); err != nil {
				return err
			}
			i.say("Installed the harnesses in %s", i.HarnessDir)
			return nil
		case KindKernel, KindImage:
			name := strings.TrimSuffix(f.Name, packed)
			if err := i.unpack(filepath.Join(i.Root+imagesDir, name), r, 0o644); err != nil {
				return err
			}
			switch {
			case f.Kind == KindKernel:
				return i.link(name, "vmlinux")
			case !rootfs:
				rootfs = true
				return i.link(name, "rootfs.ext4")
			}
			return nil
		}
		return fmt.Errorf("don't know how to install a %q", f.Kind)
	})
	if err != nil {
		return m, err
	}
	if withProxy {
		if err := i.openFirewall(ctx); err != nil {
			return m, err
		}
		return m, i.startProxy(ctx)
	}
	return m, nil
}

// openFirewall lets boxes reach the egress proxy through firewalld, which
// RHEL runs by default and which refuses them otherwise. The bridge gets a
// zone of its own with only the proxy's port open, so that boxes don't get
// what the host's default zone allows, such as ssh.
func (i Installer) openFirewall(ctx context.Context) error {
	if !i.firewalldRunning(ctx) {
		return nil
	}
	if err := i.Run(ctx, "firewall-cmd", "--permanent", "--get-zone-of-interface=fcbr0"); err == nil {
		i.say("Kept fcbr0's firewalld zone, which has to allow 3128/tcp")
		return nil
	}
	for _, args := range [][]string{
		{"--permanent", "--new-zone=onctl"},
		{"--permanent", "--zone=onctl", "--add-port=3128/tcp"},
		{"--permanent", "--zone=onctl", "--add-interface=fcbr0"},
		{"--reload"},
	} {
		if err := i.Run(ctx, "firewall-cmd", args...); err != nil {
			return err
		}
	}
	i.say("Opened firewalld for boxes to the egress proxy only (zone onctl: fcbr0, 3128/tcp)")
	return nil
}

func (i Installer) checkTools() error {
	var missing, debs, rpms []string
	for _, t := range hostTools {
		if _, err := i.LookPath(t.bin); err == nil {
			continue
		}
		missing = append(missing, t.bin)
		if len(debs) == 0 || debs[len(debs)-1] != t.deb {
			debs, rpms = append(debs, t.deb), append(rpms, t.rpm)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("this host has no %s. Install the packages from your own mirror or the installation media first (Debian/Ubuntu: apt-get install %s; RHEL: dnf install %s)", strings.Join(missing, ", "), strings.Join(debs, " "), strings.Join(rpms, " "))
}

// put writes r to path, replacing it whole: a program that is running keeps
// the file it was started from. A packed file is unpacked.
func (i Installer) put(path string, r io.Reader, mode os.FileMode) error {
	if strings.HasSuffix(path, packed) {
		return i.unpack(strings.TrimSuffix(path, packed), r, mode)
	}
	return i.replace(path, mode, func(f *os.File) error {
		_, err := io.Copy(f, r)
		return err
	})
}

// unpack writes the zstd stream r to path, unpacked.
func (i Installer) unpack(path string, r io.Reader, mode os.FileMode) error {
	zr, err := zstd.NewReader(r)
	if err != nil {
		return err
	}
	defer zr.Close()
	return i.replace(path, mode, func(f *os.File) error { return providerfc.CopySparse(f, zr) })
}

func (i Installer) replace(path string, mode os.FileMode, fill func(*os.File) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close(); _ = os.Remove(f.Name()) }()
	if err := fill(f); err != nil {
		return err
	}
	if err := f.Chmod(mode); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	i.say("Installed %s", path)
	return nil
}

// link points the default image's name at the one installed. A file that
// isn't a link is someone's own image, and stays.
func (i Installer) link(target, name string) error {
	path := filepath.Join(i.Root+imagesDir, name)
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink == 0 {
			i.say("Kept your own %s; to use the bundle's, point onctl.yaml at %s", path, filepath.Join(imagesDir, target))
			return nil
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return os.Symlink(target, path)
}

// startProxy runs the egress proxy as a service, and waits for its CA,
// which boxes have to trust.
func (i Installer) startProxy(ctx context.Context) error {
	if _, err := os.Stat(i.Root + proxyConfig); os.IsNotExist(err) {
		if err := i.put(i.Root+proxyConfig, strings.NewReader(proxyConfigYAML), 0o644); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		i.say("Kept %s", proxyConfig)
	}
	if err := i.put(i.Root+proxyUnit, strings.NewReader(proxyUnitFile), 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", proxyName}, {"restart", proxyName}} {
		if err := i.Run(ctx, "systemctl", args...); err != nil {
			return err
		}
	}
	for range 20 {
		if _, err := os.Stat(i.Root + proxyCA); err == nil {
			if err := i.Run(ctx, "systemctl", "is-active", "--quiet", proxyName); err == nil {
				i.say("The egress proxy is running (systemctl status %s)", proxyName)
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return fmt.Errorf("the egress proxy didn't start: see journalctl -u %s", proxyName)
}

// InstallMissing sets the host up as Install does, but downloads from src
// what the host lacks, and leaves alone what it has: Firecracker, the
// egress proxy, the kernel, and image as the default box image.
func (i Installer) InstallMissing(ctx context.Context, src Sources, image string) error {
	if err := i.checkTools(); err != nil {
		return err
	}
	if _, err := os.Stat(i.Root + "/run/systemd/system"); err != nil {
		return errors.New("this host doesn't run systemd, which keeps the egress proxy running")
	}
	images := i.Root + imagesDir
	if err := os.MkdirAll(images, 0o755); err != nil {
		return err
	}
	// Beside the images, which are large: /tmp may be memory.
	work, err := os.MkdirTemp(images, ".download-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(work) }()

	binaries := []struct{ name, version, url, sum, member string }{
		{"firecracker", firecrackerVersion, src.Firecracker, src.FirecrackerSHA256, "release-" + firecrackerVersion + "-" + Arch + "/firecracker-" + firecrackerVersion + "-" + Arch},
		{proxyName, sandboxProxyVersion, src.SandboxProxy, src.SandboxProxySHA256, proxyName},
	}
	for _, b := range binaries {
		path := filepath.Join(i.Root+binDir, b.name)
		if _, err := os.Stat(path); err == nil {
			continue
		}
		// A Firecracker of the operator's own, elsewhere, is theirs to keep.
		if _, err := i.LookPath(b.name); err == nil {
			continue
		}
		i.say("Downloading %s %s...", b.name, b.version)
		tgz, bin := filepath.Join(work, b.name+".tgz"), filepath.Join(work, b.name)
		if err := download(ctx, b.url, tgz, b.sum); err != nil {
			return err
		}
		if err := extract(tgz, b.member, bin); err != nil {
			return err
		}
		if err := i.putFile(path, bin); err != nil {
			return err
		}
	}

	catalog := providerfc.CatalogLister{BaseURL: src.Catalog}
	for _, f := range []struct{ link, name, kind, ext string }{
		{"vmlinux", kernelImage, "kernel", ".vmlinux"},
		{"rootfs.ext4", image, "rootfs", ".ext4"},
	} {
		// Stat follows the link: one that points nowhere is missing too.
		if _, err := os.Stat(filepath.Join(images, f.link)); err == nil {
			continue
		}
		img, err := catalog.Image(ctx, f.name)
		if err != nil {
			return err
		}
		if img.Kind != f.kind {
			return fmt.Errorf("%s is a %s, not a %s", f.name, img.Kind, f.kind)
		}
		i.say("Downloading %s...", f.name)
		zst := filepath.Join(work, f.name+packed)
		if err := download(ctx, img.URL, zst, ""); err != nil {
			return err
		}
		// The catalog's checksum is of the unpacked image.
		if err := checkUnpacked(zst, img.SHA256); err != nil {
			return fmt.Errorf("%s: %w", img.URL, err)
		}
		in, err := os.Open(zst)
		if err != nil {
			return err
		}
		err = i.unpack(filepath.Join(images, f.name+f.ext), in, 0o644)
		_ = in.Close()
		if err != nil {
			return err
		}
		if err := i.link(f.name+f.ext, f.link); err != nil {
			return err
		}
	}
	if err := i.openFirewall(ctx); err != nil {
		return err
	}
	if err := i.startProxy(ctx); err != nil {
		return err
	}
	return i.routeBoxes(ctx)
}

// routeBoxes gives boxes the host's internet access: a box that isn't
// behind the egress proxy has no network at all otherwise, since nothing
// forwards what it sends. A host set up from a bundle has no internet
// access to give, so only InstallMissing does this. Where firewalld runs
// the bridge's zone lets boxes reach the proxy only, and that is kept.
func (i Installer) routeBoxes(ctx context.Context) error {
	if i.firewalldRunning(ctx) {
		i.say("firewalld is running, so boxes reach only the egress proxy (--egress proxy), not the internet")
		return nil
	}
	if err := i.put(i.Root+natRules, strings.NewReader(natRulesFile), 0o644); err != nil {
		return err
	}
	if err := i.put(i.Root+natUnit, strings.NewReader(natUnitFile), 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", natName}, {"restart", natName}} {
		if err := i.Run(ctx, "systemctl", args...); err != nil {
			return err
		}
	}
	i.say("Boxes reach the internet through this host (systemctl status %s)", natName)
	return nil
}

// putFile installs the program at src as path.
func (i Installer) putFile(path, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	return i.put(path, in, 0o755)
}
