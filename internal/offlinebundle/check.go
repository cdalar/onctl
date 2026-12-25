package offlinebundle

import (
	"context"
	"fmt"
	"os"

	"github.com/cdalar/onctl/internal/providerfc"
)

// Checks is what an install puts or needs on a host besides what
// providerfc.HostChecks asks: the packages, and the egress proxy that
// agents' boxes are kept behind, and the internet access of boxes that
// aren't behind it, which a host can do without. Nothing is changed.
func (i Installer) Checks(ctx context.Context) []providerfc.HostCheck {
	checks := []providerfc.HostCheck{{Name: "packages"}, {Name: "egress proxy"}, {Name: "firewall"}}
	if err := i.checkTools(); err != nil {
		checks[0].Problem = err.Error()
	}
	checks[1].Problem = i.proxyProblem(ctx)
	if i.firewalldRunning(ctx) && i.Run(ctx, "firewall-cmd", "--permanent", "--get-zone-of-interface=fcbr0") != nil {
		checks[2].Problem = "firewalld is running and the boxes' bridge (fcbr0) has no zone, so boxes can't reach the egress proxy: run `sudo onctl host install` again, which opens 3128/tcp to them only."
	}
	internet := providerfc.HostCheck{Name: "internet for boxes", Optional: true}
	if i.Run(ctx, "systemctl", "is-active", "--quiet", natName) != nil {
		internet.Problem = "off: boxes reach only the egress proxy (--egress proxy), and a box without it has no network. `sudo onctl host install` without a bundle turns it on, where firewalld isn't running."
	}
	return append(checks, internet)
}

// proxyProblem is the first thing in the egress proxy's way, in the order
// an install puts them there.
func (i Installer) proxyProblem(ctx context.Context) string {
	const fix = ": `sudo onctl host install` gets it, and agents' boxes (--egress proxy) have no other way out."
	for _, path := range []string{binDir + "/" + proxyName, proxyConfig, proxyUnit} {
		if _, err := os.Stat(i.Root + path); err != nil {
			return "no " + path + fix
		}
	}
	if err := i.Run(ctx, "systemctl", "is-active", "--quiet", proxyName); err != nil {
		return fmt.Sprintf("%[1]s isn't running: systemctl enable --now %[1]s, and see journalctl -u %[1]s.", proxyName)
	}
	if _, err := os.Stat(i.Root + proxyCA); err != nil {
		return fmt.Sprintf("no %s, the certificate boxes trust the proxy by: systemctl restart %s makes it.", proxyCA, proxyName)
	}
	return ""
}

// firewalldRunning reports whether firewalld is installed and running.
func (i Installer) firewalldRunning(ctx context.Context) bool {
	if _, err := i.LookPath("firewall-cmd"); err != nil {
		return false
	}
	return i.Run(ctx, "firewall-cmd", "--state") == nil
}
