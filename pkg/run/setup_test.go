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
// And it binds detach to the one key the hints promise (DetachKeys), as
// a [keys] table at the end -- once, however many runs set the box up.
func TestHerdrSetupTurnsOffOnboardingAndBindsDetach(t *testing.T) {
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
	assert.Equal(t, "# no first-run screen on a box\nonboarding = false\ntheme = \"dark\"\n"+
		"\n# leave the box with one key, no prefix\n[keys]\ndetach = \"ctrl+q\"\n", string(got))
	assert.Equal(t, "Ctrl-q", Herdr{}.DetachKeys(), "the hints name the key the box binds")

	require.NoError(t, os.WriteFile(hc, []byte("onboarding = true\n"), 0o644))
	runScript(t, Herdr{}.Setup(), path, home)
	got, _ = os.ReadFile(hc)
	assert.Equal(t, "onboarding = true\n\n# leave the box with one key, no prefix\n[keys]\ndetach = \"ctrl+q\"\n", string(got), "someone chose to have it")
}

// tmux detaches with the same one key as herdr: setup binds C-q at the
// end of ~/.tmux.conf -- once, however many runs set the box up -- and
// hands the binding to a server that is running already, which read the
// file when it started. A conf that binds C-q itself, to whatever, is
// someone's own, and stays as it is.
func TestTmuxSetupBindsDetach(t *testing.T) {
	bin := stubs(t)
	log := filepath.Join(t.TempDir(), "calls")
	require.NoError(t, os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\necho \"$*\" >>"+log+"\n"), 0o755))
	home := t.TempDir()
	tc := filepath.Join(home, ".tmux.conf")
	require.NoError(t, os.WriteFile(tc, []byte("set -g mouse on\n"), 0o644))
	for range 2 {
		runScript(t, Tmux{}.Setup(), bin, home)
	}
	got, err := os.ReadFile(tc)
	require.NoError(t, err)
	assert.Equal(t, "set -g mouse on\n# leave the box with one key, no prefix\nbind-key -n C-q detach-client\n", string(got))
	calls, _ := os.ReadFile(log)
	assert.Equal(t, "bind-key -n C-q detach-client\n", string(calls), "a running server is given the binding, once")
	assert.Equal(t, "Ctrl-q", Tmux{}.DetachKeys(), "the hints name the key the box binds")

	for _, own := range []string{
		"bind -n C-q kill-pane\n",
		"bind-key C-q detach-client\n",
	} {
		require.NoError(t, os.WriteFile(tc, []byte(own), 0o644))
		runScript(t, Tmux{}.Setup(), bin, home)
		got, _ := os.ReadFile(tc)
		assert.Equal(t, own, string(got))
	}
}

// A config with keys of its own keeps them: a second [keys] table would
// be a TOML parse error, and herdr would drop the whole file for its
// defaults -- the first-run screen included. Any form of the table counts,
// since [keys.indexed] or [[keys.command]] alone also define it.
func TestHerdrSetupLeavesOwnKeysAlone(t *testing.T) {
	path := stubs(t, "herdr")
	for _, own := range []string{
		"onboarding = false\n[keys]\nprefix = \"ctrl+a\"\n",
		"onboarding = false\n[keys.indexed]\ntabs = \"ctrl\"\n",
		"onboarding = false\n[[keys.command]]\nkey = \"prefix+t\"\ncommand = \"ls\"\n",
	} {
		home := t.TempDir()
		hc := filepath.Join(home, ".config", "herdr", "config.toml")
		require.NoError(t, os.MkdirAll(filepath.Dir(hc), 0o755))
		require.NoError(t, os.WriteFile(hc, []byte(own), 0o644))
		runScript(t, Herdr{}.Setup(), path, home)
		got, _ := os.ReadFile(hc)
		assert.Equal(t, own, string(got))
	}
}
