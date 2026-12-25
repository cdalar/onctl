//go:build !js

package cmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/cdalar/onctl/internal/offlinebundle"
	"github.com/cdalar/onctl/internal/providerfc"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The host being checked may have no provider or onctl.yaml yet: that is
// one of the things the check reports, so it must get to run.
func TestHostCheckNeedsNoProvider(t *testing.T) {
	t.Setenv("ONCTL_CLOUD", "")
	t.Setenv("HOME", t.TempDir())
	for _, c := range []*cobra.Command{hostCheckCmd, hostInstallCmd, hostBundleCmd} {
		require.NoError(t, rootCmd.PersistentPreRunE(c, nil), c.Name())
	}
}

// The bundle has to hold the same onctl that makes it, so a Mac's release
// version is mapped to its release; a source build has none to download.
func TestOnctlRelease(t *testing.T) {
	assert.Equal(t, "v0.1.41", onctlRelease("v0.1.41-1348e0b"))
	assert.Equal(t, "edge", onctlRelease("v0.1.42-edge-1348e0b"))
	assert.Empty(t, onctlRelease("Not Set"))
	assert.Empty(t, onctlRelease("v0.1.41-dirty"))
}

// A new host is told everything it lacks in one go, onctl's own files
// included, and where the kernel is looked for though no onctl.yaml says.
func TestHostChecksOnAnEmptyHost(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(home)
	old := hostInstaller
	t.Cleanup(func() { hostInstaller = old })
	hostInstaller = func() offlinebundle.Installer {
		return offlinebundle.Installer{
			Root: home, Progress: io.Discard,
			LookPath: func(string) (string, error) { return "", errors.New("no") },
			Run:      func(context.Context, string, ...string) error { return errors.New("no") },
		}
	}

	problems := map[string]string{}
	for _, c := range hostChecks(context.Background(), home, "arm64") {
		problems[c.Name] = c.Problem
		// The report is a line a check, so each needs both halves of one.
		assert.NotEmpty(t, c.About, c.Name)
		assert.NotEmpty(t, c.Fix, c.Name)
		assert.Less(t, len(c.Name)+len(c.About), 85, c.Name)
		assert.Less(t, len(c.Name)+len(c.Fix), 85, c.Name)
	}
	assert.Contains(t, problems["x86_64"], "arm64")
	assert.Contains(t, problems["onctl.yaml"], "host install")
	assert.Contains(t, problems["ssh key"], "host install")
	assert.Contains(t, problems["kernel"], "/opt/fc/images/vmlinux")
	assert.Contains(t, problems["packages"], "nftables")
	assert.Contains(t, problems["egress proxy"], "sandbox-proxy")
	assert.Empty(t, problems["firewall"], "no firewalld, nothing to open")
}

// A script (or the installer's last step) has to be able to tell a ready
// host from one that isn't, and a person which thing to fix: one line
// each, what it is or what to do, not a paragraph to read through.
func TestReportHostChecks(t *testing.T) {
	var out bytes.Buffer
	err := reportHostChecks(&out, []providerfc.HostCheck{
		{Name: "root", About: "onctl runs as root"},
		{Name: "KVM", About: "virtualization", Problem: "no /dev/kvm: a long story.", Fix: "turn it on"},
	})
	require.Error(t, err)
	// Not a terminal: the marks, and no colour codes for a pipe to choke on.
	assert.Contains(t, out.String(), "  ✔ root  onctl runs as root\n  ✘ KVM   turn it on\n")
	assert.NotContains(t, out.String(), "a long story")
	assert.Contains(t, out.String(), "1 of 2 ready")
	assert.NotContains(t, out.String(), "\033")

	// A host without internet access is ready without giving boxes any:
	// its install ends with this check, and must not fail on it.
	out.Reset()
	require.NoError(t, reportHostChecks(&out, []providerfc.HostCheck{{Name: "root"}, {Name: "internet", Problem: "off: why.", Fix: "off", Optional: true}}))
	assert.Contains(t, out.String(), "  ✔ root\n  – internet  off\n")
	assert.Contains(t, out.String(), "This host is ready")
}
