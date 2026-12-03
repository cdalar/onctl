package cmd

import (
	"strings"
	"testing"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// TestDefaultMux: ONCTL_MUX sets --mux's default; without it, herdr,
// as boxctl-cli's is, so a box both CLIs use starts its sessions in one.
func TestDefaultMux(t *testing.T) {
	t.Setenv(muxEnv, "")
	if got := defaultMux(); got != "herdr" {
		t.Errorf("default: %q", got)
	}
	t.Setenv(muxEnv, "tmux")
	if got := defaultMux(); got != "tmux" {
		t.Errorf("with %s: %q", muxEnv, got)
	}
}

// TestSetupScriptInstallsTheMux: with --mux herdr the setup installs
// herdr when the box lacks it, and leaves it be when it's there; tmux's
// setup never touches herdr.
func TestSetupScriptInstallsTheMux(t *testing.T) {
	old := mux
	t.Cleanup(func() { mux = old })
	mux = boxrun.Herdr{}
	if s := boxrun.Claude.SetupScript(mux); !strings.Contains(s, "herdr.dev/install.sh") || !strings.Contains(s, "command -v herdr") {
		t.Errorf("herdr setup missing:\n%s", s)
	}
	mux = boxrun.Tmux{}
	if s := boxrun.Claude.SetupScript(mux); strings.Contains(s, "herdr") {
		t.Errorf("tmux setup mentions herdr:\n%s", s)
	}
}
