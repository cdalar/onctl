package cmd

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/cdalar/onctl/internal/update"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeReleases is GitHub for onctl's releases, shaped as
// scripts/release-build.sh publishes them: /releases/latest, and per tag
// this platform's archive and checksums.txt.
type fakeReleases struct {
	latest string
	files  map[string][]byte // "<tag>/<asset>"
}

func newFakeReleases(t *testing.T) *fakeReleases {
	t.Helper()
	f := &fakeReleases{files: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest" {
			_, _ = fmt.Fprintf(w, `{"tag_name":%q}`, f.latest)
			return
		}
		data, ok := f.files[r.URL.Path[len("/download/"):]]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	oldAPI, oldDL := update.APIURL, update.DownloadURL
	update.APIURL, update.DownloadURL = srv.URL+"/latest", srv.URL+"/download"
	t.Cleanup(func() { update.APIURL, update.DownloadURL = oldAPI, oldDL })
	return f
}

func updateBinName() string {
	if runtime.GOOS == "windows" {
		return "onctl.exe"
	}
	return "onctl"
}

// publish makes tag the latest release, its onctl binary content.
// checksum, when not empty, replaces the archive's real sha256 in
// checksums.txt.
func (f *fakeReleases) publish(t *testing.T, tag, content, checksum string) {
	t.Helper()
	files := map[string]string{"LICENSE": "license", updateBinName(): content}
	var archive bytes.Buffer
	name := fmt.Sprintf("onctl-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		name = fmt.Sprintf("onctl-%s-%s.zip", runtime.GOOS, runtime.GOARCH)
		zw := zip.NewWriter(&archive)
		for n, body := range files {
			w, err := zw.Create(n)
			require.NoError(t, err)
			_, err = w.Write([]byte(body))
			require.NoError(t, err)
		}
		require.NoError(t, zw.Close())
	} else {
		gz := gzip.NewWriter(&archive)
		tw := tar.NewWriter(gz)
		for n, body := range files {
			require.NoError(t, tw.WriteHeader(&tar.Header{Name: n, Mode: 0o755, Size: int64(len(body))}))
			_, err := tw.Write([]byte(body))
			require.NoError(t, err)
		}
		require.NoError(t, tw.Close())
		require.NoError(t, gz.Close())
	}
	if checksum == "" {
		checksum = fmt.Sprintf("%x", sha256.Sum256(archive.Bytes()))
	}
	f.files[tag+"/"+name] = archive.Bytes()
	f.files[tag+"/checksums.txt"] = []byte(checksum + "  " + name + "\n")
	f.latest = tag
}

// installedOnctl is a stand-in for the running binary, for runUpdate to
// replace.
func installedOnctl(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), updateBinName())
	require.NoError(t, os.WriteFile(exe, []byte("old binary"), 0o755))
	return exe
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

func TestRunUpdate_InstallsNewerRelease(t *testing.T) {
	releases := newFakeReleases(t)
	releases.publish(t, "v0.1.37", "onctl 0.1.37", "")
	exe := installedOnctl(t)

	var out bytes.Buffer
	require.NoError(t, runUpdate(context.Background(), &out, http.DefaultClient, "v0.1.36-1348e0b", exe))

	assert.Equal(t, "onctl 0.1.37", readFile(t, exe))
	assert.Contains(t, out.String(), "v0.1.37")
	if runtime.GOOS != "windows" {
		info, err := os.Stat(exe)
		require.NoError(t, err)
		assert.NotZero(t, info.Mode()&0o100, "the new binary must be executable")
	}
}

// A released build must see its own release as current: reinstalling the
// same version on every `onctl update` is the bug the commit suffix invites.
func TestRunUpdate_LeavesCurrentReleaseAlone(t *testing.T) {
	releases := newFakeReleases(t)
	releases.publish(t, "v0.1.36", "onctl 0.1.36", "")
	exe := installedOnctl(t)

	var out bytes.Buffer
	require.NoError(t, runUpdate(context.Background(), &out, http.DefaultClient, "v0.1.36-1348e0b", exe))

	assert.Equal(t, "old binary", readFile(t, exe))
	assert.Contains(t, out.String(), "up to date")
}

// The archive is only trusted through checksums.txt: one that doesn't
// match must fail and leave the installed binary as it was.
func TestRunUpdate_RefusesChecksumMismatch(t *testing.T) {
	releases := newFakeReleases(t)
	releases.publish(t, "v0.1.37", "tampered", fmt.Sprintf("%x", sha256.Sum256([]byte("another archive"))))
	exe := installedOnctl(t)

	err := runUpdate(context.Background(), io.Discard, http.DefaultClient, "v0.1.36-1348e0b", exe)

	require.ErrorContains(t, err, "checksums.txt")
	assert.Equal(t, "old binary", readFile(t, exe))
}

// The rolling edge tag is an opt-in install (get-edge.sh): update must
// not move a stable install onto it.
func TestRunUpdate_SkipsEdgeTag(t *testing.T) {
	releases := newFakeReleases(t)
	releases.publish(t, "edge", "onctl edge", "")
	exe := installedOnctl(t)

	require.Error(t, runUpdate(context.Background(), io.Discard, http.DefaultClient, "v0.1.36-1348e0b", exe))
	assert.Equal(t, "old binary", readFile(t, exe))
}

// An edge build (v0.1.37-edge) is ahead of the latest release, so it is
// left alone, and moves to v0.1.37 once that is published.
func TestRunUpdate_EdgeBuild(t *testing.T) {
	releases := newFakeReleases(t)
	releases.publish(t, "v0.1.36", "onctl 0.1.36", "")
	exe := installedOnctl(t)

	require.NoError(t, runUpdate(context.Background(), io.Discard, http.DefaultClient, "v0.1.37-edge-1348e0b", exe))
	assert.Equal(t, "old binary", readFile(t, exe))

	releases.publish(t, "v0.1.37", "onctl 0.1.37", "")
	require.NoError(t, runUpdate(context.Background(), io.Discard, http.DefaultClient, "v0.1.37-edge-1348e0b", exe))
	assert.Equal(t, "onctl 0.1.37", readFile(t, exe))
}

// A build with no release version can't be compared with releases; it
// must say so and touch nothing, not install whatever is latest.
func TestRunUpdate_RefusesDevelopmentBuild(t *testing.T) {
	releases := newFakeReleases(t)
	releases.publish(t, "v0.1.37", "onctl 0.1.37", "")
	exe := installedOnctl(t)

	err := runUpdate(context.Background(), io.Discard, http.DefaultClient, "1348e0b", exe)

	require.ErrorContains(t, err, "get.sh")
	assert.Equal(t, "old binary", readFile(t, exe))
}
