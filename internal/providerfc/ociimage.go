package providerfc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// podmanImageID matches the full image ID podman reports: it becomes a
// file name under the cache directory, so nothing else may get through.
var podmanImageID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ResolveOCIImage builds an ext4 base image from a container image in
// this host's podman image store, and caches it under cacheDir by image
// ID: the first boot of an image pays for the conversion, and a rebuilt
// image under the same name gets a new ID and so a new rootfs. It never
// pulls -- the image must already be in the store -- so it behaves the
// same on an air-gapped host as anywhere else.
func (DebugfsRootfsPreparer) ResolveOCIImage(ref, cacheDir string) (string, error) {
	if ref == "" {
		return "", errors.New("no container image named after oci://")
	}
	out, err := exec.Command("podman", "image", "inspect", "--format", "{{.Id}} {{.Size}}", ref).Output()
	if err != nil {
		return "", fmt.Errorf("%s is not in this host's podman image store (onctl never pulls: `podman images`, run as the user onctl runs as, must list it): %w%s", ref, err, stderrOf(err))
	}
	id, sizeField, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	if !podmanImageID.MatchString(id) {
		return "", fmt.Errorf("podman reported %q as the ID of %s, which is not an image ID", id, ref)
	}
	size, err := strconv.ParseInt(sizeField, 10, 64)
	if err != nil {
		return "", fmt.Errorf("podman reported %q as the size of %s: %w", sizeField, ref, err)
	}

	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		return "", err
	}
	image := filepath.Join(cacheDir, id+".ext4")
	if _, err := os.Stat(image); err == nil {
		return image, nil
	}
	unlock, err := lockPath(image)
	if err != nil {
		return "", err
	}
	defer unlock()
	// Another create may have built it while this one waited for the lock.
	if _, err := os.Stat(image); err == nil {
		return image, nil
	}
	if err := buildRootfsFromImage(id, size, image); err != nil {
		return "", err
	}
	return image, nil
}

// buildRootfsFromImage mounts image id read-only and copies its
// filesystem into a new ext4 image at dst, owners and modes included,
// through a temporary file so dst only ever exists whole. Mounting
// rather than `podman export`-ing: export has been seen to write an
// empty tar, without failing, where a mount of the same image was fine
// (podman's overlay driver nested inside Docker). Mounting needs root,
// which an fc host runs onctl as anyway.
func buildRootfsFromImage(id string, sizeBytes int64, dst string) error {
	out, err := exec.Command("podman", "image", "mount", id).Output()
	if err != nil {
		return fmt.Errorf("podman image mount (needs root): %w%s", err, stderrOf(err))
	}
	defer func() { _ = exec.Command("podman", "image", "unmount", id).Run() }()
	root := strings.TrimSpace(string(out))
	// An image without /etc can't boot, and a mount that came back empty
	// mustn't become a cached rootfs every later VM fails on.
	if info, err := os.Stat(filepath.Join(root, "etc")); err != nil || !info.IsDir() {
		return fmt.Errorf("image %s has no /etc at %s; nothing to boot", id, root)
	}

	tmp := dst + ".building"
	defer func() { _ = os.Remove(tmp) }()
	size := strconv.FormatInt(ext4SizeMiB(sizeBytes), 10) + "M"
	if out, err := exec.Command("mkfs.ext4", "-F", "-q", "-d", root, tmp, size).CombinedOutput(); err != nil {
		return fmt.Errorf("making an ext4 image from %s: %w: %s", id, err, strings.TrimSpace(string(out)))
	}
	return os.Rename(tmp, dst)
}

// ext4SizeMiB sizes the base image for an image of imageBytes: a quarter
// more for ext4's metadata and partly used blocks, and 256 MiB of room to
// boot in. It's only the base; --rootfs-size grows each VM's copy.
func ext4SizeMiB(imageBytes int64) int64 {
	const mib = 1 << 20
	return (imageBytes+imageBytes/4+mib-1)/mib + 256
}

// stderrOf is what a failed exec.Cmd.Output wrote to stderr, to put in an
// error after its exit status.
func stderrOf(err error) string {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
		return ": " + strings.TrimSpace(string(exitErr.Stderr))
	}
	return ""
}
