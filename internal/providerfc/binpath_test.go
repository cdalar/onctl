package providerfc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sudo on RHEL leaves /usr/local/bin out of PATH, so a host just set up from
// the offline bundle couldn't start a VM. What is on PATH, or was configured,
// still goes first.
func TestFirecrackerIsFoundWhereTheBundlePutsIt(t *testing.T) {
	installed := filepath.Join(t.TempDir(), "firecracker")
	require.NoError(t, os.WriteFile(installed, nil, 0o755))
	old := installedFirecracker
	installedFirecracker = installed
	t.Cleanup(func() { installedFirecracker = old })

	t.Setenv("PATH", t.TempDir())
	assert.Equal(t, ProcessManager{BinPath: installed}, NewProcessManager("firecracker"))
	assert.Equal(t, ProcessManager{BinPath: "/opt/fc"}, NewProcessManager("/opt/fc"))

	onPath := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(onPath, "firecracker"), nil, 0o755))
	t.Setenv("PATH", onPath)
	assert.Equal(t, ProcessManager{BinPath: "firecracker"}, NewProcessManager("firecracker"))
}
