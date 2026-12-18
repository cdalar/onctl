package forge

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// azureCall is one request a fake Azure DevOps saw.
type azureCall struct {
	Method, URI, Auth string
	Body              any
}

// fakeAzure answers each "METHOD /path" from routes (called with how many
// times that route was asked before), 404 for anything else, recording
// every request.
func fakeAzure(t *testing.T, routes map[string]func(n int) (int, string)) (*AzureDevOps, *[]azureCall) {
	var seen []azureCall
	asked := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		c := azureCall{Method: r.Method, URI: r.URL.RequestURI(), Auth: r.Header.Get("Authorization")}
		_ = json.Unmarshal(raw, &c.Body)
		seen = append(seen, c)
		key := r.Method + " " + r.URL.Path
		route, ok := routes[key]
		if !ok {
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"message":"TF401019: no such thing"}`)
			return
		}
		status, answer := route(asked[key])
		asked[key]++
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	return NewAzureDevOps(srv.URL+"/DefaultCollection/", "pat"), &seen
}

func ok(s string) func(int) (int, string) { return func(int) (int, string) { return 200, s } }

const (
	azRepo   = "/DefaultCollection/Web%20Shop/_apis/git/repositories/api"
	azPRPath = "/DefaultCollection/Web Shop/_apis/git/repositories/api/pullrequests/7"
	azPR     = `{"status":"active","mergeStatus":"succeeded","sourceRefName":"refs/heads/onctl/x","targetRefName":"refs/heads/main",
	"lastMergeSourceCommit":{"commitId":"abc"},"repository":{"project":{"id":"p-1"}}}`
)

// policies is a policy evaluations answer: a reviewer policy (not a
// check) and build validations in the given states, build 40+i each.
func policies(states ...string) string {
	v := []map[string]any{{"status": "rejected", "configuration": map[string]any{"type": map[string]any{"id": "fa4e907d-c16b-4a4c-9dfa-4906e5d171dd"}}}}
	for i, s := range states {
		v = append(v, map[string]any{"status": s,
			"configuration": map[string]any{"type": map[string]any{"id": buildPolicy}, "settings": map[string]any{"displayName": "ci-" + s}},
			"context":       map[string]any{"buildId": 40 + i}})
	}
	out, _ := json.Marshal(map[string]any{"value": v})
	return string(out)
}

// The backlog decides from one look at a pull request what happens next,
// the same on every forge: Azure DevOps' statuses and build validation
// policies have to come out as GitHub's do. A rejected reviewer policy is
// no failed check -- a person, not CI, holds it -- and each failed
// build's ID is what RerunFailed retries.
func TestAzurePRReadsWhatTheBacklogDecidesOn(t *testing.T) {
	a, seen := fakeAzure(t, map[string]func(int) (int, string){
		"GET " + azPRPath: ok(azPR),
		"GET /DefaultCollection/Web Shop/_apis/policy/evaluations":                 ok(policies("rejected", "approved", "broken")),
		"GET /DefaultCollection/Web Shop/_apis/git/repositories/api/diffs/commits": ok(`{"behindCount":3,"aheadCount":1}`),
	})
	pr, err := a.PR(t.Context(), "Web Shop/api", 7, "onctl/x")
	require.NoError(t, err)
	assert.Equal(t, &PR{State: "OPEN", Mergeable: "MERGEABLE", Head: "abc", Base: "main", Checks: "failure",
		Failed: []string{"ci-rejected", "ci-broken"}, FailedRunIDs: []int64{40, 42}, BehindBy: 3}, pr)

	require.Len(t, *seen, 3)
	assert.Equal(t, "Basic "+base64.StdEncoding.EncodeToString([]byte(":pat")), (*seen)[0].Auth, "a PAT goes as Basic with no user")
	assert.Contains(t, (*seen)[1].URI, "artifactId=vstfs%3A%2F%2F%2FCodeReview%2FCodeReviewId%2Fp-1%2F7")
	assert.Contains(t, (*seen)[2].URI, "baseVersion=main&baseVersionType=branch&targetVersion=onctl%2Fx&targetVersionType=branch")
}

func TestAzurePRChecksAndStates(t *testing.T) {
	for _, tc := range []struct {
		name, pr, policies string
		want               PR
	}{
		{"all builds passed", azPR, policies("approved", "notApplicable"), PR{State: "OPEN", Mergeable: "MERGEABLE", Checks: "success"}},
		{"a build still running", azPR, policies("approved", "running"), PR{State: "OPEN", Mergeable: "MERGEABLE", Checks: "pending"}},
		{"a build queued", azPR, policies("queued"), PR{State: "OPEN", Mergeable: "MERGEABLE", Checks: "pending"}},
		// No build validation at all is "none": the backlog waits a little
		// for CI, then takes the PR as having none.
		{"no build policy", azPR, policies(), PR{State: "OPEN", Mergeable: "MERGEABLE", Checks: "none"}},
		{"conflicts", `{"status":"active","mergeStatus":"conflicts"}`, policies(), PR{State: "OPEN", Mergeable: "CONFLICTING", Checks: "none"}},
		{"merge not worked out yet", `{"status":"active","mergeStatus":"queued"}`, policies(), PR{State: "OPEN", Mergeable: "UNKNOWN", Checks: "none"}},
		{"completed", `{"status":"completed","mergeStatus":"succeeded"}`, policies(), PR{State: "MERGED", Mergeable: "MERGEABLE", Checks: "none"}},
		{"abandoned", `{"status":"abandoned","mergeStatus":"notSet"}`, policies(), PR{State: "CLOSED", Mergeable: "UNKNOWN", Checks: "none"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := fakeAzure(t, map[string]func(int) (int, string){
				"GET " + azPRPath: ok(tc.pr),
				"GET /DefaultCollection/Web Shop/_apis/policy/evaluations":                 ok(tc.policies),
				"GET /DefaultCollection/Web Shop/_apis/git/repositories/api/diffs/commits": ok(`{"behindCount":0}`),
			})
			pr, err := a.PR(t.Context(), "Web Shop/api", 7, "onctl/x")
			require.NoError(t, err)
			assert.Equal(t, tc.want.State, pr.State)
			assert.Equal(t, tc.want.Mergeable, pr.Mergeable)
			assert.Equal(t, tc.want.Checks, pr.Checks)
		})
	}
}

// Azure DevOps answers a token it doesn't take with a 203 and its sign-in
// page; read as success, that page would be a pull request of zeroes.
func TestAzureRefusedTokenIsAnError(t *testing.T) {
	a, _ := fakeAzure(t, map[string]func(int) (int, string){
		"GET " + azPRPath: func(int) (int, string) { return 203, "<html>sign in</html>" },
	})
	_, err := a.PR(t.Context(), "Web Shop/api", 7, "x")
	var e *APIError
	require.ErrorAs(t, err, &e)
	assert.Equal(t, 401, e.Status)
	assert.Equal(t, "Azure DevOps: the token was refused (401)", err.Error())
}

func TestAzureErrorsAreAzureDevOpsOwnWords(t *testing.T) {
	a, _ := fakeAzure(t, nil)
	_, err := a.PR(t.Context(), "Web Shop/api", 7, "x")
	assert.EqualError(t, err, "Azure DevOps: TF401019: no such thing (404)")
}

// A repo is project/repository; anything else would put more than a
// repository in the URL's path.
func TestAzureRefusesWhatIsntARepository(t *testing.T) {
	a, seen := fakeAzure(t, nil)
	for _, repo := range []string{"api", "shop/api/extra", "../api", "shop/a?b"} {
		_, err := a.PR(t.Context(), repo, 7, "x")
		assert.Error(t, err, repo)
		assert.Error(t, a.Merge(t.Context(), repo, 7, "squash", "abc"), repo)
	}
	assert.Empty(t, *seen)
}

func TestAzureRerunFailedRetriesTheBuild(t *testing.T) {
	a, seen := fakeAzure(t, map[string]func(int) (int, string){
		"PATCH /DefaultCollection/Web Shop/_apis/build/builds/42": ok(`{}`),
	})
	require.NoError(t, a.RerunFailed(t.Context(), "Web Shop/api", 42))
	require.Len(t, *seen, 1)
	assert.Contains(t, (*seen)[0].URI, "retry=true")
}

// Merge completes the PR only at the head CI passed on: Azure DevOps
// refuses to complete one whose lastMergeSourceCommit isn't its newest,
// so a push after CI can't slip in. The backlog's methods map onto
// Azure DevOps' own merge strategies.
func TestAzureMergeIsAtTheHeadCIPassedOn(t *testing.T) {
	for method, strategy := range map[string]string{"merge": "noFastForward", "squash": "squash", "rebase": "rebase"} {
		a, seen := fakeAzure(t, map[string]func(int) (int, string){"PATCH " + azPRPath: ok(`{}`)})
		require.NoError(t, a.Merge(t.Context(), "Web Shop/api", 7, method, "abc"))
		require.Len(t, *seen, 1)
		assert.Equal(t, map[string]any{"status": "completed", "lastMergeSourceCommit": map[string]any{"commitId": "abc"},
			"completionOptions": map[string]any{"mergeStrategy": strategy}}, (*seen)[0].Body, method)
	}
	a, seen := fakeAzure(t, nil)
	assert.Error(t, a.Merge(t.Context(), "Web Shop/api", 7, "fast-forward", "abc"))
	assert.Error(t, a.Merge(t.Context(), "Web Shop/api", 7, "squash", ""), "no head, no merge")
	assert.Empty(t, *seen)
}

func fastMerges(t *testing.T) {
	poll := mergePoll
	mergePoll = time.Millisecond
	t.Cleanup(func() { mergePoll = poll })
}

// Azure DevOps has no update-branch call, so UpdateBranch makes the merge
// of the base into the branch and moves the branch to it -- from head
// only, so a push since the backlog looked isn't overwritten.
func TestAzureUpdateBranchMergesTheBaseInFromHead(t *testing.T) {
	fastMerges(t)
	a, seen := fakeAzure(t, map[string]func(int) (int, string){
		"GET " + azPRPath: ok(azPR),
		"GET /DefaultCollection/Web Shop/_apis/git/repositories/api/refs":    ok(`{"value":[{"name":"refs/heads/main-old","objectId":"old"},{"name":"refs/heads/main","objectId":"base1"}]}`),
		"POST /DefaultCollection/Web Shop/_apis/git/repositories/api/merges": ok(`{"mergeOperationId":5,"status":"queued"}`),
		"GET /DefaultCollection/Web Shop/_apis/git/repositories/api/merges/5": func(n int) (int, string) {
			if n == 0 {
				return 200, `{"mergeOperationId":5,"status":"inProgress"}`
			}
			return 200, `{"mergeOperationId":5,"status":"completed","detailedStatus":{"mergeCommitId":"m1"}}`
		},
		"POST /DefaultCollection/Web Shop/_apis/git/repositories/api/refs": ok(`{"value":[{"success":true,"updateStatus":"succeeded"}]}`),
	})
	require.NoError(t, a.UpdateBranch(t.Context(), "Web Shop/api", 7, "abc"))

	calls := *seen
	require.Len(t, calls, 6)
	assert.Equal(t, []any{"abc", "base1"}, calls[2].Body.(map[string]any)["parents"], "the head and the base's newest commit, not a stale one")
	assert.Equal(t, []any{map[string]any{"name": "refs/heads/onctl/x", "oldObjectId": "abc", "newObjectId": "m1"}}, calls[5].Body)
	assert.Contains(t, calls[0].URI, azRepo)
}

// The ref update answers 200 even when it refuses -- the branch moved
// since -- so the refusal has to be read out of the answer.
func TestAzureUpdateBranchRefusedRefIsAnError(t *testing.T) {
	fastMerges(t)
	a, _ := fakeAzure(t, map[string]func(int) (int, string){
		"GET " + azPRPath: ok(azPR),
		"GET /DefaultCollection/Web Shop/_apis/git/repositories/api/refs":    ok(`{"value":[{"name":"refs/heads/main","objectId":"base1"}]}`),
		"POST /DefaultCollection/Web Shop/_apis/git/repositories/api/merges": ok(`{"mergeOperationId":5,"status":"completed","detailedStatus":{"mergeCommitId":"m1"}}`),
		"POST /DefaultCollection/Web Shop/_apis/git/repositories/api/refs":   ok(`{"value":[{"success":false,"updateStatus":"staleOldObjectId"}]}`),
	})
	assert.EqualError(t, a.UpdateBranch(t.Context(), "Web Shop/api", 7, "abc"), "moving refs/heads/onctl/x to the merge: staleOldObjectId")
}

// A merge that conflicts leaves the branch alone, and says why.
func TestAzureUpdateBranchConflictLeavesTheBranch(t *testing.T) {
	fastMerges(t)
	a, seen := fakeAzure(t, map[string]func(int) (int, string){
		"GET " + azPRPath: ok(azPR),
		"GET /DefaultCollection/Web Shop/_apis/git/repositories/api/refs":    ok(`{"value":[{"name":"refs/heads/main","objectId":"base1"}]}`),
		"POST /DefaultCollection/Web Shop/_apis/git/repositories/api/merges": ok(`{"mergeOperationId":5,"status":"failed","detailedStatus":{"conflicts":[{},{}]}}`),
	})
	assert.EqualError(t, a.UpdateBranch(t.Context(), "Web Shop/api", 7, "abc"), "merging the base in: 2 conflicts")
	for _, c := range *seen {
		assert.NotContains(t, c.Method+" "+c.URI, "POST "+azRepo+"/refs")
	}
}

// The newest pull request from a branch, open or not, is found by its
// ref; none is 0.
func TestAzurePRForBranch(t *testing.T) {
	a, seen := fakeAzure(t, map[string]func(int) (int, string){
		"GET /DefaultCollection/Web Shop/_apis/git/repositories/api/pullrequests": func(n int) (int, string) {
			if n == 0 {
				return 200, `{"value":[{"pullRequestId":26},{"pullRequestId":3}],"count":2}`
			}
			return 200, `{"value":[],"count":0}`
		},
	})
	n, err := a.PRForBranch(t.Context(), "Web Shop/api", "fix-discount-bounds")
	require.NoError(t, err)
	assert.Equal(t, 26, n)
	assert.Contains(t, (*seen)[0].URI, "searchCriteria.sourceRefName=refs%2Fheads%2Ffix-discount-bounds")
	assert.Contains(t, (*seen)[0].URI, "searchCriteria.status=all")

	n, err = a.PRForBranch(t.Context(), "Web Shop/api", "nothing")
	require.NoError(t, err)
	assert.Zero(t, n)
}
