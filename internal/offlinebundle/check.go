package offlinebundle

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/cdalar/onctl/internal/providerfc"
)

// Checks is what an install puts or needs on a host besides what
// providerfc.HostChecks asks: the packages, and the egress proxy that
// agents' boxes are kept behind, and the internet access of boxes that
// aren't behind it, which a host can do without. Nothing is changed.
func (i Installer) Checks(ctx context.Context) []providerfc.HostCheck {
	const install = "sudo onctl host install"
	checks := []providerfc.HostCheck{
		{Name: "packages", About: "the system tools onctl calls (ip, nft, mkfs, ssh, git)"},
		{Name: "egress proxy", About: "sandbox-proxy, the only way out for boxes under --egress proxy"},
		{Name: "firewall", About: "no firewall between boxes and the egress proxy", Fix: install},
		{Name: "internet for boxes", About: "boxes outside the proxy reach the internet through this host", Fix: "off, and optional: " + install + " turns it on", Optional: true},
	}
	if err := i.checkTools(); err != nil {
		checks[0].Problem, checks[0].Fix = err.Error(), "install: "+strings.Join(i.missingTools(), " ")
	}
	checks[1].Problem, checks[1].Fix = i.proxyProblem(ctx)
	if i.firewalldRunning(ctx) && i.Run(ctx, "firewall-cmd", "--permanent", "--get-zone-of-interface=fcbr0") != nil {
		checks[2].Problem = "firewalld is running and the boxes' bridge (fcbr0) has no zone, so boxes can't reach the egress proxy: run `sudo onctl host install` again, which opens 3128/tcp to them only."
	}
	if i.Run(ctx, "systemctl", "is-active", "--quiet", natName) != nil {
		checks[3].Problem = "off: boxes reach only the egress proxy (--egress proxy), and a box without it has no network. `sudo onctl host install` without a bundle turns it on, where firewalld isn't running."
	}
	return checks
}

// missingTools are the programs of hostTools this host lacks.
func (i Installer) missingTools() []string {
	var missing []string
	for _, t := range hostTools {
		if _, err := i.LookPath(t.bin); err != nil {
			missing = append(missing, t.bin)
		}
	}
	return missing
}

// proxyProblem is the first thing in the egress proxy's way, in the order
// an install puts them there, and what to do about it in a few words.
func (i Installer) proxyProblem(ctx context.Context) (problem, fix string) {
	const install = ": `sudo onctl host install` gets it, and agents' boxes (--egress proxy) have no other way out."
	for _, path := range []string{binDir + "/" + proxyName, proxyConfig, proxyUnit} {
		if _, err := os.Stat(i.Root + path); err != nil {
			return "no " + path + install, "sudo onctl host install"
		}
	}
	if err := i.Run(ctx, "systemctl", "is-active", "--quiet", proxyName); err != nil {
		return fmt.Sprintf("%[1]s isn't running: systemctl enable --now %[1]s, and see journalctl -u %[1]s.", proxyName), "not running: systemctl enable --now " + proxyName
	}
	if _, err := os.Stat(i.Root + proxyCA); err != nil {
		return fmt.Sprintf("no %s, the certificate boxes trust the proxy by: systemctl restart %s makes it.", proxyCA, proxyName), "no certificate: systemctl restart " + proxyName
	}
	return "", ""
}

// firewalldRunning reports whether firewalld is installed and running.
func (i Installer) firewalldRunning(ctx context.Context) bool {
	if _, err := i.LookPath("firewall-cmd"); err != nil {
		return false
	}
	return i.Run(ctx, "firewall-cmd", "--state") == nil
}
