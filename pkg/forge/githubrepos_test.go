package forge

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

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

// Me is the login GitHub answers /user with; no login is no one.
func TestMe(t *testing.T) {
	g, _, _ := routedGitHub(t, map[string]func(int) (int, string){"GET /user": answer(`{"login":"cd"}`)})
	me, err := g.Me(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "cd", me)

	g, _, _ = routedGitHub(t, map[string]func(int) (int, string){"GET /user": answer(`{}`)})
	_, err = g.Me(t.Context())
	assert.Error(t, err, "no login is no one")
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

// A 422 says what GitHub refused, from its errors detail: "Validation
// Failed" alone doesn't tell a name taken from a name refused.
func TestValidationFailedSaysWhy(t *testing.T) {
	g, _, _ := routedGitHub(t, map[string]func(int) (int, string){
		"GET /user": answer(`{"login":"cd"}`),
		"POST /user/repos": func(int) (int, string) {
			return 422, `{"message":"Validation Failed","errors":[{"resource":"Repository","code":"custom","field":"name","message":"name already exists on this account"},{"resource":"Repository","field":"name","code":"invalid"}]}`
		},
	})
	err := g.CreateRepo(t.Context(), "cd", "shop-project", "")
	assert.EqualError(t, err, "GitHub: Validation Failed: name already exists on this account; Repository name invalid (422)")
}
