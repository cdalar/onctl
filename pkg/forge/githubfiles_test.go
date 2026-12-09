package forge

import (
	"encoding/base64"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// routes is a fake GitHub answering each path (with its query) from a map,
// 404 for anything else.
func routes(t *testing.T, answers map[string]string) *GitHub {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, ok := answers[r.URL.RequestURI()]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"message":"Not Found"}`)
			return
		}
		_, _ = io.WriteString(w, a)
	}))
	t.Cleanup(srv.Close)
	return &GitHub{API: srv.URL, Token: "tok"}
}

// Overlay notes are read through File: a missing notes file means "no
// notes yet" (the module is flagged), so it has to be told apart from a
// failure, and each path segment must be escaped so a module name can't
// reach another endpoint.
func TestFile(t *testing.T) {
	body := "---\nverified: abc\n---\n# notes\n"
	g := routes(t, map[string]string{
		"/repos/acme/overlay/contents/repos/cli/modules/my%20mod/AGENTS.md": fmt.Sprintf(`{"type":"file","encoding":"base64","content":%q}`,
			// GitHub wraps base64 at 60 columns.
			strings.Join(chunk(base64.StdEncoding.EncodeToString([]byte(body)), 60), "\n")),
		"/repos/acme/overlay/contents/repos": `[{"type":"dir"}]`,
	})
	got, err := g.File(t.Context(), "acme/overlay", "repos/cli/modules/my mod/AGENTS.md")
	require.NoError(t, err)
	assert.Equal(t, body, string(got))

	_, err = g.File(t.Context(), "acme/overlay", "repos/cli/modules/none/AGENTS.md")
	assert.ErrorIs(t, err, fs.ErrNotExist)

	_, err = g.File(t.Context(), "acme/overlay", "repos")
	require.Error(t, err)
	assert.NotErrorIs(t, err, fs.ErrNotExist, "a directory is not a missing file")
}

func chunk(s string, n int) []string {
	var out []string
	for len(s) > n {
		out, s = append(out, s[:n]), s[n:]
	}
	return append(out, s)
}

// Head is the commit a task's clone starts from, so it must be the
// default branch's tip, whatever that branch is called.
func TestHead(t *testing.T) {
	g := routes(t, map[string]string{
		"/repos/acme/api":               `{"default_branch":"trunk"}`,
		"/repos/acme/api/commits/trunk": `{"sha":"deadbeef"}`,
		"/repos/acme/api/commits/main":  `{"sha":"wrong"}`,
	})
	branch, sha, err := g.Head(t.Context(), "acme/api")
	require.NoError(t, err)
	assert.Equal(t, "trunk", branch)
	assert.Equal(t, "deadbeef", sha)
}

// Changed decides whether a module's notes are stale: a rename out of a
// module counts against it, and a list GitHub may have cut short must
// not pass as "nothing changed here".
func TestChanged(t *testing.T) {
	g := routes(t, map[string]string{
		"/repos/acme/api/compare/abc...def": `{"files":[{"filename":"a.go"},{"filename":"new/b.go","previous_filename":"pkg/old/b.go"}]}`,
		"/repos/acme/api/compare/big...def": `{"files":[` + strings.TrimSuffix(strings.Repeat(`{"filename":"x"},`, compareFileLimit), ",") + `]}`,
	})
	files, err := g.Changed(t.Context(), "acme/api", "abc", "def")
	require.NoError(t, err)
	assert.Equal(t, []string{"a.go", "new/b.go", "pkg/old/b.go"}, files)

	_, err = g.Changed(t.Context(), "acme/api", "big", "def")
	assert.ErrorContains(t, err, "more than GitHub lists")

	_, err = g.Changed(t.Context(), "acme/api", "unknown", "def")
	assert.ErrorContains(t, err, "Not Found")
}

// A blocker no longer in the backlog's list is either finished (closed,
// onctl:done), called off, or never was an issue: IssueState has to tell
// the three apart, a pull request's number included.
func TestIssueState(t *testing.T) {
	g := routes(t, map[string]string{
		"/repos/acme/shop/issues/12": `{"state":"closed","labels":[{"name":"onctl:done"},{"name":"repo:web"}]}`,
		"/repos/acme/shop/issues/13": `{"state":"open","labels":[],"pull_request":{}}`,
	})
	state, labels, err := g.IssueState(t.Context(), "acme/shop", 12)
	require.NoError(t, err)
	assert.Equal(t, "closed", state)
	assert.Equal(t, []string{"onctl:done", "repo:web"}, labels)

	_, _, err = g.IssueState(t.Context(), "acme/shop", 13)
	assert.ErrorIs(t, err, fs.ErrNotExist, "a pull request isn't an issue to wait for")
	_, _, err = g.IssueState(t.Context(), "acme/shop", 99)
	assert.ErrorIs(t, err, fs.ErrNotExist)
}
