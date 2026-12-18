package forge

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// routedGitHub answers each "METHOD /path" from routes (a func of the
// page asked for), 404 for anything else, recording every request as
// "METHOD /path?query" with its body.
func routedGitHub(t *testing.T, routes map[string]func(page int) (int, string)) (*GitHub, *[]string, *[]map[string]any) {
	var seen []string
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		_ = json.Unmarshal(raw, &b)
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		bodies = append(bodies, b)
		route, ok := routes[r.Method+" "+r.URL.Path]
		if !ok {
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"message":"Not Found"}`)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		status, answer := route(page)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	return &GitHub{API: srv.URL, Token: "tok"}, &seen, &bodies
}

func answer(s string) func(int) (int, string) { return func(int) (int, string) { return 200, s } }

// The backlog is the issues with its label, with their history in their
// comments: every page of both is read, oldest comment first, and the
// pull requests GitHub lists among issues aren't tasks.
func TestIssuesAreTheLabelledOnesWithTheirComments(t *testing.T) {
	old := perPage
	perPage = 2
	t.Cleanup(func() { perPage = old })
	g, seen, _ := routedGitHub(t, map[string]func(int) (int, string){
		"GET /repos/acme/api/issues": func(page int) (int, string) {
			switch page {
			case 1:
				return 200, `[{"number":3,"html_url":"https://github.com/acme/api/issues/3","title":"bump Go","body":"and fix what breaks","labels":[{"name":"onctl:queued"},{"name":"onctl:p1"}]},
				{"number":4,"title":"a PR","pull_request":{"url":"x"}}]`
			default:
				return 200, `[{"number":5,"title":"docs","body":null,"labels":[{"name":"onctl:queued"}]}]`
			}
		},
		"GET /repos/acme/api/issues/3/comments": func(page int) (int, string) {
			if page == 1 {
				return 200, `[{"id":1,"body":"first","user":{"login":"cd"},"created_at":"2026-11-29T10:00:00Z"},{"id":2,"body":"second","user":{"login":"bot"},"created_at":"2026-11-29T11:00:00Z"}]`
			}
			return 200, `[{"id":3,"body":"third","user":{"login":"cd"},"created_at":"2026-11-29T12:00:00Z"}]`
		},
		"GET /repos/acme/api/issues/5/comments": answer(`[]`),
	})
	issues, err := g.Issues(t.Context(), "acme/api", "onctl:queued")
	require.NoError(t, err)
	require.Len(t, issues, 2)
	assert.Equal(t, Issue{Number: 3, URL: "https://github.com/acme/api/issues/3", Title: "bump Go", Body: "and fix what breaks", Labels: []string{"onctl:queued", "onctl:p1"},
		Comments: []Comment{
			{ID: 1, Author: "cd", Body: "first", Created: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)},
			{ID: 2, Author: "bot", Body: "second", Created: time.Date(2026, 11, 29, 11, 0, 0, 0, time.UTC)},
			{ID: 3, Author: "cd", Body: "third", Created: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)},
		}}, issues[0])
	assert.Equal(t, 5, issues[1].Number)
	assert.Empty(t, issues[1].Comments)
	assert.Equal(t, "GET /repos/acme/api/issues?state=open&labels=onctl%3Aqueued&per_page=2&page=1", (*seen)[0], "only open issues with the label")
	assert.Equal(t, "GET /repos/acme/api/issues/3/comments?per_page=2&page=1", (*seen)[2])
}

// A new task is an issue with its labels on from the start, so it's in
// the backlog as soon as it exists.
func TestNewIssue(t *testing.T) {
	g, seen, bodies := routedGitHub(t, map[string]func(int) (int, string){
		"POST /repos/acme/api/issues": answer(`{"number":12,"html_url":"https://github.com/acme/api/issues/12"}`),
	})
	it, err := g.NewIssue(t.Context(), "acme/api", "bump Go", "and fix what breaks", []string{"onctl:queued"})
	require.NoError(t, err)
	assert.Equal(t, &Issue{Number: 12, URL: "https://github.com/acme/api/issues/12", Title: "bump Go", Body: "and fix what breaks", Labels: []string{"onctl:queued"}}, it)
	assert.Equal(t, []string{"POST /repos/acme/api/issues"}, *seen)
	assert.Equal(t, map[string]any{"title": "bump Go", "body": "and fix what breaks", "labels": []any{"onctl:queued"}}, (*bodies)[0])
}

// Moving a task to another state adds the new label before taking the
// old one off, so a failure in between leaves it in both, not in none --
// and a label it doesn't have any more is no error.
func TestRelabelAddsBeforeItRemoves(t *testing.T) {
	g, seen, bodies := routedGitHub(t, map[string]func(int) (int, string){
		"POST /repos/acme/api/issues/3/labels":                answer(`[]`),
		"DELETE /repos/acme/api/issues/3/labels/onctl:queued": answer(`[]`),
	})
	require.NoError(t, g.Relabel(t.Context(), "acme/api", 3, []string{"onctl:active"}, []string{"onctl:queued", "onctl:gone", "needs you/me"}))
	assert.Equal(t, []string{
		"POST /repos/acme/api/issues/3/labels",
		"DELETE /repos/acme/api/issues/3/labels/onctl:queued",
		"DELETE /repos/acme/api/issues/3/labels/onctl:gone",
		"DELETE /repos/acme/api/issues/3/labels/needs%20you%2Fme",
	}, *seen, "a label's name stays one path segment")
	assert.Equal(t, map[string]any{"labels": []any{"onctl:active"}}, (*bodies)[0])

	g, _, _ = routedGitHub(t, map[string]func(int) (int, string){
		"POST /repos/acme/api/issues/3/labels": func(int) (int, string) { return 403, `{"message":"Resource not accessible by integration"}` },
	})
	err := g.Relabel(t.Context(), "acme/api", 3, []string{"onctl:active"}, []string{"onctl:queued"})
	assert.ErrorContains(t, err, "Resource not accessible")
}

func TestComment(t *testing.T) {
	g, seen, bodies := routedGitHub(t, map[string]func(int) (int, string){
		"POST /repos/acme/api/issues/3/comments": answer(`{"id":9}`),
	})
	require.NoError(t, g.Comment(t.Context(), "acme/api", 3, "a code run started"))
	assert.Equal(t, []string{"POST /repos/acme/api/issues/3/comments"}, *seen)
	assert.Equal(t, map[string]any{"body": "a code run started"}, (*bodies)[0])

	err := g.Comment(t.Context(), "acme/api", 4, "x")
	var e *APIError
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 404, e.Status)
	assert.Equal(t, "GitHub: Not Found (404)", fmt.Sprint(err))
}

// GitHub can refuse a comment on an issue opened a moment before (422,
// Validation Failed) until the issue has reached every replica: the
// backlog's first comment on a new issue is asked for again rather than
// lost. Another refusal isn't, and a 422 that persists says why.
func TestCommentRetriesAFreshIssue(t *testing.T) {
	orig := commentWaits
	commentWaits = []time.Duration{0, 0}
	t.Cleanup(func() { commentWaits = orig })
	tries := 0
	g, seen, _ := routedGitHub(t, map[string]func(int) (int, string){
		"POST /repos/acme/api/issues/3/comments": func(int) (int, string) {
			if tries++; tries < 3 {
				return 422, `{"message":"Validation Failed","errors":[{"resource":"IssueComment","code":"unprocessable","field":"data"}]}`
			}
			return 201, `{"id":9}`
		},
		"POST /repos/acme/api/issues/4/comments": func(int) (int, string) {
			return 422, `{"message":"Validation Failed","errors":[{"message":"Body is too long (maximum is 65536 characters)"}]}`
		},
	})
	require.NoError(t, g.Comment(t.Context(), "acme/api", 3, "onctl: queued"))
	assert.Len(t, *seen, 3, "refused twice, then made")

	*seen = nil
	err := g.Comment(t.Context(), "acme/api", 4, "x")
	assert.EqualError(t, err, "GitHub: Validation Failed: Body is too long (maximum is 65536 characters) (422)")
	assert.Len(t, *seen, 3, "asked once and again after each wait, then given up")

	*seen = nil
	require.Error(t, g.Comment(t.Context(), "acme/api", 5, "x"))
	assert.Len(t, *seen, 1, "a 404 isn't asked again")
}

func TestCloseAndMe(t *testing.T) {
	g, seen, bodies := routedGitHub(t, map[string]func(int) (int, string){
		"PATCH /repos/acme/api/issues/3": answer(`{}`),
		"GET /user":                      answer(`{"login":"cd"}`),
	})
	require.NoError(t, g.Close(t.Context(), "acme/api", 3))
	assert.Equal(t, map[string]any{"state": "closed"}, (*bodies)[0])
	me, err := g.Me(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "cd", me)
	assert.Equal(t, []string{"PATCH /repos/acme/api/issues/3", "GET /user"}, *seen)

	g, _, _ = routedGitHub(t, map[string]func(int) (int, string){"GET /user": answer(`{}`)})
	_, err = g.Me(t.Context())
	assert.Error(t, err, "no login is no one")
}

// A repository is renamed under its owner; a name that would reach
// another path is refused before any request.
func TestRenameRepo(t *testing.T) {
	g, seen, bodies := routedGitHub(t, map[string]func(int) (int, string){"PATCH /repos/acme/shop": answer(`{}`)})
	require.NoError(t, g.RenameRepo(t.Context(), "acme/shop", "shop-project"))
	assert.Equal(t, map[string]any{"name": "shop-project"}, (*bodies)[0])
	assert.Error(t, g.RenameRepo(t.Context(), "acme/shop", "x/y"))
	assert.Len(t, *seen, 1)
}

// A project repository is created private, with a commit for the notes
// pull request to start from: under the user, or an organization.
func TestCreateRepo(t *testing.T) {
	g, seen, bodies := routedGitHub(t, map[string]func(int) (int, string){
		"GET /user":             answer(`{"login":"cd"}`),
		"POST /user/repos":      answer(`{}`),
		"POST /orgs/acme/repos": answer(`{}`),
	})
	require.NoError(t, g.CreateRepo(t.Context(), "cd", "shop-project", "shop"))
	assert.Equal(t, map[string]any{"name": "shop-project", "description": "shop", "private": true, "auto_init": true}, (*bodies)[1])
	require.NoError(t, g.CreateRepo(t.Context(), "acme", "shop-project", ""))
	assert.Equal(t, []string{"GET /user", "POST /user/repos", "GET /user", "POST /orgs/acme/repos"}, *seen)
}

// A session's pull request is found from its branch: GitHub's newest from
// owner:branch, merged or not; 0 when there's none.
func TestGitHubPRForBranch(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		if r.URL.Query().Get("head") == "o:onctl/abc" {
			_, _ = w.Write([]byte(`[{"number":42}]`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	g := &GitHub{API: srv.URL}
	n, err := g.PRForBranch(t.Context(), "o/r", "onctl/abc")
	if err != nil || n != 42 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if !strings.Contains(query, "state=all") {
		t.Errorf("a merged one counts too: %s", query)
	}
	if n, err := g.PRForBranch(t.Context(), "o/r", "other"); err != nil || n != 0 {
		t.Errorf("no pull request: n=%d err=%v", n, err)
	}
}
