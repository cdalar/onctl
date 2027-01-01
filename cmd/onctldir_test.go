package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
}

// What an older onctl left that nothing reads goes; what onctl still
// reads stays, a folder holding anything but old logs included: the
// backlog and the tasks in it must survive the cleanup.
func TestCleanOnctlDirRemovesOnlyTheStale(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".onctl")
	project := filepath.Join(dir, "projects", "acme", "shop-project")
	stale := []string{
		filepath.Join(dir, "backlog.json.repos"), filepath.Join(dir, "backlog.json.index"),
		filepath.Join(dir, "backlog.json.ledger"), filepath.Join(dir, "backlog.json.kept"),
		filepath.Join(dir, "backlog", "logs", "q1-code-1.log"), filepath.Join(dir, "tui-repo"),
		filepath.Join(project, "backlog.json.index"), filepath.Join(project, "backlog.json.kept"),
	}
	kept := []string{
		filepath.Join(dir, "backlog.json"), filepath.Join(project, "backlog.json"),
		filepath.Join(dir, "tui-project"), filepath.Join(dir, "claude", "oauth-token"),
		filepath.Join(dir, "claude", "oauth-token.moved"), // still read: keeps the Keychain unread
	}
	for _, p := range append(append([]string{}, stale...), kept...) {
		writeFile(t, p, "x")
	}
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "claude", "projects"), 0o700))
	writeFile(t, filepath.Join(dir, "claude", "sessions", "mine"), "x") // not empty: not ours to delete

	cleanOnctlDir(&bytes.Buffer{})
	for _, p := range stale {
		assert.NoFileExists(t, p)
	}
	assert.NoDirExists(t, filepath.Join(dir, "backlog"))
	assert.NoDirExists(t, filepath.Join(dir, "claude", "projects"))
	for _, p := range kept {
		assert.FileExists(t, p)
	}
	assert.FileExists(t, filepath.Join(dir, "claude", "sessions", "mine"))
}
