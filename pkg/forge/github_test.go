package forge

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// request is one request a fake GitHub saw.
type request struct {
	Method, Path, Auth string
	Body               map[string]any
}

// fakeGitHub answers every request with status and answer, recording them.
func fakeGitHub(t *testing.T, status int, answer string) (*GitHub, *[]request) {
	var seen []request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		req := request{Method: r.Method, Path: r.URL.Path, Auth: r.Header.Get("Authorization")}
		_ = json.Unmarshal(raw, &req.Body)
		seen = append(seen, req)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	return &GitHub{API: srv.URL, GraphQL: srv.URL + "/graphql", Token: "tok"}, &seen
}

const prAnswer = `{"data":{"repository":{"pullRequest":{"state":"OPEN","mergeable":"MERGEABLE","headRefOid":"abc","baseRefName":"main",
"baseRef":{"compare":{"behindBy":2}},
"commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"%s","contexts":{"nodes":[
{"name":"test","conclusion":"FAILURE","checkSuite":{"workflowRun":{"databaseId":11}}},
{"name":"lint","conclusion":"TIMED_OUT","checkSuite":{"workflowRun":{"databaseId":11}}},
{"name":"build","conclusion":"SUCCESS","checkSuite":{"workflowRun":{"databaseId":12}}},
{"context":"ci/legacy","state":"ERROR"}
]}}}}]}}}}}`

// The backlog decides from one look at a pull request what happens next
// -- re-run CI, fix it, update the branch, or call it ready -- so the
// answer has to carry all of it: the failed checks' CI runs (each once:
// re-running one twice would charge an attempt twice), checks from the
// old status API too, and how far behind its base the branch is.
func TestPRReadsWhatTheBacklogDecidesOn(t *testing.T) {
	g, seen := fakeGitHub(t, 200, strings.Replace(prAnswer, "%s", "FAILURE", 1))
	pr, err := g.PR(t.Context(), "acme/api", 7, "boxctl/x")
	require.NoError(t, err)
	assert.Equal(t, &PR{State: "OPEN", Mergeable: "MERGEABLE", Head: "abc", Base: "main", Checks: "failure",
		Failed: []string{"test", "lint", "ci/legacy"}, FailedRunIDs: []int64{11}, BehindBy: 2}, pr)
	require.Len(t, *seen, 1)
	r := (*seen)[0]
	assert.Equal(t, "/graphql", r.Path)
	assert.Equal(t, "Bearer tok", r.Auth)
	assert.Equal(t, map[string]any{"owner": "acme", "name": "api", "n": float64(7), "head": "boxctl/x"}, r.Body["variables"])

	for state, want := range map[string]string{"SUCCESS": "success", "ERROR": "failure", "PENDING": "pending", "EXPECTED": "pending"} {
		g, _ := fakeGitHub(t, 200, strings.Replace(prAnswer, "%s", state, 1))
		pr, err := g.PR(t.Context(), "acme/api", 7, "x")
		require.NoError(t, err)
		assert.Equal(t, want, pr.Checks, state)
	}
}

// A head with no checks at all is "none", not pending: the backlog waits
// a little for CI to start, then takes it as having none.
func TestPRWithNoChecks(t *testing.T) {
	g, _ := fakeGitHub(t, 200, `{"data":{"repository":{"pullRequest":{"state":"MERGED","commits":{"nodes":[{"commit":{"statusCheckRollup":null}}]}}}}}`)
	pr, err := g.PR(t.Context(), "acme/api", 7, "x")
	require.NoError(t, err)
	assert.Equal(t, "none", pr.Checks)
	assert.Equal(t, "MERGED", pr.State)
}

// What went wrong is GitHub's own words, whichever API said it.
func TestGitHubSaysWhatWentWrong(t *testing.T) {
	g, _ := fakeGitHub(t, 200, `{"data":{"repository":null},"errors":[{"message":"Could not resolve to a Repository"}]}`)
	_, err := g.PR(t.Context(), "acme/gone", 7, "x")
	assert.ErrorContains(t, err, "Could not resolve")

	g, _ = fakeGitHub(t, 409, `{"message":"Head branch was modified"}`)
	err = g.Merge(t.Context(), "acme/api", 7, "squash", "abc")
	assert.ErrorContains(t, err, "Head branch was modified")
	assert.ErrorContains(t, err, "409")

	g, _ = fakeGitHub(t, 502, `<html>bad gateway</html>`)
	assert.ErrorContains(t, g.RerunFailed(t.Context(), "acme/api", 11), "502")
}

// Updating a branch and merging both name the head they expect, so
// neither acts on commits nobody has seen CI pass on: one pushed in
// between makes GitHub refuse.
func TestChangesNameTheHeadTheyExpect(t *testing.T) {
	g, seen := fakeGitHub(t, 200, `{}`)
	require.NoError(t, g.UpdateBranch(t.Context(), "acme/api", 7, "abc"))
	require.NoError(t, g.Merge(t.Context(), "acme/api", 7, "squash", "abc"))
	require.NoError(t, g.RerunFailed(t.Context(), "acme/api", 11))
	assert.Equal(t, []request{
		{Method: "PUT", Path: "/repos/acme/api/pulls/7/update-branch", Auth: "Bearer tok", Body: map[string]any{"expected_head_sha": "abc"}},
		{Method: "PUT", Path: "/repos/acme/api/pulls/7/merge", Auth: "Bearer tok", Body: map[string]any{"merge_method": "squash", "sha": "abc"}},
		{Method: "POST", Path: "/repos/acme/api/actions/runs/11/rerun-failed-jobs", Auth: "Bearer tok"},
	}, *seen)
}

// A merge without a head, or by a method GitHub doesn't have, is refused
// before anything is sent: GitHub would merge whatever the head is now.
func TestMergeRefusesWithoutAHead(t *testing.T) {
	g, seen := fakeGitHub(t, 200, `{}`)
	assert.Error(t, g.Merge(t.Context(), "acme/api", 7, "squash", ""))
	assert.Error(t, g.Merge(t.Context(), "acme/api", 7, "fast-forward", "abc"))
	assert.Empty(t, *seen)
}

// A repo goes into URL paths, so only owner/name is taken: nothing that
// would reach another endpoint.
func TestOnlyARepositoryGoesInAPath(t *testing.T) {
	g, seen := fakeGitHub(t, 200, `{}`)
	for _, bad := range []string{"acme", "acme/", "/api", "acme/api/pulls", "acme/api?x=1", "../x", "acme/..", "acme/a%2f"} {
		assert.Error(t, g.RerunFailed(t.Context(), bad, 1), bad)
	}
	assert.Empty(t, *seen)
}

func TestNewGitHubOnAnEnterpriseServer(t *testing.T) {
	g := NewGitHub("github.com", "t")
	assert.Equal(t, "https://api.github.com", g.API)
	assert.Equal(t, "https://api.github.com/graphql", g.GraphQL)
	g = NewGitHub("git.corp.example", "t")
	assert.Equal(t, "https://git.corp.example/api/v3", g.API)
	assert.Equal(t, "https://git.corp.example/api/graphql", g.GraphQL)
}

// The token is the one gh would use: its variables first, so CI and the
// server need no gh, then gh's login, so someone logged in needs nothing
// more. A GitHub Enterprise Server's token isn't github.com's.
func TestGitHubTokenAsGhFindsIt(t *testing.T) {
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho \"gh-$4\"\n"), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	for _, v := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		t.Setenv(v, "")
	}

	tok, err := GitHubToken(t.Context(), "github.com")
	require.NoError(t, err)
	assert.Equal(t, "gh-github.com", tok)

	t.Setenv("GITHUB_TOKEN", "env")
	tok, _ = GitHubToken(t.Context(), "github.com")
	assert.Equal(t, "env", tok)
	t.Setenv("GH_TOKEN", "gh-env")
	tok, _ = GitHubToken(t.Context(), "github.com")
	assert.Equal(t, "gh-env", tok)

	tok, _ = GitHubToken(t.Context(), "git.corp.example")
	assert.Equal(t, "gh-git.corp.example", tok, "github.com's variables aren't for another host")
	t.Setenv("GH_ENTERPRISE_TOKEN", "ent")
	tok, _ = GitHubToken(t.Context(), "git.corp.example")
	assert.Equal(t, "ent", tok)

	t.Setenv("PATH", t.TempDir())
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	_, err = GitHubToken(t.Context(), "github.com")
	assert.ErrorContains(t, err, "GH_TOKEN")
}

// A GET asked again carries the ETag of the last answer, and a 304 gives
// that answer back: GitHub doesn't count a 304 against the rate limit, and
// the Board asks for the same issues and comments every 15 seconds.
func TestGitHubReusesUnchangedAnswers(t *testing.T) {
	var asks []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asks = append(asks, r.Header.Get("If-None-Match"))
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write([]byte(`[{"number":1,"title":"t","labels":[]}]`))
	}))
	defer srv.Close()
	g := &GitHub{API: srv.URL, Token: "tok-etag-test"}
	for range 2 {
		raw, err := g.do(t.Context(), http.MethodGet, srv.URL+"/repos/o/r/issues", nil)
		if err != nil || !strings.Contains(string(raw), `"number":1`) {
			t.Fatalf("raw=%s err=%v", raw, err)
		}
	}
	if len(asks) != 2 || asks[0] != "" || asks[1] != `"v1"` {
		t.Errorf("If-None-Match sent: %q", asks)
	}

	// Another token's answer isn't reused: it may see other things.
	other := &GitHub{API: srv.URL, Token: "tok-other"}
	if _, err := other.do(t.Context(), http.MethodGet, srv.URL+"/repos/o/r/issues", nil); err != nil {
		t.Fatal(err)
	}
	if asks[2] != "" {
		t.Errorf("another token sent %q", asks[2])
	}
}
