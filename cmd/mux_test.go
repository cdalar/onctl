package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// boxPaths points the box-side paths at a temporary directory for one
// test.
func boxPaths(t *testing.T) (marker, runDir string) {
	t.Helper()
	dir := t.TempDir()
	marker, runDir = filepath.Join(dir, "boxctl", "mux"), filepath.Join(dir, "run")
	oldMarker, oldRunDir := boxrun.MuxMarker, boxrun.RunDir
	boxrun.MuxMarker, boxrun.RunDir = marker, runDir
	t.Cleanup(func() { boxrun.MuxMarker, boxrun.RunDir = oldMarker, oldRunDir })
	return marker, runDir
}

// TestClaudeSessions: --mux against the box's other multiplexer is
// refused while any Claude session runs there, not just the one being
// started -- starting moves the box's record, and the others would be
// looked for in the wrong place (shown stopped, started a second time).
// Sessions that aren't Claude's don't count.
func TestClaudeSessions(t *testing.T) {
	got := claudeSessions(boxrun.Tmux{}, "work 1700000000\nclaude-auth 1700000001\nclaudex 1700000002\nclaude 1700000003\n")
	if strings.Join(got, ",") != "claude,claude-auth" {
		t.Errorf("tmux: %v", got)
	}
	list := `{"result":{"workspaces":[{"agent_status":"idle","label":"claude-auth","workspace_id":"w1"},{"agent_status":"-","label":"notes","workspace_id":"w2"}]}}`
	if got := claudeSessions(boxrun.Herdr{}, list); strings.Join(got, ",") != "claude-auth" {
		t.Errorf("herdr: %v", got)
	}
	if got := claudeSessions(boxrun.Herdr{}, ""); len(got) != 0 {
		t.Errorf("no server: %v", got)
	}
}

// TestDefaultMux: ONCTL_MUX sets --mux's default; without it, tmux.
func TestDefaultMux(t *testing.T) {
	t.Setenv(muxEnv, "")
	if got := defaultMux(); got != "tmux" {
		t.Errorf("default: %q", got)
	}
	t.Setenv(muxEnv, "herdr")
	if got := defaultMux(); got != "herdr" {
		t.Errorf("with %s: %q", muxEnv, got)
	}
}

// TestProjectCheckReportsTheMux: the project check also says which
// multiplexer the box's sessions run in, when one has started.
func TestProjectCheckReportsTheMux(t *testing.T) {
	marker, _ := boxPaths(t)
	proj := t.TempDir()
	projectMarker := filepath.Join(t.TempDir(), "project")
	status, boxMux := parseProjectCheck(sh(t, projectCheckScriptAt(projectMarker, proj)))
	if status != "ok" || boxMux != "" {
		t.Errorf("before any session: %q %q", status, boxMux)
	}
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("herdr"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, boxMux = parseProjectCheck(sh(t, projectCheckScriptAt(projectMarker, proj)))
	if status != "ok" || boxMux != "herdr" {
		t.Errorf("with a herdr session: %q %q", status, boxMux)
	}
}

// TestSetupScriptInstallsTheMux: with --mux herdr the setup installs
// herdr when the box lacks it, and leaves it be when it's there; tmux's
// setup never touches herdr.
func TestSetupScriptInstallsTheMux(t *testing.T) {
	old := mux
	t.Cleanup(func() { mux = old })
	mux = boxrun.Herdr{}
	if s := claudeSetupScript(); !strings.Contains(s, "herdr.dev/install.sh") || !strings.Contains(s, "command -v herdr") {
		t.Errorf("herdr setup missing:\n%s", s)
	}
	mux = boxrun.Tmux{}
	if s := claudeSetupScript(); strings.Contains(s, "herdr") {
		t.Errorf("tmux setup mentions herdr:\n%s", s)
	}
}
