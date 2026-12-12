package run

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The runner starts whichever agent the run has, from that agent's own
// directory, and says which one failed.
func TestTaskRunnerOpenCode(t *testing.T) {
	root := t.TempDir()
	g := plainRunner(t, root)
	g.Agent, g.Args = OpenCode, []string{"--title", "a b"}
	bin := filepath.Join(root, "home", OpenCode.BinDir, "opencode")
	require.NoError(t, os.MkdirAll(filepath.Dir(bin), 0o755))
	write(t, bin, "#!/bin/sh\nfor a; do echo \"arg=$a\"; done; exit 4\n")
	require.NoError(t, os.Chmod(bin, 0o755))

	status, _ := taskRunner(t, root, "", g, `echo wrong agent`, `exit 0`)
	assert.Contains(t, status, "opencode exited with status 4")
	log, err := os.ReadFile(filepath.Join(g.TaskDir, "claude.log"))
	require.NoError(t, err)
	assert.Equal(t, "arg=run\narg=--standalone\narg=--auto\narg=--format\narg=json\narg=--title\narg=a b\narg=--\narg=the goal\nline two\n", string(log))
}

func TestOpenCodePackage(t *testing.T) {
	for _, m := range []string{"x86_64", "aarch64"} {
		url, sum, ok := OpenCodePackage(m)
		require.True(t, ok, m)
		assert.Contains(t, url, OpenCodeVersion+".tgz")
		assert.Regexp(t, "^[0-9a-f]{128}$", sum)
		assert.Contains(t, OpenCode.Install, url)
		assert.Contains(t, OpenCode.Install, sum)
	}
	_, _, ok := OpenCodePackage("riscv64")
	assert.False(t, ok)
}
