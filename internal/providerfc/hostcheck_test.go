package providerfc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A new fc host fails a task's start one missing thing at a time (not
// root, then no root filesystem, ...), each after the task was written.
// The check names all of them at once, with what to do, and is silent on
// a host that is ready -- including one whose root filesystem is a
// published image's name, which the first box downloads.
func TestHostProblems(t *testing.T) {
	dir := t.TempDir()
	touch := func(name string) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, nil, 0o755))
		return p
	}
	oldEUID, oldKVM := geteuid, kvmDevice
	t.Cleanup(func() { geteuid, kvmDevice = oldEUID, oldKVM })

	// Nothing is there: every problem, each once.
	geteuid = func() int { return 1000 }
	kvmDevice = filepath.Join(dir, "kvm")
	missing := cloud.FCConfig{
		BinPath:     filepath.Join(dir, "firecracker"),
		KernelImage: filepath.Join(dir, "vmlinux"),
		RootfsImage: filepath.Join(dir, "rootfs.ext4"),
	}
	problems := HostProblems(missing)
	require.Len(t, problems, 5)
	for i, want := range []string{"root", "firecracker binary", "kvm", "no kernel at " + missing.KernelImage, "no root filesystem at " + missing.RootfsImage} {
		assert.Contains(t, problems[i], want)
	}

	// Everything is there.
	geteuid = func() int { return 0 }
	touch("kvm")
	ready := cloud.FCConfig{BinPath: touch("firecracker"), KernelImage: touch("vmlinux"), RootfsImage: touch("rootfs.ext4")}
	assert.Empty(t, HostProblems(ready))

	// These root filesystems aren't files yet, and needn't be.
	for _, image := range []string{"claude-agent-go", cloud.OCIImagePrefix + "localhost/web"} {
		ready.RootfsImage = image
		assert.Empty(t, HostProblems(ready), image)
	}

	// A directory where the kernel should be isn't a kernel.
	ready.KernelImage = dir
	assert.Len(t, HostProblems(ready), 1)
}
