package forge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// AzureDevOps is Code on Azure DevOps Server or Azure DevOps Services
// (dev.azure.com), over its REST API. A repo is "project/repository".
type AzureDevOps struct {
	// Collection is the collection's URL: https://dev.azure.com/{org} or
	// https://{server}/{collection}.
	Collection string
	Token      string // a personal access token
	HTTP       *http.Client
}

var _ Code = (*AzureDevOps)(nil)

// azureAPI is the REST API version asked for: the newest Azure DevOps
// Server 2022 speaks, so both supported Server releases and Services
// answer it. The merges API is only a preview there.
const (
	azureAPI      = "7.0"
	azureMergeAPI = "7.0-preview.1"
)

// buildPolicy is the type of a build validation policy: Azure Pipelines
// runs on a pull request.
const buildPolicy = "0609b952-1397-4640-95ec-e00a01b2c241"

// NewAzureDevOps is AzureDevOps on the collection at collection.
func NewAzureDevOps(collection, token string) *AzureDevOps {
	return &AzureDevOps{Collection: strings.TrimRight(collection, "/"), Token: token, HTTP: &http.Client{Timeout: time.Minute}}
}

// AzureDevOpsToken is AZURE_DEVOPS_EXT_PAT, the personal access token the
// az devops CLI reads. A variable so tests can stand in for it.
var AzureDevOpsToken = func() (string, error) {
	if t := strings.TrimSpace(os.Getenv("AZURE_DEVOPS_EXT_PAT")); t != "" {
		return t, nil
	}
	return "", errors.New("no Azure DevOps token: set AZURE_DEVOPS_EXT_PAT to a personal access token")
}

// azurePR is the part of a pull request Code reads.
type azurePR struct {
	Status                string `json:"status"`      // active, completed, abandoned
	MergeStatus           string `json:"mergeStatus"` // succeeded, conflicts, queued, ...
	SourceRefName         string `json:"sourceRefName"`
	TargetRefName         string `json:"targetRefName"`
	LastMergeSourceCommit struct {
		CommitID string `json:"commitId"`
	} `json:"lastMergeSourceCommit"`
	ForkSource *struct{} `json:"forkSource"` // set when the branch is in a fork
	Repository struct {
		Project struct {
			ID string `json:"id"`
		} `json:"project"`
	} `json:"repository"`
}

func (a *AzureDevOps) PR(ctx context.Context, repo string, n int, head string) (*PR, error) {
	p, err := a.pr(ctx, repo, n)
	if err != nil {
		return nil, err
	}
	pr := &PR{Head: p.LastMergeSourceCommit.CommitID, Base: strings.TrimPrefix(p.TargetRefName, "refs/heads/"), Checks: "none"}
	switch p.Status {
	case "active":
		pr.State = "OPEN"
	case "completed":
		pr.State = "MERGED"
	default: // abandoned
		pr.State = "CLOSED"
	}
	switch p.MergeStatus {
	case "succeeded":
		pr.Mergeable = "MERGEABLE"
	case "conflicts":
		pr.Mergeable = "CONFLICTING"
	default: // queued, notSet, rejectedByPolicy, failure
		pr.Mergeable = "UNKNOWN"
	}
	if err := a.checks(ctx, repo, p.Repository.Project.ID, n, pr); err != nil {
		return nil, err
	}
	if pr.State == "OPEN" {
		if pr.BehindBy, err = a.behindBy(ctx, repo, pr.Base, head); err != nil {
			return nil, err
		}
	}
	return pr, nil
}

// PRForBranch is the number of repo's newest pull request from branch,
// open or not; 0 for none.
func (a *AzureDevOps) PRForBranch(ctx context.Context, repo, branch string) (int, error) {
	base, err := a.repoURL(repo)
	if err != nil {
		return 0, err
	}
	raw, err := a.do(ctx, http.MethodGet, fmt.Sprintf("%s/pullrequests?searchCriteria.sourceRefName=%s&searchCriteria.status=all&$top=1&api-version=%s",
		base, url.QueryEscape("refs/heads/"+branch), azureAPI), nil)
	if err != nil {
		return 0, err
	}
	var l struct {
		Value []struct {
			ID int `json:"pullRequestId"`
		} `json:"value"`
	}
	if err := json.Unmarshal(raw, &l); err != nil {
		return 0, fmt.Errorf("reading Azure DevOps' pull requests: %w", err)
	}
	if len(l.Value) == 0 {
		return 0, nil
	}
	return l.Value[0].ID, nil
}

// PRBranch is pull request n's branch, its status (active, completed or
// abandoned), and whether the branch is in a fork of repo.
func (a *AzureDevOps) PRBranch(ctx context.Context, repo string, n int) (branch, status string, fork bool, err error) {
	p, err := a.pr(ctx, repo, n)
	if err != nil {
		return "", "", false, err
	}
	return strings.TrimPrefix(p.SourceRefName, "refs/heads/"), p.Status, p.ForkSource != nil, nil
}

func (a *AzureDevOps) pr(ctx context.Context, repo string, n int) (*azurePR, error) {
	base, err := a.repoURL(repo)
	if err != nil {
		return nil, err
	}
	raw, err := a.do(ctx, http.MethodGet, fmt.Sprintf("%s/pullrequests/%d?api-version=%s", base, n, azureAPI), nil)
	if err != nil {
		return nil, err
	}
	var p azurePR
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("reading Azure DevOps' pull request: %w", err)
	}
	return &p, nil
}

// checks reads the pull request's build validation policies: its Azure
// Pipelines runs, each a check, its build what RerunFailed re-runs.
func (a *AzureDevOps) checks(ctx context.Context, repo, projectID string, n int, pr *PR) error {
	project, _, _ := splitRepo(repo)
	artifact := fmt.Sprintf("vstfs:///CodeReview/CodeReviewId/%s/%d", projectID, n)
	raw, err := a.do(ctx, http.MethodGet, fmt.Sprintf("%s/%s/_apis/policy/evaluations?artifactId=%s&api-version=%s-preview.1",
		a.Collection, url.PathEscape(project), url.QueryEscape(artifact), azureAPI), nil)
	if err != nil {
		return err
	}
	var resp struct {
		Value []struct {
			Status        string `json:"status"` // queued, running, approved, rejected, notApplicable, broken
			Configuration struct {
				Type struct {
					ID string `json:"id"`
				} `json:"type"`
				Settings struct {
					DisplayName string `json:"displayName"`
				} `json:"settings"`
			} `json:"configuration"`
			Context struct {
				BuildID             int64  `json:"buildId"`
				BuildDefinitionName string `json:"buildDefinitionName"`
			} `json:"context"`
		} `json:"value"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return fmt.Errorf("reading Azure DevOps' policy evaluations: %w", err)
	}
	pending := false
	seen := false
	for _, e := range resp.Value {
		if e.Configuration.Type.ID != buildPolicy {
			continue // reviewers, linked work items: not checks
		}
		seen = true
		switch e.Status {
		case "rejected", "broken":
			name := e.Configuration.Settings.DisplayName
			if name == "" {
				name = e.Context.BuildDefinitionName
			}
			if name == "" {
				name = "build"
			}
			pr.Failed = append(pr.Failed, name)
			if id := e.Context.BuildID; id != 0 && !slices.Contains(pr.FailedRunIDs, id) {
				pr.FailedRunIDs = append(pr.FailedRunIDs, id)
			}
		case "queued", "running":
			pending = true
		}
	}
	switch {
	case len(pr.Failed) > 0:
		pr.Checks = "failure"
	case pending:
		pr.Checks = "pending"
	case seen:
		pr.Checks = "success"
	}
	return nil
}

// behindBy is how many commits base has that head (a branch) doesn't.
func (a *AzureDevOps) behindBy(ctx context.Context, repo, base, head string) (int, error) {
	r, err := a.repoURL(repo)
	if err != nil {
		return 0, err
	}
	raw, err := a.do(ctx, http.MethodGet, fmt.Sprintf("%s/diffs/commits?baseVersion=%s&baseVersionType=branch&targetVersion=%s&targetVersionType=branch&$top=1&api-version=%s",
		r, url.QueryEscape(base), url.QueryEscape(head), azureAPI), nil)
	if err != nil {
		return 0, err
	}
	var d struct {
		BehindCount int `json:"behindCount"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return 0, fmt.Errorf("reading Azure DevOps' diff: %w", err)
	}
	return d.BehindCount, nil
}

// RerunFailed retries build runID: Azure Pipelines re-runs its failed
// jobs, and the pull request's policy takes the new result.
func (a *AzureDevOps) RerunFailed(ctx context.Context, repo string, runID int64) error {
	project, _, err := splitRepo(repo)
	if err != nil {
		return err
	}
	_, err = a.do(ctx, http.MethodPatch, fmt.Sprintf("%s/%s/_apis/build/builds/%d?retry=true&api-version=%s",
		a.Collection, url.PathEscape(project), runID, azureAPI), []byte("{}"))
	return err
}

// mergePoll is how long UpdateBranch waits between looks at a merge
// Azure DevOps is making; mergeTries is how many looks before giving up.
var (
	mergePoll  = time.Second
	mergeTries = 60
)

// UpdateBranch merges the base into pull request n's branch: Azure DevOps
// has no update-branch call, so it makes the merge commit and then moves
// the branch to it, only from head.
func (a *AzureDevOps) UpdateBranch(ctx context.Context, repo string, n int, head string) error {
	if head == "" {
		return errors.New("updating a branch needs the head it's expected at")
	}
	p, err := a.pr(ctx, repo, n)
	if err != nil {
		return err
	}
	r, _ := a.repoURL(repo)
	baseSHA, err := a.refSHA(ctx, r, p.TargetRefName)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{
		"parents": []string{head, baseSHA},
		"comment": fmt.Sprintf("Merge %s into %s", strings.TrimPrefix(p.TargetRefName, "refs/heads/"), strings.TrimPrefix(p.SourceRefName, "refs/heads/")),
	})
	raw, err := a.do(ctx, http.MethodPost, fmt.Sprintf("%s/merges?api-version=%s", r, azureMergeAPI), body)
	if err != nil {
		return err
	}
	merge, err := a.awaitMerge(ctx, r, raw)
	if err != nil {
		return err
	}
	body, _ = json.Marshal([]map[string]string{{"name": p.SourceRefName, "oldObjectId": head, "newObjectId": merge}})
	raw, err = a.do(ctx, http.MethodPost, fmt.Sprintf("%s/refs?api-version=%s", r, azureAPI), body)
	if err != nil {
		return err
	}
	// A refused ref update is still a 200, with the refusal per ref.
	var upd struct {
		Value []struct {
			Success      bool   `json:"success"`
			UpdateStatus string `json:"updateStatus"`
		} `json:"value"`
	}
	if err := json.Unmarshal(raw, &upd); err != nil {
		return fmt.Errorf("reading Azure DevOps' ref update: %w", err)
	}
	if len(upd.Value) != 1 || !upd.Value[0].Success {
		status := "no answer"
		if len(upd.Value) == 1 {
			status = upd.Value[0].UpdateStatus
		}
		return fmt.Errorf("moving %s to the merge: %s", p.SourceRefName, status)
	}
	return nil
}

// refSHA is the commit ref (refs/heads/...) is at.
func (a *AzureDevOps) refSHA(ctx context.Context, repoURL, ref string) (string, error) {
	raw, err := a.do(ctx, http.MethodGet, fmt.Sprintf("%s/refs?filter=%s&api-version=%s", repoURL, url.QueryEscape(strings.TrimPrefix(ref, "refs/")), azureAPI), nil)
	if err != nil {
		return "", err
	}
	var refs struct {
		Value []struct {
			Name     string `json:"name"`
			ObjectID string `json:"objectId"`
		} `json:"value"`
	}
	if err := json.Unmarshal(raw, &refs); err != nil {
		return "", fmt.Errorf("reading Azure DevOps' refs: %w", err)
	}
	for _, r := range refs.Value { // filter is a prefix: refs/heads/main also finds main-old
		if r.Name == ref {
			return r.ObjectID, nil
		}
	}
	return "", fmt.Errorf("no %s", ref)
}

// awaitMerge follows the merge operation raw describes until Azure DevOps
// has made its commit.
func (a *AzureDevOps) awaitMerge(ctx context.Context, repoURL string, raw []byte) (string, error) {
	for try := 0; ; try++ {
		var m struct {
			MergeOperationID int    `json:"mergeOperationId"`
			Status           string `json:"status"` // queued, inProgress, completed, failed, abandoned
			DetailedStatus   *struct {
				MergeCommitID  string `json:"mergeCommitId"`
				Conflicts      []any  `json:"conflicts"`
				FailureMessage string `json:"failureMessage"`
			} `json:"detailedStatus"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			return "", fmt.Errorf("reading Azure DevOps' merge: %w", err)
		}
		switch m.Status {
		case "completed":
			if m.DetailedStatus == nil || m.DetailedStatus.MergeCommitID == "" {
				return "", errors.New("the merge finished without a commit")
			}
			return m.DetailedStatus.MergeCommitID, nil
		case "failed", "abandoned":
			why := m.Status
			if d := m.DetailedStatus; d != nil && d.FailureMessage != "" {
				why = d.FailureMessage
			} else if d != nil && len(d.Conflicts) > 0 {
				why = fmt.Sprintf("%d conflicts", len(d.Conflicts))
			}
			return "", fmt.Errorf("merging the base in: %s", why)
		}
		if try >= mergeTries {
			return "", fmt.Errorf("merging the base in: still %s", m.Status)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(mergePoll):
		}
		var err error
		if raw, err = a.do(ctx, http.MethodGet, fmt.Sprintf("%s/merges/%d?api-version=%s", repoURL, m.MergeOperationID, azureMergeAPI), nil); err != nil {
			return "", err
		}
	}
}

// Merge completes pull request n by method, only if its source is still
// at head: Azure DevOps refuses to complete one whose
// lastMergeSourceCommit isn't its newest.
func (a *AzureDevOps) Merge(ctx context.Context, repo string, n int, method, head string) error {
	strategy, ok := map[string]string{"merge": "noFastForward", "squash": "squash", "rebase": "rebase"}[method]
	if !ok {
		return fmt.Errorf("merging by %q: merge, squash or rebase", method)
	}
	if head == "" {
		return errors.New("merging needs the head CI passed on")
	}
	r, err := a.repoURL(repo)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{
		"status":                "completed",
		"lastMergeSourceCommit": map[string]string{"commitId": head},
		"completionOptions":     map[string]any{"mergeStrategy": strategy},
	})
	_, err = a.do(ctx, http.MethodPatch, fmt.Sprintf("%s/pullrequests/%d?api-version=%s", r, n, azureAPI), body)
	return err
}

// repoURL is repo's Git API URL, refusing anything but project/repository.
func (a *AzureDevOps) repoURL(repo string) (string, error) {
	project, name, err := splitRepo(repo)
	if err != nil {
		return "", fmt.Errorf("%q isn't a repository (project/repository)", repo)
	}
	return fmt.Sprintf("%s/%s/_apis/git/repositories/%s", a.Collection, url.PathEscape(project), url.PathEscape(name)), nil
}

// do sends one request, returning the answer; an error status's error is
// Azure DevOps' own message.
func (a *AzureDevOps) do(ctx context.Context, method, url string, body []byte) ([]byte, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if a.Token != "" {
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(":"+a.Token)))
	}
	client := a.HTTP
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
	// A token it doesn't take gets a 203 and the sign-in page, not a 401.
	if resp.StatusCode == http.StatusNonAuthoritativeInfo {
		return out, &APIError{Forge: "Azure DevOps", Status: http.StatusUnauthorized, Message: "the token was refused"}
	}
	if resp.StatusCode >= 300 {
		e := &APIError{Forge: "Azure DevOps", Status: resp.StatusCode}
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
