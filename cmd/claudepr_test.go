package cmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckPRFlags(t *testing.T) {
	for _, c := range []struct {
		pr    int
		repos []string
		want  string
	}{
		{0, nil, ""},
		{7, []string{"o/r"}, ""},
		{-1, []string{"o/r"}, "use a pull request number"},
		{7, []string{"o/a", "o/b"}, "single --repo"},
	} {
		err := checkPRFlags(c.pr, c.repos)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("checkPRFlags(%d, %v) = %v, want %q", c.pr, c.repos, err, c.want)
		}
	}
}

// withPullRequests stands in for GitHub: o/r's pull requests 1 (open, in
// the repository), 2 (closed), 3 (from a fork) and 4 (its fork deleted).
func withPullRequests(t *testing.T) {
	t.Helper()
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer github_pat_test" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/repos/o/r/pulls/1":
			_, _ = w.Write([]byte(`{"number":1,"state":"open","head":{"ref":"fix/x","repo":{"full_name":"o/r"}},"base":{"ref":"main"}}`))
		case "/repos/o/r/pulls/2":
			_, _ = w.Write([]byte(`{"number":2,"state":"closed","head":{"ref":"y","repo":{"full_name":"o/r"}}}`))
		case "/repos/o/r/pulls/3":
			_, _ = w.Write([]byte(`{"number":3,"state":"open","head":{"ref":"main","repo":{"full_name":"fork/r"}}}`))
		case "/repos/o/r/pulls/4":
			_, _ = w.Write([]byte(`{"number":4,"state":"open","head":{"ref":"z","repo":null}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gh.Close)
	old := githubAPI
	githubAPI = gh.URL
	t.Cleanup(func() { githubAPI = old })
}

// A --pr run pushes to the pull request's branch with the box's token,
// which only works for an open pull request whose branch is in the
// repository itself.
func TestPRBranch(t *testing.T) {
	withPullRequests(t)
	ctx := context.Background()
	if b, err := prBranch(ctx, "o/r", 1, "github_pat_test"); err != nil || b != "fix/x" {
		t.Errorf("open PR: %q, %v", b, err)
	}
	for n, want := range map[int]string{2: "is closed", 3: "fork", 4: "fork", 5: "no pull request #5"} {
		if _, err := prBranch(ctx, "o/r", n, "github_pat_test"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("#%d: %v, want %q", n, err, want)
		}
	}
}

// A fork's branch can't be pushed with the token the box has, so the run
// is refused before a box is made for it.
func TestPRFromForkIsRefused(t *testing.T) {
	withRepoRun(t)
	withPullRequests(t)
	claudeRepos, claudePR = []string{"o/r"}, 3
	_, err := repoRun(claudeCmd, nil)
	require.ErrorContains(t, err, "fork")
}

// --pr is a session on the pull request's branch as it is, not one to
// create, on a box of its own -- the repository's shared box may hold
// another branch -- labelled with the pull request, with the token in the
// agent's environment, and a way back that names the box.
func TestPRSessionWorksOnThePullRequestsBranch(t *testing.T) {
	withRepoRun(t)
	withPullRequests(t)
	claudeRepos, claudePR = []string{"o/r"}, 1
	o, err := repoRun(claudeCmd, nil)
	require.NoError(t, err)
	assert.Equal(t, "fix/x", o.Branch)
	assert.True(t, o.BranchExists)
	assert.Regexp(t, `^r-pr-1-[0-9a-f]{4}$`, o.Box)
	assert.Equal(t, boxrun.GitHubEnv, o.GitHub)
	assert.Equal(t, "repo", o.Spec.Labels[boxrun.LabelRun])
	assert.Equal(t, "1", o.Spec.Labels[boxrun.LabelPR])
	assert.Equal(t, "fix/x", o.Spec.Labels[boxrun.LabelBranch])
	assert.Equal(t, "onctl -p boxes agent --repo o/r --box "+o.Box, o.AttachHint)
}

// GitHub names a repository in the case it was created with, whatever
// case --repo was typed in: that difference is not a fork.
func TestPRBranchIgnoresTheRepositorysCase(t *testing.T) {
	withPullRequests(t)
	old := lookupPR
	t.Cleanup(func() { lookupPR = old })
	lookupPR = func(ctx context.Context, repo string, n int, token string) (*pullRequest, error) {
		return old(ctx, "o/r", n, token)
	}
	b, err := prBranch(context.Background(), "O/R", 1, "github_pat_test")
	if err != nil || b != "fix/x" {
		t.Errorf("%q, %v", b, err)
	}
}

// withAzurePullRequests stands in for an Azure DevOps server: pull
// requests 7 (open), 8 (completed) and 9 (from a fork) of the repository
// whose URL it returns, in a project with a space in its name.
func withAzurePullRequests(t *testing.T) string {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pat, _ := r.BasicAuth(); pat != "ado-pat-real" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/Coll/Web Shop/_apis/git/repositories/web/pullrequests/7":
			_, _ = w.Write([]byte(`{"status":"active","sourceRefName":"refs/heads/fix/x"}`))
		case "/Coll/Web Shop/_apis/git/repositories/web/pullrequests/8":
			_, _ = w.Write([]byte(`{"status":"completed","sourceRefName":"refs/heads/y"}`))
		case "/Coll/Web Shop/_apis/git/repositories/web/pullrequests/9":
			_, _ = w.Write([]byte(`{"status":"active","sourceRefName":"refs/heads/main","forkSource":{"name":"refs/heads/main"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = old })
	return srv.URL + "/Coll/Web%20Shop/_git/web"
}

// The same rules as on GitHub: only an open pull request, whose branch is
// in the repository the proxy lets the box push to.
func TestAzurePRBranch(t *testing.T) {
	repo := withAzurePullRequests(t)
	ctx := context.Background()
	b, err := prBranch(ctx, repo, 7, "ado-pat-real")
	require.NoError(t, err)
	assert.Equal(t, "fix/x", b)
	for n, want := range map[int]string{8: "is completed", 9: "fork", 10: "#10"} {
		_, err := prBranch(ctx, repo, n, "ado-pat-real")
		assert.ErrorContains(t, err, want)
	}
}

// A pull request on Azure DevOps: its own branch, and the PAT for the
// proxy only.
func TestPRSessionOnAzureDevOps(t *testing.T) {
	withRepoRun(t)
	withEgress(t, egressProxy, claudeAuthAuto)
	t.Setenv("ONCTL_GITHUB_TOKEN", "")
	t.Setenv("ONCTL_ADO_PAT", "ado-pat-real")
	repo := withAzurePullRequests(t)
	claudeRepos, claudePR = []string{repo}, 7

	o, err := repoRun(claudeCmd, nil)
	require.NoError(t, err)
	assert.Equal(t, "fix/x", o.Branch)
	assert.True(t, o.BranchExists, "the branch is the pull request's, not one to create")
	assert.Equal(t, "ado-pat-real", o.Spec.EgressSecrets["azuredevops"])
	assert.NotContains(t, o.Env+o.Prompt+strings.Join(o.Args, " "), "ado-pat-real")
}
