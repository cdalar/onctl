package providerfc

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// On a network without internet the image's public nameservers can't
// answer: fc.network.nameservers replaces the box's /etc/resolv.conf with
// the site's own. Checked with the real debugfs on a real ext4 image whose
// resolv.conf is a symlink, as systemd-resolved leaves it: the box gets a
// plain file, which nothing on it rewrites.
func TestPrepareWritesNameservers(t *testing.T) {
	mkfs, err := exec.LookPath("mkfs.ext4")
	if err != nil {
		t.Skip("mkfs.ext4 not installed")
	}
	if _, err := exec.LookPath("debugfs"); err != nil {
		t.Skip("debugfs not installed")
	}
	dir := t.TempDir()
	tree := filepath.Join(dir, "tree")
	require.NoError(t, os.MkdirAll(filepath.Join(tree, "etc"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(tree, "etc", "hosts"), []byte("127.0.0.1 localhost\n"), 0o644))
	require.NoError(t, os.Symlink("../run/systemd/resolve/stub-resolv.conf", filepath.Join(tree, "etc", "resolv.conf")))
	base := filepath.Join(dir, "base.ext4")
	out, err := exec.Command(mkfs, "-q", "-F", "-d", tree, base, "16M").CombinedOutput()
	require.NoError(t, err, string(out))

	viper.Set("fc.network.nameservers", []string{"10.0.0.53", " 10.0.0.54 "})
	t.Cleanup(func() { viper.Set("fc.network.nameservers", nil) })
	dst := filepath.Join(dir, "rootfs.ext4")
	require.NoError(t, NewRootfsPreparer().Prepare(base, dst, "box-1", "", "root"))

	got, err := readDebugfsFile(dst, "/etc/resolv.conf")
	require.NoError(t, err)
	assert.Equal(t, "nameserver 10.0.0.53\nnameserver 10.0.0.54\n", string(got))
	stat, err := exec.Command("debugfs", "-R", "stat /etc/resolv.conf", dst).CombinedOutput()
	require.NoError(t, err)
	assert.Contains(t, string(stat), "Type: regular", "the symlink is replaced by a file")
}

// Unset, the image's resolv.conf stays; a name in place of an address is
// refused before anything is copied, since finding it would need DNS.
func TestResolvConf(t *testing.T) {
	got, err := resolvConf(nil)
	require.NoError(t, err)
	assert.Nil(t, got)

	_, err = resolvConf([]string{"dns.corp.example"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "isn't an IP address")

	dir := t.TempDir()
	base, dst := filepath.Join(dir, "base.ext4"), filepath.Join(dir, "rootfs.ext4")
	require.NoError(t, os.WriteFile(base, []byte("image"), 0o644))
	err = DebugfsRootfsPreparer{Nameservers: []string{"dns.corp.example"}}.Prepare(base, dst, "", "", "")
	require.Error(t, err)
	_, statErr := os.Stat(dst)
	assert.True(t, os.IsNotExist(statErr), "nothing copied")
}
