package run

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sshLogging puts an ssh on PATH that logs each remote command (its last
// argument, on one line) and succeeds; it returns the log's lines.
func sshLogging(t *testing.T) func() []string {
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "log")
	script := "#!/bin/sh\n[ \"$1\" = -O ] && exit 0\nfor a; do last=$a; done\nl=$(printf '%s' \"$last\" | tr '\\n' ' '); printf '%s\\n' \"$l\" >>" + log + "\ncat >/dev/null\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	return func() []string {
		b, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
}

// On a VM from a plain image nothing else can run before the setup has
// installed git: it comes first. On a box (git in the image) it runs
// alongside the rest, and still runs.
func TestPrepareRunsAVMsSetupFirst(t *testing.T) {
	for _, tc := range []struct {
		name  string
		boxes Boxes
	}{{"vm", fakeVMs("hetzner")}, {"box", &ServiceBoxes{}}} {
		t.Run(tc.name, func(t *testing.T) {
			logged := sshLogging(t)
			s := &Session{o: Options{GitHub: GitHubOff}, boxes: tc.boxes, Name: "b", Dir: "/w/app", Box: NewSSH("b", "root@b"), Mux: Tmux{}}
			require.NoError(t, s.Prepare(t.Context()))
			lines := logged()
			setup := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "Installing Claude Code") })
			require.GreaterOrEqual(t, setup, 0, "%v", lines)
			if tc.name == "vm" {
				assert.Equal(t, 0, setup, "%v", lines)
			}
		})
	}
}
