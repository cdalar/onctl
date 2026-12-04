package harness

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fakeSHA = "0123456789abcdef0123456789abcdef01234567"

// repoFiles is a harness repository: pr-only as the real one holds it,
// and another harness beside it.
var repoFiles = map[string]string{
	"README.md":                     "# harnesses",
	"pr-only/CLAUDE.md":             "never merge",
	"pr-only/managed-settings.json": `{"permissions":{"deny":["Bash(gh pr merge:*)"]}}`,
	"pr-only/commands/open-pr.md":   "open a PR",
	"other/CLAUDE.md":               "x",
}

// tarball is files as GitHub's tarball of a commit holds them: under one
// directory, after a global header.
func tarball(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	require.NoError(t, err)
	tw := tar.NewWriter(gz)
	require.NoError(t, tw.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": fakeSHA}}))
	for name, body := range files {
		require.NoError(t, tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "o-h-0123456/" + name, Mode: 0o644, Size: int64(len(body))}))
		_, err := tw.Write([]byte(body))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return buf.Bytes()
}

// fakeGitHub serves the harness repository "o/h" at fakeSHA. It counts
// tarball downloads; down, while true, fails every request.
type fakeGitHub struct {
	downloads atomic.Int32
	down      atomic.Bool
	auth      atomic.Value // the Authorization header of the last API request
}

// newStore is a Store on temporary directories whose harness repository
// is a fakeGitHub's o/h, holding files.
func newStore(t *testing.T, files map[string]string) (*Store, *fakeGitHub) {
	t.Helper()
	body := tarball(t, files)
	f := &fakeGitHub{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/repos/o/h/commits/main", "/repos/o/h/commits/v1", "/repos/o/h/commits/" + fakeSHA:
			f.auth.Store(r.Header.Get("Authorization"))
			_, _ = w.Write([]byte(fakeSHA))
		case "/o/h/tar.gz/" + fakeSHA:
			f.downloads.Add(1)
			_, _ = w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	root := t.TempDir()
	return &Store{
		Dir: filepath.Join(root, "harness"), Cache: filepath.Join(root, "harness-cache"),
		Repo: "o/h", API: srv.URL, Download: srv.URL,
	}, f
}

func TestParseName(t *testing.T) {
	for _, tt := range []struct {
		arg, name, ref string
		ok             bool
	}{
		{"pr-only", "pr-only", "", true},
		{"pr-only@v1", "pr-only", "v1", true},
		{"pr-only@feature/x", "pr-only", "feature/x", true},
		{"pr-only@", "", "", false},
		{"./pr-only", "", "", false},
		{"a/b", "", "", false},
		{".hidden", "", "", false},
		{"x@a b", "", "", false},
	} {
		name, ref, ok := parseName(tt.arg)
		assert.Equal(t, []any{tt.name, tt.ref, tt.ok}, []any{name, ref, ok}, tt.arg)
	}
}

// A path is itself; a name is yours first, and with a ref the
// repository's; a name nobody has says where it was looked for.
func TestResolve(t *testing.T) {
	s, _ := newStore(t, repoFiles)
	ctx := context.Background()

	dir := t.TempDir()
	got, label, err := s.Resolve(ctx, dir)
	require.NoError(t, err)
	assert.Equal(t, dir, got)
	assert.Equal(t, dir, label)

	mine := filepath.Join(s.Dir, "pr-only")
	writeFile(t, mine, "CLAUDE.md", "x")
	got, _, err = s.Resolve(ctx, "pr-only")
	require.NoError(t, err)
	assert.Equal(t, mine, got, "your own harness of that name wins")

	got, label, err = s.Resolve(ctx, "pr-only@v1")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(s.Cache, "o", "h", fakeSHA, "pr-only"), got, "a ref names the repository's")
	assert.Equal(t, "pr-only (o/h@v1 0123456)", label)

	got, _, err = s.Resolve(ctx, "other")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(s.Cache, "o", "h", fakeSHA, "other"), got)

	_, _, err = s.Resolve(ctx, "nope")
	require.Error(t, err)
	assert.Contains(t, err.Error(), s.Dir, "names your harness directory")
	assert.Contains(t, err.Error(), "o/h@main 0123456, which has other, pr-only", "names the repository and what it has")

	_, _, err = s.Resolve(ctx, "./nope")
	assert.ErrorContains(t, err, s.Dir)

	file := filepath.Join(t.TempDir(), "f")
	require.NoError(t, os.WriteFile(file, nil, 0o644))
	_, _, err = s.Resolve(ctx, file)
	assert.ErrorContains(t, err, "not a directory")
}

// The repository is downloaded once per commit, whatever ref led to it,
// and the commit a ref was last at still serves when GitHub can't be
// asked.
func TestFetchCachesByCommit(t *testing.T) {
	s, gh := newStore(t, repoFiles)
	ctx := context.Background()

	dir, _, err := s.Resolve(ctx, "pr-only")
	require.NoError(t, err)
	h, err := Load(dir)
	require.NoError(t, err)
	assert.Len(t, h.Managed, 2)
	assert.Equal(t, []string{"commands/open-pr.md"}, h.Config)

	_, _, err = s.Resolve(ctx, "pr-only")
	require.NoError(t, err)
	_, _, err = s.Resolve(ctx, "pr-only@"+fakeSHA)
	require.NoError(t, err)
	assert.EqualValues(t, 1, gh.downloads.Load(), "one commit is downloaded once")

	var notes []string
	s.Note = func(format string, args ...any) { notes = append(notes, format) }
	gh.down.Store(true)
	again, _, err := s.Resolve(ctx, "pr-only")
	require.NoError(t, err)
	assert.Equal(t, dir, again, "offline, the commit main was last at")
	require.Len(t, notes, 1)
	assert.Contains(t, notes[0], "couldn't ask GitHub")
	_, _, err = s.Resolve(ctx, "pr-only@v9")
	assert.Error(t, err, "a ref never fetched can't be used offline")
	gh.down.Store(false)

	_, _, err = s.Resolve(ctx, "pr-only@v9")
	assert.ErrorContains(t, err, "no such repository or ref")
}

// The token is for GitHub's API only.
func TestTokenGoesToTheAPI(t *testing.T) {
	s, gh := newStore(t, repoFiles)
	s.Token = func(context.Context) string { return "tok" }
	_, _, err := s.Resolve(context.Background(), "pr-only")
	require.NoError(t, err)
	assert.Equal(t, "Bearer tok", gh.auth.Load())
}

// A harness repository is a few small text files: a download past the
// cap is refused, and nothing of it is left in the cache.
func TestDownloadOverTheCapIsRefused(t *testing.T) {
	big := make([]byte, tarballMax+1) // random, so gzip can't shrink it
	_, err := rand.Read(big)
	require.NoError(t, err)
	s, _ := newStore(t, map[string]string{"pr-only/CLAUDE.md": string(big)})
	_, _, err = s.Resolve(context.Background(), "pr-only")
	assert.ErrorContains(t, err, "the download is over 20.0 MB")
	_, err = os.Stat(filepath.Join(s.Cache, "o", "h", fakeSHA))
	assert.True(t, os.IsNotExist(err), "a refused download isn't cached")
}

// A tarball can't write outside the cache.
func TestExtractTarRefusesEscapes(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	require.NoError(t, tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "../evil", Mode: 0o644, Size: 1}))
	_, _ = tw.Write([]byte("x"))
	require.NoError(t, tw.Close())
	assert.ErrorContains(t, extractTar(&buf, t.TempDir()), "outside the destination")
}

func TestRepoSetting(t *testing.T) {
	s := &Store{Dir: t.TempDir(), Cache: t.TempDir(), Repo: "not a repo"}
	_, err := s.List(context.Background())
	assert.ErrorContains(t, err, "use owner/name")
	assert.Equal(t, DefaultRepo, (&Store{}).repo())
}

// Yours come first, then the repository's that yours don't shadow; each
// says what it is and whether it can be used.
func TestList(t *testing.T) {
	s, gh := newStore(t, repoFiles)
	ctx := context.Background()
	writeFile(t, filepath.Join(s.Dir, "docs"), "CLAUDE.md", "# Docs only rules\n\nbody")
	writeFile(t, filepath.Join(s.Dir, "docs"), "harness.json", `{"label":"Docs","description":"Edits docs"}`)
	writeFile(t, filepath.Join(s.Dir, "default"), "CLAUDE.md", "\n## Fallback rules\n")
	writeFile(t, filepath.Join(s.Dir, "default"), ModelFile, `{"model":"sonnet","effort":"high"}`)
	writeFile(t, filepath.Join(s.Dir, "empty"), "notes.txt", "x")

	es, err := s.List(ctx)
	require.NoError(t, err)
	got := map[string]Entry{}
	var order []string
	for _, e := range es {
		got[e.Name] = e
		order = append(order, e.Name)
	}
	assert.Equal(t, []string{"default", "docs", "empty", "other", "pr-only"}, order)
	assert.Equal(t, "o/h", got["pr-only"].Source)
	assert.Equal(t, "never merge", got["pr-only"].Description)
	assert.Equal(t, []string{"CLAUDE.md", "managed-settings.json", "commands"}, got["pr-only"].Files)
	assert.Equal(t, Entry{Name: "docs", Label: "Docs", Description: "Edits docs", Source: "yours",
		Dir: filepath.Join(s.Dir, "docs"), Files: []string{"CLAUDE.md"}}, got["docs"])
	assert.True(t, got["default"].Default)
	assert.Equal(t, "sonnet/high", got["default"].Model, "the model its runs get is listed with it")
	assert.Equal(t, "Fallback rules", got["default"].Description)
	assert.NotEmpty(t, got["empty"].Error, "a directory with no rules can't be used")

	// One of your own named pr-only shadows the repository's.
	writeFile(t, filepath.Join(s.Dir, "pr-only"), "CLAUDE.md", "# Mine")
	es, err = s.List(ctx)
	require.NoError(t, err)
	var sources []string
	for _, e := range es {
		if e.Name == "pr-only" {
			sources = append(sources, e.Source)
		}
	}
	assert.Equal(t, []string{"yours"}, sources)

	// The repository out of reach, and never fetched: yours all the same.
	gh.down.Store(true)
	require.NoError(t, os.RemoveAll(s.Cache))
	es, err = s.List(ctx)
	assert.ErrorContains(t, err, "harnesses from o/h@main")
	assert.Len(t, es, 4)
	assert.False(t, strings.Contains(err.Error(), "\n"))
}
