package update

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Version carries the commit after the tag (v0.1.36-1348e0b). Compared as
// is, it would look like a prerelease of v0.1.36 and older than the
// release the build is, so a released build would reinstall itself
// forever. Builds with no release version can't be compared at all.
func TestReleaseVersion(t *testing.T) {
	for build, want := range map[string]string{
		"v0.1.36-1348e0b":      "v0.1.36",
		"v0.1.37-edge-1348e0b": "v0.1.37-edge",
	} {
		got, ok := ReleaseVersion(build)
		require.True(t, ok, build)
		assert.Equal(t, want, got, build)
	}
	// make build's bare commit, a plain go build, a tag without a commit.
	for _, build := range []string{"1348e0b", "Not Set", "", "v0.1.36"} {
		_, ok := ReleaseVersion(build)
		assert.False(t, ok, build)
	}
}

// An edge build is the next patch (v0.1.37-edge): ahead of the latest
// release, so it must not be "updated" back to it, and behind v0.1.37
// itself, which it moves to once that is out.
func TestNewer(t *testing.T) {
	assert.True(t, Newer("v0.1.37", "v0.1.36"))
	assert.True(t, Newer("v0.2.0", "v0.1.99"))
	assert.True(t, Newer("v0.1.10", "v0.1.9"), "numeric, not string, order")
	assert.False(t, Newer("v0.1.36", "v0.1.36"))
	assert.False(t, Newer("v0.1.35", "v0.1.36"))
	assert.False(t, Newer("v0.1.36", "v0.1.37-edge"))
	assert.True(t, Newer("v0.1.37", "v0.1.37-edge"))
	assert.False(t, Newer("edge", "v0.1.36"))
}

// fakeLatest serves /releases/latest with tag and counts the requests.
func fakeLatest(t *testing.T, tag string) *atomic.Int32 {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"tag_name":"` + tag + `"}`))
	}))
	t.Cleanup(srv.Close)
	old := APIURL
	APIURL = srv.URL
	t.Cleanup(func() { APIURL = old })
	return &hits
}

// Only a vX.Y.Z tag counts as a release: the rolling edge tag or an rc
// must never be offered or installed, even if GitHub returned one.
func TestLatest_RejectsNonReleaseTags(t *testing.T) {
	for _, tag := range []string{"edge", "v0.2.0-rc.1", ""} {
		fakeLatest(t, tag)
		_, err := Latest(context.Background(), http.DefaultClient)
		assert.Error(t, err, tag)
	}
}

// The notice runs on every command: it must ask GitHub at most once a
// day, answer from its state file in between, and still say so when a
// newer release was found.
func TestCheck_AsksGitHubOnceADay(t *testing.T) {
	hits := fakeLatest(t, "v0.1.37")
	stateFile := filepath.Join(t.TempDir(), "onctl", "update.json")
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()

	latest, err := Check(ctx, http.DefaultClient, stateFile, "v0.1.36", now)
	require.NoError(t, err)
	assert.Equal(t, "v0.1.37", latest)
	assert.EqualValues(t, 1, hits.Load())

	latest, err = Check(ctx, http.DefaultClient, stateFile, "v0.1.36", now.Add(23*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, "v0.1.37", latest, "answered from the state file")
	assert.EqualValues(t, 1, hits.Load())

	_, err = Check(ctx, http.DefaultClient, stateFile, "v0.1.36", now.Add(25*time.Hour))
	require.NoError(t, err)
	assert.EqualValues(t, 2, hits.Load())
}

func TestCheck_SaysNothingWhenCurrent(t *testing.T) {
	fakeLatest(t, "v0.1.36")
	latest, err := Check(context.Background(), http.DefaultClient, filepath.Join(t.TempDir(), "update.json"), "v0.1.36", time.Now())
	require.NoError(t, err)
	assert.Empty(t, latest)
}

// A failed lookup (offline, rate limited) must not be cached as "no
// update": the next run asks again.
func TestCheck_DoesNotCacheFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)
	old := APIURL
	APIURL = srv.URL
	t.Cleanup(func() { APIURL = old })
	stateFile := filepath.Join(t.TempDir(), "update.json")

	_, err := Check(context.Background(), http.DefaultClient, stateFile, "v0.1.36", time.Now())
	require.Error(t, err)
	_, statErr := os.Stat(stateFile)
	assert.True(t, os.IsNotExist(statErr))
}

// The edge release's notes name the commit its assets were built from;
// the edge tag moves before the assets do, so it is the notes that count.
func TestEdgeCommit_FromReleaseNotes(t *testing.T) {
	sha := strings.Repeat("cd", 20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"tag_name":"edge","body":"Automated, unsigned build of main @ %s. Not a tagged release."}`, sha)
	}))
	defer srv.Close()
	old := EdgeURL
	EdgeURL = srv.URL
	defer func() { EdgeURL = old }()

	commit, err := EdgeCommit(context.Background(), http.DefaultClient)
	require.NoError(t, err)
	assert.Equal(t, sha, commit)
}

func TestCommit(t *testing.T) {
	for build, want := range map[string]string{
		"v0.1.45-edge-4f18713": "4f18713",
		"v0.1.44-1348e0b":      "1348e0b",
		"Not Set":              "",
		"1348e0b":              "",
	} {
		got, ok := Commit(build)
		assert.Equal(t, want, got, build)
		assert.Equal(t, want != "", ok, build)
	}
}
