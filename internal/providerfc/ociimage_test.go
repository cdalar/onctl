package providerfc

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	fakeImageID      = "1111111111111111111111111111111111111111111111111111111111111111"
	fakeRebuiltImage = "2222222222222222222222222222222222222222222222222222222222222222"
	fakeEmptyImage   = "3333333333333333333333333333333333333333333333333333333333333333"
)

// fakeOCIHost puts fake `podman` and `mkfs.ext4` binaries on PATH. podman
// knows three images: "rhel9" and "rhel9-rebuilt" mount as a filesystem
// holding /etc/os-release, and "empty" mounts as an empty directory, as
// podman's overlay driver has been seen to export one; every podman call
// is logged to podmanLog. mkfs.ext4 writes the listing of the directory
// it was given into the image, so a test can see what reached the
// filesystem, and logs its size argument to mkfsLog.
type fakeOCIHost struct {
	podmanLog, mkfsLog string
}

func installFakeOCIHost(t *testing.T) fakeOCIHost {
	t.Helper()
	dir := t.TempDir()
	h := fakeOCIHost{podmanLog: filepath.Join(dir, "podman.log"), mkfsLog: filepath.Join(dir, "mkfs.log")}

	fsDir := filepath.Join(dir, "fs")
	require.NoError(t, os.MkdirAll(filepath.Join(fsDir, "etc"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(fsDir, "etc", "os-release"), []byte("ID=rhel\n"), 0644))
	emptyDir := filepath.Join(dir, "empty")
	require.NoError(t, os.MkdirAll(emptyDir, 0755))

	binDir := filepath.Join(dir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0755))
	podman := fmt.Sprintf(`#!/bin/sh
echo "$*" >> %q
case "$1 $2" in
  "image inspect")
    case "$5" in
      rhel9) echo "%s 104857600" ;;
      rhel9-rebuilt) echo "%s 104857600" ;;
      empty) echo "%s 0" ;;
      *) echo "Error: $5: image not known" >&2; exit 125 ;;
    esac ;;
  "image mount")
    case "$3" in
      %s) echo %q ;;
      *) echo %q ;;
    esac ;;
esac
`, h.podmanLog, fakeImageID, fakeRebuiltImage, fakeEmptyImage, fakeEmptyImage, emptyDir, fsDir)
	mkfs := fmt.Sprintf(`#!/bin/sh
# -F -q -d <dir> <image> <size>
echo "$6" >> %q
(cd "$4" && find . | sort) > "$5"
`, h.mkfsLog)
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "podman"), []byte(podman), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "mkfs.ext4"), []byte(mkfs), 0755))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return h
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// The point of the feature: a container image the host already has
// becomes an ext4 base image holding that image's files, built once and
// reused by every later VM of the same image.
func TestResolveOCIImage_BuildsOnceAndReuses(t *testing.T) {
	h := installFakeOCIHost(t)
	cacheDir := filepath.Join(t.TempDir(), "images")

	path, err := DebugfsRootfsPreparer{}.ResolveOCIImage("rhel9", cacheDir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(cacheDir, fakeImageID+".ext4"), path)
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(content), "./etc/os-release", "the image's files must reach the ext4 filesystem")

	again, err := DebugfsRootfsPreparer{}.ResolveOCIImage("rhel9", cacheDir)
	require.NoError(t, err)
	assert.Equal(t, path, again)
	assert.Equal(t, []string{"381M"}, readLines(t, h.mkfsLog), "built once, sized from the image's 100 MiB; a cached image must not be converted again")

	podman := readLines(t, h.podmanLog)
	assert.Contains(t, podman, "image mount "+fakeImageID, "the filesystem is read from the inspected ID, so it is the image the cache is keyed by")
	assert.Contains(t, podman, "image unmount "+fakeImageID, "the image must not be left mounted")

	leftovers, err := filepath.Glob(filepath.Join(cacheDir, "*"))
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{path, path + ".lock"}, leftovers, "no half-built image may be left behind")
}

// A rebuilt image under the same name must not boot the stale rootfs of
// the image it replaced: the cache is keyed by image ID, not by name.
func TestResolveOCIImage_RebuiltImageGetsItsOwnRootfs(t *testing.T) {
	installFakeOCIHost(t)
	cacheDir := t.TempDir()

	first, err := DebugfsRootfsPreparer{}.ResolveOCIImage("rhel9", cacheDir)
	require.NoError(t, err)
	second, err := DebugfsRootfsPreparer{}.ResolveOCIImage("rhel9-rebuilt", cacheDir)
	require.NoError(t, err)
	assert.NotEqual(t, first, second)
	assert.FileExists(t, second)
}

// On an air-gapped host a missing image can't be fetched, so the error
// must say what to do rather than fail somewhere deeper.
func TestResolveOCIImage_ImageNotInStore(t *testing.T) {
	h := installFakeOCIHost(t)
	cacheDir := t.TempDir()

	_, err := DebugfsRootfsPreparer{}.ResolveOCIImage("ubuntu:24.04", cacheDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not in this host's podman image store")
	assert.Contains(t, err.Error(), "image not known", "podman's own reason must be kept")
	for _, call := range readLines(t, h.podmanLog) {
		assert.NotContains(t, call, "mount", "nothing may be mounted for a missing image")
	}
	entries, err := os.ReadDir(cacheDir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

// A mount with nothing in it must fail the create, not become a cached
// rootfs that every later VM of the image would fail to boot from.
func TestResolveOCIImage_EmptyExportFails(t *testing.T) {
	h := installFakeOCIHost(t)
	cacheDir := t.TempDir()

	_, err := DebugfsRootfsPreparer{}.ResolveOCIImage("empty", cacheDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no /etc")
	assert.Nil(t, readLines(t, h.mkfsLog), "mkfs must not run on an empty filesystem")
	assert.Contains(t, readLines(t, h.podmanLog), "image unmount "+fakeEmptyImage)
	assert.NoFileExists(t, filepath.Join(cacheDir, fakeEmptyImage+".ext4"))
}

// The ID becomes a file name, so anything but a plain image ID -- a path
// included -- must be refused rather than used.
func TestResolveOCIImage_RejectsMalformedID(t *testing.T) {
	binDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "podman"), []byte("#!/bin/sh\necho ../../etc/passwd 1\n"), 0755))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	_, err := DebugfsRootfsPreparer{}.ResolveOCIImage("rhel9", t.TempDir())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not an image ID")
}

func TestResolveOCIImage_EmptyRef(t *testing.T) {
	_, err := DebugfsRootfsPreparer{}.ResolveOCIImage("", t.TempDir())
	require.Error(t, err)
}

// The base image must hold the image's files with room to spare, or
// mkfs fails and the VM has no space to boot in.
func TestExt4SizeMiB(t *testing.T) {
	const mib = 1 << 20
	tests := []struct {
		name       string
		imageBytes int64
		want       int64
	}{
		{"empty image still gets boot room", 0, 256},
		{"100 MiB image", 100 * mib, 125 + 256},
		{"partial MiB rounds up", 1, 1 + 256},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ext4SizeMiB(tt.imageBytes))
		})
	}
}
