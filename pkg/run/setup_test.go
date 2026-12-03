package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubs is a PATH of do-nothing commands with these names, so a box
// script runs here without installing anything.
func stubs(t *testing.T, names ...string) string {
	bin := t.TempDir()
	for _, n := range names {
		require.NoError(t, os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\n"), 0o755))
	}
	for _, n := range []string{"sh", "grep", "printf", "cat", "mkdir", "mv", "dirname"} {
		if p, err := exec.LookPath(n); err == nil {
			_ = os.Symlink(p, filepath.Join(bin, n))
		}
	}
	return bin
}

func runScript(t *testing.T, script, path, home string) {
	c := exec.Command("/bin/sh", "-c", script)
	c.Env = []string{"PATH=" + path, "HOME=" + home}
	out, err := c.CombinedOutput()
	require.NoError(t, err, string(out))
}

// A shell you open on the box (a herdr or tmux pane, ssh) finds the
// agent too: its directory is on ~/.bashrc's PATH, added once however
// many runs set the box up.
func TestSetupScriptPutsTheAgentOnAShellsPath(t *testing.T) {
	home := t.TempDir()
	path := stubs(t, "tmux", "git", "curl", "jq", "claude")
	for range 2 {
		runScript(t, Claude.SetupScript(Tmux{}), path, home)
	}
	rc, err := os.ReadFile(filepath.Join(home, ".bashrc"))
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(rc), `export PATH="$HOME/.local/bin:$PATH"`), string(rc))
}

// herdr's first-run screen would cover every attach until someone
// dismissed it: setup turns it off at the top of config.toml, keeps
// what's there, and leaves a config that already says either way alone.
func TestHerdrSetupTurnsOffOnboarding(t *testing.T) {
	home := t.TempDir()
	hc := filepath.Join(home, ".config", "herdr", "config.toml")
	require.NoError(t, os.MkdirAll(filepath.Dir(hc), 0o755))
	require.NoError(t, os.WriteFile(hc, []byte("theme = \"dark\"\n"), 0o644))
	path := stubs(t, "herdr")
	for range 2 {
		runScript(t, Herdr{}.Setup(), path, home)
	}
	got, err := os.ReadFile(hc)
	require.NoError(t, err)
	assert.Equal(t, "# no first-run screen on a box\nonboarding = false\ntheme = \"dark\"\n", string(got))

	require.NoError(t, os.WriteFile(hc, []byte("onboarding = true\n"), 0o644))
	runScript(t, Herdr{}.Setup(), path, home)
	got, _ = os.ReadFile(hc)
	assert.Equal(t, "onboarding = true\n", string(got), "someone chose to have it")
}
