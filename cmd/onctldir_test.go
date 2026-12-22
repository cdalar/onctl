package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/cdalar/onctl/internal/tools"
	"github.com/cdalar/onctl/pkg/cloud"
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

// imported.yaml was onctl import's inventory before ~/.ssh/onctl_config,
// and nothing moved its hosts: removing it alone would lose them. They
// are imported first -- one already in onctl_config is left as it is --
// and you hear of each moved.
func TestCleanOnctlDirMovesImportedHosts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	old := filepath.Join(home, ".onctl", "imported.yaml")
	writeFile(t, old, `hosts:
    - name: ax41
      ip: 192.0.2.10
      username: root
      sshPort: 2222
      privateKey: /keys/id_rsa
      importedAt: 2026-06-27T20:44:07Z
    - name: kept
      ip: 192.0.2.99
      username: root
      sshPort: 22
`)
	inventory, err := tools.OnctlSSHConfigPath()
	require.NoError(t, err)
	p := cloud.ProviderStatic{InventoryPath: inventory}
	require.NoError(t, p.SaveInventory(cloud.StaticInventory{Hosts: []cloud.StaticHost{{Name: "kept", IP: "192.0.2.1", Username: "admin", SSHPort: 22}}}))

	var out bytes.Buffer
	cleanOnctlDir(&out)
	assert.NoFileExists(t, old)
	assert.Contains(t, out.String(), "moved the imported host ax41 (192.0.2.10)")
	assert.NotContains(t, out.String(), "kept")
	inv, err := p.LoadInventory()
	require.NoError(t, err)
	byName := map[string]cloud.StaticHost{}
	for _, h := range inv.Hosts {
		byName[h.Name] = h
	}
	assert.Equal(t, "192.0.2.10", byName["ax41"].IP)
	assert.Equal(t, 2222, byName["ax41"].SSHPort)
	assert.Equal(t, "/keys/id_rsa", byName["ax41"].PrivateKey)
	assert.Equal(t, "192.0.2.1", byName["kept"].IP, "the host already there wins")

	// A file it can't read stays, to be tried again: its hosts aren't lost.
	writeFile(t, old, "hosts: [")
	cleanOnctlDir(&bytes.Buffer{})
	assert.FileExists(t, old)
}
