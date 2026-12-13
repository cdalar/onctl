package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/forge"
	boxrun "github.com/cdalar/onctl/pkg/run"
)

// onctl claude --repo owner/name --pr N [--task "..."]: a run on the
// branch of an open pull request instead of a new one -- a follow-up:
// fix its CI, resolve a conflict with the default branch, address a
// review. The box clones that branch (and fetches the others, so
// origin/<default> is there to merge), Claude pushes to it, and no new
// pull request is opened: the runner's `gh pr list --head <branch>`
// finds the one that's there, so a task that pushed ends "done" with its URL.
//
// Only a pull request whose branch is in the repository itself: a fork's
// branch can't be pushed with the token the box has.

// claudePR is --pr.
var claudePR int

// pullRequest is what --pr needs of one, from GitHub.
type pullRequest struct {
	Number int    `json:"number"`
	State  string `json:"state"`
	Head   struct {
		Ref  string `json:"ref"`
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
}

// lookupPR asks GitHub for pull request n of repo, with token. A
// variable so tests stand in for GitHub.
var lookupPR = func(ctx context.Context, repo string, n int, token string) (*pullRequest, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, githubAPI+"/repos/"+repo+"/pulls/"+strconv.Itoa(n), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("asking GitHub for %s#%d: %w", repo, n, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("%s has no pull request #%d (or the token can't see it)", repo, n)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("asking GitHub for %s#%d: %s", repo, n, resp.Status)
	}
	var pr pullRequest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&pr); err != nil {
		return nil, fmt.Errorf("reading GitHub's answer for %s#%d: %w", repo, n, err)
	}
	return &pr, nil
}

// azurePRBranch is prBranch for an Azure DevOps repository. It is asked
// from this host, not through sandbox-proxy, so the host itself has to
// trust the server's certificate.
func azurePRBranch(ctx context.Context, repo string, n int, pat string) (string, error) {
	u, err := url.Parse(repo)
	if err != nil {
		return "", err
	}
	base, name, _ := strings.Cut(u.Path, "/_git/")
	collection := url.URL{Scheme: u.Scheme, Host: u.Host, Path: path.Dir(base)}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	branch, status, fork, err := forge.NewAzureDevOps(collection.String(), pat).PRBranch(ctx, path.Base(base)+"/"+name, n)
	switch {
	case err != nil:
		return "", fmt.Errorf("asking Azure DevOps for pull request #%d of %s: %w", n, repo, err)
	case status != "active":
		return "", fmt.Errorf("pull request #%d of %s is %s: --pr works on an open pull request", n, repo, status)
	case fork || branch == "":
		return "", fmt.Errorf("the branch of pull request #%d is in a fork: --pr can only push to a branch of %s itself", n, repo)
	}
	return branch, nil
}

// prBranch is the branch a --pr run works on: pull request n's, checked
// to be open and in repo itself.
func prBranch(ctx context.Context, repo string, n int, token string) (string, error) {
	if boxrun.IsAzureDevOps(repo) {
		return azurePRBranch(ctx, repo, n, token)
	}
	pr, err := lookupPR(ctx, repo, n, token)
	if err != nil {
		return "", err
	}
	if pr.State != "open" {
		return "", fmt.Errorf("%s#%d is %s: --pr works on an open pull request", repo, n, pr.State)
	}
	if pr.Head.Repo == nil || !strings.EqualFold(pr.Head.Repo.FullName, repo) || pr.Head.Ref == "" {
		return "", fmt.Errorf("%s#%d's branch is in a fork: --pr can only push to a branch of %s itself", repo, n, repo)
	}
	return pr.Head.Ref, nil
}

// checkPRFlags is what --pr can't go with.
func checkPRFlags(pr int, repos []string, issue int) error {
	switch {
	case pr == 0:
		return nil
	case pr < 0:
		return fmt.Errorf("--pr %d: use a pull request number", pr)
	case issue != 0:
		return errors.New("--pr and --issue can't be combined: --pr works on a pull request that's there, --issue opens one")
	case len(repos) != 1:
		return errors.New("--pr is a pull request of one repository: pass a single --repo")
	}
	return nil
}

func init() {
	claudeCmd.Flags().IntVar(&claudePR, "pr", 0, "work on this open pull request's branch instead of a new one (one repository): push to it, open no new pull request -- with --task, an unattended follow-up such as a CI fix")
}
