package forge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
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

var _ BranchPRs = (*GitHub)(nil)

func (g *GitHub) PRForBranch(ctx context.Context, repo, branch string) (int, error) {
	owner, _, err := splitRepo(repo)
	if err != nil {
		return 0, err
	}
	out, err := g.do(ctx, http.MethodGet, fmt.Sprintf("%s/repos/%s/pulls?state=all&per_page=1&head=%s", g.API, repo, url.QueryEscape(owner+":"+branch)), nil)
	if err != nil {
		return 0, err
	}
	var prs []struct {
		Number int `json:"number"`
	}
	if err := json.Unmarshal(out, &prs); err != nil {
		return 0, fmt.Errorf("reading GitHub's pull requests: %w", err)
	}
	if len(prs) == 0 {
		return 0, nil
	}
	return prs[0].Number, nil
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
	key := g.Token + " " + url
	var cached etagged
	if method == http.MethodGet {
		if cached = etags.get(key); cached.etag != "" {
			req.Header.Set("If-None-Match", cached.etag)
		}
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
	if method == http.MethodGet {
		switch {
		case resp.StatusCode == http.StatusNotModified && cached.etag != "":
			return cached.body, nil
		case resp.StatusCode == http.StatusOK && resp.Header.Get("ETag") != "":
			etags.put(key, etagged{etag: resp.Header.Get("ETag"), body: out})
		}
	}
	if resp.StatusCode >= 300 {
		e := &APIError{Status: resp.StatusCode}
		var m struct {
			Message string `json:"message"`
			// Errors says what a 422's Validation Failed was about.
			Errors []struct {
				Resource string `json:"resource"`
				Field    string `json:"field"`
				Code     string `json:"code"`
				Message  string `json:"message"`
			} `json:"errors"`
		}
		if json.Unmarshal(out, &m) == nil {
			e.Message = m.Message
			var why []string
			for _, x := range m.Errors {
				if x.Message != "" {
					why = append(why, x.Message)
				} else if x.Code != "" {
					why = append(why, strings.TrimSpace(x.Resource+" "+x.Field+" "+x.Code))
				}
			}
			if len(why) > 0 {
				e.Message += ": " + strings.Join(why, "; ")
			}
		}
		return out, e
	}
	return out, nil
}

// etags are the GET answers GitHub gave this process, by token and URL,
// with their ETags: asked again with If-None-Match, an unchanged one is a
// 304, which GitHub doesn't count against the rate limit. The Board lists
// the tasks' issues and their comments on every tick; most of them are
// unchanged.
var etags = &etagCache{m: map[string]etagged{}}

type etagged struct {
	etag string
	body []byte
}

type etagCache struct {
	mu sync.Mutex
	m  map[string]etagged
}

func (c *etagCache) get(key string) etagged {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.m[key]
}

func (c *etagCache) put(key string, e etagged) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[key] = e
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

// File is path's content in repo on its default branch: an error
// wrapping fs.ErrNotExist when there is no such file.
func (g *GitHub) File(ctx context.Context, repo, path string) ([]byte, error) {
	owner, name, err := splitRepo(repo)
	if err != nil {
		return nil, err
	}
	var segs []string
	for _, s := range strings.Split(path, "/") {
		segs = append(segs, url.PathEscape(s))
	}
	out, err := g.do(ctx, http.MethodGet, fmt.Sprintf("%s/repos/%s/%s/contents/%s", g.API, owner, name, strings.Join(segs, "/")), nil)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return nil, fmt.Errorf("%s in %s: %w", path, repo, fs.ErrNotExist)
	}
	if err != nil {
		return nil, err
	}
	var f struct {
		Type, Encoding, Content string
	}
	if err := json.Unmarshal(out, &f); err != nil {
		return nil, fmt.Errorf("%s in %s: %w", path, repo, err)
	}
	if f.Type != "file" || f.Encoding != "base64" {
		return nil, fmt.Errorf("%s in %s isn't a file GitHub returns the content of (type %q, encoding %q)", path, repo, f.Type, f.Encoding)
	}
	return base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
}

// Head is repo's default branch and the commit at its tip.
func (g *GitHub) Head(ctx context.Context, repo string) (branch, sha string, err error) {
	owner, name, err := splitRepo(repo)
	if err != nil {
		return "", "", err
	}
	out, err := g.do(ctx, http.MethodGet, fmt.Sprintf("%s/repos/%s/%s", g.API, owner, name), nil)
	if err != nil {
		return "", "", err
	}
	var r struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.Unmarshal(out, &r); err != nil || r.DefaultBranch == "" {
		return "", "", fmt.Errorf("%s: no default branch in GitHub's answer", repo)
	}
	out, err = g.do(ctx, http.MethodGet, fmt.Sprintf("%s/repos/%s/%s/commits/%s", g.API, owner, name, url.PathEscape(r.DefaultBranch)), nil)
	if err != nil {
		return "", "", err
	}
	var c struct {
		SHA string `json:"sha"`
	}
	if err := json.Unmarshal(out, &c); err != nil || c.SHA == "" {
		return "", "", fmt.Errorf("%s: no commit for %s in GitHub's answer", repo, r.DefaultBranch)
	}
	return r.DefaultBranch, c.SHA, nil
}

// compareFileLimit is the most files GitHub's compare lists; at that many
// the list may be cut short.
const compareFileLimit = 300

// Changed is the files changed in repo between the commits base and
// head. A list GitHub may have cut short is an error, not a short list.
func (g *GitHub) Changed(ctx context.Context, repo, base, head string) ([]string, error) {
	owner, name, err := splitRepo(repo)
	if err != nil {
		return nil, err
	}
	out, err := g.do(ctx, http.MethodGet, fmt.Sprintf("%s/repos/%s/%s/compare/%s...%s", g.API, owner, name, url.PathEscape(base), url.PathEscape(head)), nil)
	if err != nil {
		return nil, err
	}
	var c struct {
		Files []struct {
			Filename         string `json:"filename"`
			PreviousFilename string `json:"previous_filename"`
		} `json:"files"`
	}
	if err := json.Unmarshal(out, &c); err != nil {
		return nil, fmt.Errorf("comparing %s...%s in %s: %w", base, head, repo, err)
	}
	if len(c.Files) >= compareFileLimit {
		return nil, fmt.Errorf("comparing %s...%s in %s: %d or more files changed, more than GitHub lists", base, head, repo, compareFileLimit)
	}
	var files []string
	for _, f := range c.Files {
		files = append(files, f.Filename)
		// A file renamed out of a module changes the module too.
		if f.PreviousFilename != "" {
			files = append(files, f.PreviousFilename)
		}
	}
	return files, nil
}
