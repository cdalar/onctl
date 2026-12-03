package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// GitHub is Code on GitHub or GitHub Enterprise Server, over its REST and
// GraphQL APIs.
type GitHub struct {
	// API is the REST API's base URL; GraphQL is its GraphQL endpoint.
	API, GraphQL string
	Token        string
	HTTP         *http.Client
}

var _ Code = (*GitHub)(nil)

// NewGitHub is GitHub on host: github.com, or a GitHub Enterprise Server's
// hostname.
func NewGitHub(host, token string) *GitHub {
	g := &GitHub{API: "https://api.github.com", GraphQL: "https://api.github.com/graphql", Token: token, HTTP: &http.Client{Timeout: time.Minute}}
	if host != "" && host != "github.com" {
		g.API, g.GraphQL = "https://"+host+"/api/v3", "https://"+host+"/api/graphql"
	}
	return g
}

// GitHubToken is a token for host: GH_TOKEN or GITHUB_TOKEN (on a GitHub
// Enterprise Server, GH_ENTERPRISE_TOKEN or GITHUB_ENTERPRISE_TOKEN), as
// gh reads them, and otherwise the one gh is logged in with. A variable
// so tests can stand in for it.
var GitHubToken = func(ctx context.Context, host string) (string, error) {
	vars := []string{"GH_TOKEN", "GITHUB_TOKEN"}
	if host != "" && host != "github.com" {
		vars = []string{"GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"}
	}
	for _, v := range vars {
		if t := strings.TrimSpace(os.Getenv(v)); t != "" {
			return t, nil
		}
	}
	if host == "" {
		host = "github.com"
	}
	out, err := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", host).Output()
	if t := strings.TrimSpace(string(out)); err == nil && t != "" {
		return t, nil
	}
	return "", fmt.Errorf("no GitHub token for %s: set %s, or gh auth login --hostname %s", host, vars[0], host)
}

const prQuery = `query($owner:String!,$name:String!,$n:Int!,$head:String!){repository(owner:$owner,name:$name){pullRequest(number:$n){
state mergeable headRefOid baseRefName
baseRef{compare(headRef:$head){behindBy}}
commits(last:1){nodes{commit{statusCheckRollup{state contexts(first:100){nodes{
... on CheckRun{name conclusion checkSuite{workflowRun{databaseId}}}
... on StatusContext{context state}
}}}}}}}}}`

func (g *GitHub) PR(ctx context.Context, repo string, n int, head string) (*PR, error) {
	owner, name, err := splitRepo(repo)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]any{"query": prQuery, "variables": map[string]any{"owner": owner, "name": name, "n": n, "head": head}})
	if err != nil {
		return nil, err
	}
	out, err := g.do(ctx, http.MethodPost, g.GraphQL, body)
	if err != nil {
		return nil, err
	}
	return parsePR(out)
}

// parsePR reads prQuery's answer.
func parsePR(out []byte) (*PR, error) {
	var resp struct {
		Data struct {
			Repository *struct {
				PullRequest *struct {
					State       string `json:"state"`
					Mergeable   string `json:"mergeable"`
					HeadRefOid  string `json:"headRefOid"`
					BaseRefName string `json:"baseRefName"`
					BaseRef     *struct {
						Compare *struct {
							BehindBy int `json:"behindBy"`
						} `json:"compare"`
					} `json:"baseRef"`
					Commits struct {
						Nodes []struct {
							Commit struct {
								StatusCheckRollup *struct {
									State    string `json:"state"`
									Contexts struct {
										Nodes []struct {
											Name       string `json:"name"`
											Conclusion string `json:"conclusion"`
											CheckSuite *struct {
												WorkflowRun *struct {
													DatabaseID int64 `json:"databaseId"`
												} `json:"workflowRun"`
											} `json:"checkSuite"`
											Context string `json:"context"`
											State   string `json:"state"`
										} `json:"nodes"`
									} `json:"contexts"`
								} `json:"statusCheckRollup"`
							} `json:"commit"`
						} `json:"nodes"`
					} `json:"commits"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("reading GitHub's answer: %w", err)
	}
	if resp.Data.Repository == nil || resp.Data.Repository.PullRequest == nil {
		if len(resp.Errors) > 0 {
			return nil, errors.New(resp.Errors[0].Message)
		}
		return nil, errors.New("no such pull request")
	}
	p := resp.Data.Repository.PullRequest
	pr := &PR{State: p.State, Mergeable: p.Mergeable, Head: p.HeadRefOid, Base: p.BaseRefName, Checks: "none"}
	if p.BaseRef != nil && p.BaseRef.Compare != nil {
		pr.BehindBy = p.BaseRef.Compare.BehindBy
	}
	if len(p.Commits.Nodes) == 0 || p.Commits.Nodes[0].Commit.StatusCheckRollup == nil {
		return pr, nil
	}
	roll := p.Commits.Nodes[0].Commit.StatusCheckRollup
	switch roll.State {
	case "SUCCESS":
		pr.Checks = "success"
	case "FAILURE", "ERROR":
		pr.Checks = "failure"
	default: // PENDING, EXPECTED
		pr.Checks = "pending"
	}
	for _, c := range roll.Contexts.Nodes {
		switch {
		case c.Name != "" && slices.Contains([]string{"FAILURE", "TIMED_OUT", "CANCELLED", "STARTUP_FAILURE", "ACTION_REQUIRED"}, c.Conclusion):
			pr.Failed = append(pr.Failed, c.Name)
			if c.CheckSuite != nil && c.CheckSuite.WorkflowRun != nil {
				if id := c.CheckSuite.WorkflowRun.DatabaseID; !slices.Contains(pr.FailedRunIDs, id) {
					pr.FailedRunIDs = append(pr.FailedRunIDs, id)
				}
			}
		case c.Context != "" && (c.State == "FAILURE" || c.State == "ERROR"):
			pr.Failed = append(pr.Failed, c.Context)
		}
	}
	return pr, nil
}

func (g *GitHub) RerunFailed(ctx context.Context, repo string, runID int64) error {
	if _, _, err := splitRepo(repo); err != nil {
		return err
	}
	_, err := g.do(ctx, http.MethodPost, fmt.Sprintf("%s/repos/%s/actions/runs/%d/rerun-failed-jobs", g.API, repo, runID), nil)
	return err
}

func (g *GitHub) UpdateBranch(ctx context.Context, repo string, n int, head string) error {
	if _, _, err := splitRepo(repo); err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"expected_head_sha": head})
	_, err := g.do(ctx, http.MethodPut, fmt.Sprintf("%s/repos/%s/pulls/%d/update-branch", g.API, repo, n), body)
	return err
}

func (g *GitHub) Merge(ctx context.Context, repo string, n int, method, head string) error {
	if _, _, err := splitRepo(repo); err != nil {
		return err
	}
	if !slices.Contains([]string{"merge", "squash", "rebase"}, method) {
		return fmt.Errorf("merging by %q: merge, squash or rebase", method)
	}
	if head == "" {
		return errors.New("merging needs the head CI passed on")
	}
	body, _ := json.Marshal(map[string]string{"merge_method": method, "sha": head})
	_, err := g.do(ctx, http.MethodPut, fmt.Sprintf("%s/repos/%s/pulls/%d/merge", g.API, repo, n), body)
	return err
}

// do sends one request, returning the answer; an error status's error is
// GitHub's own message.
func (g *GitHub) do(ctx context.Context, method, url string, body []byte) ([]byte, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if g.Token != "" {
		req.Header.Set("Authorization", "Bearer "+g.Token)
	}
	client := g.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		e := &APIError{Status: resp.StatusCode}
		var m struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(out, &m) == nil {
			e.Message = m.Message
		}
		return out, e
	}
	return out, nil
}

// APIError is an answer with an error status, in the forge's words.
type APIError struct {
	Forge   string // the forge that answered; empty is GitHub
	Status  int
	Message string
}

func (e *APIError) Error() string {
	forge := e.Forge
	if forge == "" {
		forge = "GitHub"
	}
	if e.Message == "" {
		return fmt.Sprintf("%s: %d %s", forge, e.Status, http.StatusText(e.Status))
	}
	return fmt.Sprintf("%s: %s (%d)", forge, e.Message, e.Status)
}

// splitRepo is repo's owner and name, refusing anything that would put
// more than a repository in a URL's path.
func splitRepo(repo string) (owner, name string, err error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || strings.ContainsAny(name, "/?#%") || strings.ContainsAny(owner, "?#%") || owner == ".." || name == ".." {
		return "", "", fmt.Errorf("%q isn't a repository (owner/name)", repo)
	}
	return owner, name, nil
}
