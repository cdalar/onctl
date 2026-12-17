package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeRegistry is a mirror of Docker Hub, and the only thing reachable:
// GitHub's URLs fail the test. tamper, when set, changes blobs on their way
// out.
func fakeRegistry(t *testing.T, tamper func([]byte) []byte) (repo string) {
	t.Helper()
	reg := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tamper == nil || r.Method != http.MethodGet || !strings.Contains(r.URL.Path, "/blobs/") {
			reg.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		reg.ServeHTTP(rec, r)
		_, _ = w.Write(tamper(rec.Body.Bytes()))
	}))
	t.Cleanup(srv.Close)
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("asked GitHub for %s", r.URL)
	}))
	t.Cleanup(github.Close)
	oldAPI, oldDL := APIURL, DownloadURL
	APIURL, DownloadURL = github.URL, github.URL
	t.Cleanup(func() { APIURL, DownloadURL = oldAPI, oldDL })

	t.Setenv("DOCKER_CONFIG", t.TempDir()) // not this machine's logins
	repo = strings.TrimPrefix(srv.URL, "http://") + "/docker-hub/cdalar/onctl"
	t.Setenv(ImageEnv, repo)
	return repo
}

// onctlImage is the image for one platform, holding content as onctl.
func onctlImage(t *testing.T, version, goos, goarch, content string) v1.Image {
	t.Helper()
	var layer bytes.Buffer
	gz := gzip.NewWriter(&layer)
	tw := tar.NewWriter(gz)
	for _, f := range [][2]string{{"LICENSE", "license"}, {binName(), content}} {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: f[0], Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(f[1]))}))
		_, err := tw.Write([]byte(f[1]))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	l, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(layer.Bytes())), nil
	})
	require.NoError(t, err)
	img, err := mutate.AppendLayers(empty.Image, l)
	require.NoError(t, err)
	cfg, err := img.ConfigFile()
	require.NoError(t, err)
	cfg = cfg.DeepCopy()
	cfg.OS, cfg.Architecture = goos, goarch
	cfg.Config.Labels = map[string]string{versionLabel: version}
	img, err = mutate.ConfigFile(img, cfg)
	require.NoError(t, err)
	return img
}

// pushRelease pushes version for this platform and another one, as
// :version and :latest.
func pushRelease(t *testing.T, repo, version, content string) {
	t.Helper()
	index := mutate.AppendManifests(empty.Index,
		mutate.IndexAddendum{Add: onctlImage(t, version, "plan9", "386", "wrong platform"),
			Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "plan9", Architecture: "386"}}},
		mutate.IndexAddendum{Add: onctlImage(t, version, runtime.GOOS, runtime.GOARCH, content),
			Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: runtime.GOOS, Architecture: runtime.GOARCH}}})
	for _, tag := range []string{version, "latest"} {
		ref, err := name.ParseReference(repo + ":" + tag)
		require.NoError(t, err)
		require.NoError(t, remote.WriteIndex(ref, index))
	}
}

func oldOnctl(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), binName())
	require.NoError(t, os.WriteFile(exe, []byte("old binary"), 0o755))
	return exe
}

func contentOf(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

// An air-gapped host reaches only a mirror of Docker Hub: the lookup and
// the install both have to come from there, for the host's own platform.
func TestImage_UpdatesWithoutGitHub(t *testing.T) {
	repo := fakeRegistry(t, nil)
	pushRelease(t, repo, "v0.1.43", "onctl 0.1.43")
	exe := oldOnctl(t)

	latest, err := Latest(context.Background(), http.DefaultClient)
	require.NoError(t, err)
	assert.Equal(t, "v0.1.43", latest)
	require.NoError(t, Install(context.Background(), http.DefaultClient, latest, exe))
	assert.Equal(t, "onctl 0.1.43", contentOf(t, exe))
}

// The digest is the only check on what the mirror sends. It is known to be
// wrong only at the layer's end, after the binary's own bytes, so a binary
// taken from the stream early would go in unchecked: the change here is in
// gzip's unused header byte, which unpacks to the very same binary.
func TestImage_RefusesChangedLayer(t *testing.T) {
	repo := fakeRegistry(t, func(b []byte) []byte {
		if len(b) > 9 && b[0] == 0x1f && b[1] == 0x8b {
			b = bytes.Clone(b)
			b[9] ^= 1
		}
		return b
	})
	pushRelease(t, repo, "v0.1.43", "onctl 0.1.43")
	exe := oldOnctl(t)

	require.Error(t, Install(context.Background(), http.DefaultClient, "v0.1.43", exe))
	assert.Equal(t, "old binary", contentOf(t, exe))
}

// Copying the image with docker pull and push keeps one platform only. A
// host of another one must not get that binary, which it couldn't run.
func TestImage_RefusesOtherPlatform(t *testing.T) {
	repo := fakeRegistry(t, nil)
	ref, err := name.ParseReference(repo + ":v0.1.43")
	require.NoError(t, err)
	require.NoError(t, remote.Write(ref, onctlImage(t, "v0.1.43", "plan9", "386", "wrong platform")))
	exe := oldOnctl(t)

	require.ErrorContains(t, Install(context.Background(), http.DefaultClient, "v0.1.43", exe), "plan9/386")
	assert.Equal(t, "old binary", contentOf(t, exe))
}

// :latest is only comparable with this build through its version label.
func TestImage_RefusesImageWithoutRelease(t *testing.T) {
	repo := fakeRegistry(t, nil)
	pushRelease(t, repo, "edge", "onctl edge")
	_, err := Latest(context.Background(), http.DefaultClient)
	assert.ErrorContains(t, err, versionLabel)
}

func TestImage_RejectsTagInSetting(t *testing.T) {
	t.Setenv(ImageEnv, "registry.example.com/cdalar/onctl:latest")
	_, err := Latest(context.Background(), http.DefaultClient)
	assert.ErrorContains(t, err, ImageEnv)
}
