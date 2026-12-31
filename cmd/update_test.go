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
	edge   string            // the commit the edge release's notes name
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
		if r.URL.Path == "/edge" {
			_, _ = fmt.Fprintf(w, `{"tag_name":"edge","body":"Automated, unsigned build of main @ %s."}`, f.edge)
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
	oldAPI, oldEdge, oldDL := update.APIURL, update.EdgeURL, update.DownloadURL
	update.APIURL, update.EdgeURL, update.DownloadURL = srv.URL+"/latest", srv.URL+"/edge", srv.URL+"/download"
	t.Cleanup(func() { update.APIURL, update.EdgeURL, update.DownloadURL = oldAPI, oldEdge, oldDL })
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

const edgeSHA = "a09b30cf25d8154451ebaa94d1bcef84f37255be"

// --edge follows main, not version numbers: a release build, an older
// edge build and a development build all move to the edge build.
func TestRunUpdateEdge_InstallsEdgeBuild(t *testing.T) {
	for _, version := range []string{"v0.1.44-1348e0b", "v0.1.45-edge-4f18713", "Not Set"} {
		releases := newFakeReleases(t)
		releases.publish(t, "edge", "onctl edge", "")
		releases.edge = edgeSHA
		exe := installedOnctl(t)

		var out bytes.Buffer
		require.NoError(t, runUpdateEdge(context.Background(), &out, http.DefaultClient, version, exe, "latest"), version)

		assert.Equal(t, "onctl edge", readFile(t, exe), version)
		assert.Contains(t, out.String(), "a09b30c", version)
	}
}

// Already on the edge build's commit: reinstalling it on every run would
// be the bug.
func TestRunUpdateEdge_LeavesCurrentEdgeAlone(t *testing.T) {
	releases := newFakeReleases(t)
	releases.publish(t, "edge", "onctl edge", "")
	releases.edge = edgeSHA
	exe := installedOnctl(t)

	var out bytes.Buffer
	require.NoError(t, runUpdateEdge(context.Background(), &out, http.DefaultClient, "v0.1.45-edge-a09b30c", exe, "latest"))

	assert.Equal(t, "old binary", readFile(t, exe))
	assert.Contains(t, out.String(), "latest edge build")
}

// Edge is unsigned; checksums.txt is still all that vouches for it.
func TestRunUpdateEdge_RefusesChecksumMismatch(t *testing.T) {
	releases := newFakeReleases(t)
	releases.publish(t, "edge", "tampered", fmt.Sprintf("%x", sha256.Sum256([]byte("another archive"))))
	releases.edge = edgeSHA
	exe := installedOnctl(t)

	require.ErrorContains(t, runUpdateEdge(context.Background(), io.Discard, http.DefaultClient, "v0.1.44-1348e0b", exe, "latest"), "checksums.txt")
	assert.Equal(t, "old binary", readFile(t, exe))
}

// GitHub holds only the latest edge build, so a pinned commit can only
// come from the image; without one, say so rather than install latest.
func TestRunUpdateEdge_CommitNeedsImage(t *testing.T) {
	t.Setenv(update.ImageEnv, "")
	exe := installedOnctl(t)

	err := runUpdateEdge(context.Background(), io.Discard, http.DefaultClient, "v0.1.44-1348e0b", exe, "a09b30c")

	require.ErrorContains(t, err, update.ImageEnv)
	assert.Equal(t, "old binary", readFile(t, exe))
}

// Already on the pinned commit: nothing to fetch, not even from the mirror.
func TestRunUpdateEdge_CommitAlreadyInstalled(t *testing.T) {
	t.Setenv(update.ImageEnv, "registry.invalid/cdalar/onctl")
	exe := installedOnctl(t)

	var out bytes.Buffer
	require.NoError(t, runUpdateEdge(context.Background(), &out, http.DefaultClient, "v0.1.45-edge-a09b30c", exe, edgeSHA))

	assert.Equal(t, "old binary", readFile(t, exe))
	assert.Contains(t, out.String(), "already")
}

// An update ends with the new binary's own `onctl version`, so what changed
// is on screen without a second command. It must come from the binary just
// installed: this process is still the old one and knows only its own commits.
func TestRunUpdate_PrintsInstalledVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in binary is a shell script")
	}
	script := "#!/bin/sh\necho \"new binary ran: $*\"\n"

	releases := newFakeReleases(t)
	releases.publish(t, "v0.1.37", script, "")
	exe := installedOnctl(t)
	var out bytes.Buffer
	require.NoError(t, runUpdate(context.Background(), &out, http.DefaultClient, "v0.1.36-1348e0b", exe))
	assert.Contains(t, out.String(), "Updated "+exe+" to v0.1.37\n\nnew binary ran: version\n")

	releases.publish(t, "edge", script, "")
	releases.edge = edgeSHA
	exe = installedOnctl(t)
	out.Reset()
	require.NoError(t, runUpdateEdge(context.Background(), &out, http.DefaultClient, "v0.1.44-1348e0b", exe, "latest"))
	assert.Contains(t, out.String(), "main @ a09b30c\n\nnew binary ran: version\n")
}

// A new binary that won't run is worth a note, but the update itself is
// done: failing here would report a finished install as an error.
func TestRunUpdate_NewBinaryThatWontRun(t *testing.T) {
	releases := newFakeReleases(t)
	releases.publish(t, "v0.1.37", "not a program", "")
	exe := installedOnctl(t)

	var out bytes.Buffer
	require.NoError(t, runUpdate(context.Background(), &out, http.DefaultClient, "v0.1.36-1348e0b", exe))

	assert.Equal(t, "not a program", readFile(t, exe))
	assert.Contains(t, out.String(), "Could not run")
}
