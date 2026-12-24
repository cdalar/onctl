package providerfc

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// publishImage serves content as the published image "alpine", with sum as
// its checksum in the catalog (content's own when empty).
func publishImage(t *testing.T, kind string, content []byte, sum string) {
	t.Helper()
	if sum == "" {
		s := sha256.Sum256(content)
		sum = hex.EncodeToString(s[:])
	}
	zw, err := zstd.NewWriter(nil)
	require.NoError(t, err)
	t.Setenv("ONCTL_FC_CATALOG_URL", catalogServer(t, map[string]string{
		"/catalog/alpine.json": `{"name":"alpine","kind":"` + kind + `","status":"available","current":{"sha256":"` + sum + `","key":"images/a.zst"}}`,
		"/images/a.zst":        string(zw.EncodeAll(content, nil)),
	}))
}

// The first VM of an image downloads it, holes and all; later ones, also
// with no catalog to reach, boot the copy on the host.
func TestResolveNamedImage_DownloadsOnceAndReuses(t *testing.T) {
	content := append(bytes.Repeat([]byte{0}, 200<<10), "rootfs"...)
	content = append(content, bytes.Repeat([]byte{0}, 100<<10)...)
	publishImage(t, "rootfs", content, "")
	cacheDir := filepath.Join(t.TempDir(), "images")

	path, err := DebugfsRootfsPreparer{}.ResolveNamedImage("alpine", cacheDir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(cacheDir, "alpine.ext4"), path)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(content, got), "the unpacked image differs")
	assert.NoFileExists(t, path+".downloading")

	t.Setenv("ONCTL_FC_CATALOG_URL", "http://127.0.0.1:1")
	again, err := DebugfsRootfsPreparer{}.ResolveNamedImage("alpine", cacheDir)
	require.NoError(t, err)
	assert.Equal(t, path, again)
}

// A bad download must not be left under the image's name: every later VM
// would boot it without a check.
func TestResolveNamedImage_LeavesNothingOnFailure(t *testing.T) {
	for name, tc := range map[string]struct{ kind, sum, image, want string }{
		// A name with nothing to download leaves no lock file either.
		"wrong checksum": {"rootfs", strings.Repeat("0", 64), "alpine", "wrong checksum"},
		"a kernel":       {"kernel", "", "alpine", "not a root filesystem"},
		"not published":  {"rootfs", "", "nope", "onctl images -p fc lists them"},
	} {
		t.Run(name, func(t *testing.T) {
			publishImage(t, tc.kind, []byte("content"), tc.sum)
			cacheDir := t.TempDir()
			_, err := DebugfsRootfsPreparer{}.ResolveNamedImage(tc.image, cacheDir)
			assert.ErrorContains(t, err, tc.want)
			assert.NoFileExists(t, filepath.Join(cacheDir, tc.image+".ext4"))
			assert.NoFileExists(t, filepath.Join(cacheDir, tc.image+".ext4.downloading"))
			if name != "wrong checksum" {
				assert.NoFileExists(t, filepath.Join(cacheDir, tc.image+".ext4.lock"))
			}
		})
	}
}

// Half a gigabyte takes a while: it has to say so, but not a line per read.
func TestDownloadProgress(t *testing.T) {
	var out bytes.Buffer
	p := &downloadProgress{r: strings.NewReader(strings.Repeat("x", 1000)), out: &out, name: "alpine", total: 1000}
	for buf := make([]byte, 10); ; {
		if _, err := p.Read(buf); err != nil {
			break
		}
	}
	assert.Equal(t, 6, strings.Count(out.String(), "\n"), out.String())
	assert.Contains(t, out.String(), "100%")
}

// On a terminal the download is one line that fills up and ends as a
// "Downloaded" line, like docker pull's, not a line per step: each redraw
// has to go back up to the line it drew, and end its line again so the
// spinner below keeps its own.
func TestDownloadProgressBar(t *testing.T) {
	var out bytes.Buffer
	p := &downloadProgress{r: strings.NewReader(strings.Repeat("x", 1000)), out: &out, name: "alpine", total: 1000, bar: true}
	for buf := make([]byte, 250); ; {
		if _, err := p.Read(buf); err != nil {
			break
		}
	}
	draws := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	require.Len(t, draws, 4, out.String())
	assert.False(t, strings.HasPrefix(draws[0], "\033[1A"), "the first draw has no line of its own to go back to")
	assert.Contains(t, draws[0], strings.Repeat("█", 6)+"\033[2m"+strings.Repeat("░", 18))
	assert.Contains(t, draws[0], " 25%")
	for _, d := range draws[1:] {
		assert.True(t, strings.HasPrefix(d, "\033[1A\r\033[K"), "%q doesn't redraw the line above", d)
	}
	assert.Contains(t, draws[3], "Downloaded alpine")
	assert.NotContains(t, draws[3], "░")
}
