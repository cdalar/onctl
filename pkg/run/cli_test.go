package run

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// boxctl-cli sets its own names: its files are under ~/.boxctl (its key
// is shared with the Claude Code plugin there), its branches and wip
// commits are boxctl's. Nothing it does may land in onctl's.
func TestCLINamesAreUsed(t *testing.T) {
	saved := CLI
	t.Cleanup(func() { CLI = saved })
	CLI = Names{Dir: ".boxctl", Command: "boxctl claude", Keychain: "boxctl-claude-oauth-token", Branch: "boxctl"}
	t.Setenv("HOME", t.TempDir())

	p, err := ClaudeTokenPath()
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(p, filepath.Join(".boxctl", "claude", "oauth-token")), p)
	p, err = RegistryPath()
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(p, filepath.Join(".boxctl", "agents.json")), p)
	assert.True(t, strings.HasPrefix(RepoBranch(), "boxctl/"))
	assert.Contains(t, wipSnapshotScript("/w", WipRef), "echo boxctl@localhost")
	assert.NotContains(t, wipSnapshotScript("/w", WipRef), "onctl")
}
