package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var _ Tasks = (*GitHub)(nil)

// perPage is how many items a list asks GitHub for at a time.
var perPage = 100

func (g *GitHub) Issues(ctx context.Context, repo, label string) ([]Issue, error) {
	if _, _, err := splitRepo(repo); err != nil {
		return nil, err
	}
	var issues []Issue
	err := g.pages(ctx, fmt.Sprintf("%s/repos/%s/issues?state=open&labels=%s", g.API, repo, url.QueryEscape(label)), func(raw []byte) (int, error) {
		var page []struct {
			Number  int    `json:"number"`
			HTMLURL string `json:"html_url"`
			Title   string `json:"title"`
			Body    string `json:"body"`
			Labels  []struct {
				Name string `json:"name"`
			} `json:"labels"`
			PullRequest json.RawMessage `json:"pull_request"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return 0, fmt.Errorf("reading GitHub's issues: %w", err)
		}
		for _, p := range page {
			if p.PullRequest != nil {
				continue // GitHub lists pull requests as issues too
			}
			it := Issue{Number: p.Number, URL: p.HTMLURL, Title: p.Title, Body: p.Body}
			for _, l := range p.Labels {
				it.Labels = append(it.Labels, l.Name)
			}
			issues = append(issues, it)
		}
		return len(page), nil
	})
	if err != nil {
		return nil, err
	}
	for i := range issues {
		if issues[i].Comments, err = g.comments(ctx, repo, issues[i].Number); err != nil {
			return nil, fmt.Errorf("%s#%d's comments: %w", repo, issues[i].Number, err)
		}
	}
	return issues, nil
}

func (g *GitHub) comments(ctx context.Context, repo string, n int) ([]Comment, error) {
	var comments []Comment
	err := g.pages(ctx, fmt.Sprintf("%s/repos/%s/issues/%d/comments?", g.API, repo, n), func(raw []byte) (int, error) {
		var page []struct {
			ID   int64  `json:"id"`
			Body string `json:"body"`
			User struct {
				Login string `json:"login"`
			} `json:"user"`
			CreatedAt time.Time `json:"created_at"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return 0, fmt.Errorf("reading GitHub's comments: %w", err)
		}
		for _, c := range page {
			comments = append(comments, Comment{ID: c.ID, Author: c.User.Login, Body: c.Body, Created: c.CreatedAt})
		}
		return len(page), nil
	})
	return comments, err
}

// pages GETs list (a URL with a query, maybe empty, to add to) a page at
// a time, handing each to read, until one comes back short.
func (g *GitHub) pages(ctx context.Context, list string, read func([]byte) (int, error)) error {
	sep := "&"
	if list[len(list)-1] == '?' {
		sep = ""
	}
	for page := 1; ; page++ {
		raw, err := g.do(ctx, http.MethodGet, fmt.Sprintf("%s%sper_page=%d&page=%d", list, sep, perPage, page), nil)
		if err != nil {
			return err
		}
		n, err := read(raw)
		if err != nil {
			return err
		}
		if n < perPage {
			return nil
		}
	}
}

func (g *GitHub) NewIssue(ctx context.Context, repo, title, body string, labels []string) (*Issue, error) {
	if _, _, err := splitRepo(repo); err != nil {
		return nil, err
	}
	if labels == nil {
		labels = []string{}
	}
	req, err := json.Marshal(map[string]any{"title": title, "body": body, "labels": labels})
	if err != nil {
		return nil, err
	}
	raw, err := g.do(ctx, http.MethodPost, fmt.Sprintf("%s/repos/%s/issues", g.API, repo), req)
	if err != nil {
		return nil, err
	}
	var made struct {
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.Unmarshal(raw, &made); err != nil || made.Number == 0 {
		return nil, fmt.Errorf("reading GitHub's new issue: %v", err)
	}
	return &Issue{Number: made.Number, URL: made.HTMLURL, Title: title, Body: body, Labels: labels}, nil
}

// Relabel adds labels (GitHub makes any the repository doesn't have yet)
// and then removes labels; one the issue doesn't have is no error.
func (g *GitHub) Relabel(ctx context.Context, repo string, n int, add, remove []string) error {
	if _, _, err := splitRepo(repo); err != nil {
		return err
	}
	if len(add) > 0 {
		req, _ := json.Marshal(map[string][]string{"labels": add})
		if _, err := g.do(ctx, http.MethodPost, fmt.Sprintf("%s/repos/%s/issues/%d/labels", g.API, repo, n), req); err != nil {
			return err
		}
	}
	for _, l := range remove {
		_, err := g.do(ctx, http.MethodDelete, fmt.Sprintf("%s/repos/%s/issues/%d/labels/%s", g.API, repo, n, url.PathEscape(l)), nil)
		var e *APIError
		if err != nil && !(errors.As(err, &e) && e.Status == http.StatusNotFound) {
			return err
		}
	}
	return nil
}

// commentWaits are the pauses before Comment asks again after a 422:
// GitHub can refuse a comment on an issue opened a moment before, as
// Validation Failed, until the issue has reached every replica -- the
// backlog comments on each issue it opens at once. A variable for tests.
var commentWaits = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

func (g *GitHub) Comment(ctx context.Context, repo string, n int, body string) error {
	if _, _, err := splitRepo(repo); err != nil {
		return err
	}
	req, _ := json.Marshal(map[string]string{"body": body})
	for i := 0; ; i++ {
		_, err := g.do(ctx, http.MethodPost, fmt.Sprintf("%s/repos/%s/issues/%d/comments", g.API, repo, n), req)
		var e *APIError
		if i == len(commentWaits) || !errors.As(err, &e) || e.Status != http.StatusUnprocessableEntity {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(commentWaits[i]):
		}
	}
}

func (g *GitHub) Close(ctx context.Context, repo string, n int) error {
	if _, _, err := splitRepo(repo); err != nil {
		return err
	}
	req, _ := json.Marshal(map[string]string{"state": "closed"})
	_, err := g.do(ctx, http.MethodPatch, fmt.Sprintf("%s/repos/%s/issues/%d", g.API, repo, n), req)
	return err
}

func (g *GitHub) Me(ctx context.Context) (string, error) {
	raw, err := g.do(ctx, http.MethodGet, g.API+"/user", nil)
	if err != nil {
		return "", err
	}
	var u struct {
		Login string `json:"login"`
	}
	if err := json.Unmarshal(raw, &u); err != nil || u.Login == "" {
		return "", fmt.Errorf("reading who GitHub says you are: %v", err)
	}
	return u.Login, nil
}

// IssueState is issue n of repo's state (open or closed) and labels, for
// an issue Issues no longer lists: an error wrapping fs.ErrNotExist when
// there's no such issue, or n is a pull request's.
func (g *GitHub) IssueState(ctx context.Context, repo string, n int) (state string, labels []string, err error) {
	owner, name, err := splitRepo(repo)
	if err != nil {
		return "", nil, err
	}
	out, err := g.do(ctx, http.MethodGet, fmt.Sprintf("%s/repos/%s/%s/issues/%d", g.API, owner, name, n), nil)
	var apiErr *APIError
	if errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusGone) {
		return "", nil, fmt.Errorf("%s#%d: %w", repo, n, fs.ErrNotExist)
	}
	if err != nil {
		return "", nil, err
	}
	var is struct {
		State  string `json:"state"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
		PullRequest json.RawMessage `json:"pull_request"`
	}
	if err := json.Unmarshal(out, &is); err != nil {
		return "", nil, fmt.Errorf("%s#%d: %w", repo, n, err)
	}
	if is.PullRequest != nil {
		return "", nil, fmt.Errorf("%s#%d is a pull request: %w", repo, n, fs.ErrNotExist)
	}
	for _, l := range is.Labels {
		labels = append(labels, l.Name)
	}
	return is.State, labels, nil
}

// RenameRepo renames repo to name, under the same owner. GitHub redirects
// the old name to the new one, for clones and the API alike.
func (g *GitHub) RenameRepo(ctx context.Context, repo, name string) error {
	owner, _, err := splitRepo(repo)
	if err != nil {
		return err
	}
	if _, _, err := splitRepo(owner + "/" + name); err != nil {
		return err
	}
	req, _ := json.Marshal(map[string]string{"name": name})
	_, err = g.do(ctx, http.MethodPatch, fmt.Sprintf("%s/repos/%s", g.API, repo), req)
	return err
}

// CreateRepo creates owner/name, private, with a first commit (a README),
// under the user when owner is them (Me), else under the organization
// owner.
func (g *GitHub) CreateRepo(ctx context.Context, owner, name, description string) error {
	if _, _, err := splitRepo(owner + "/" + name); err != nil {
		return err
	}
	me, err := g.Me(ctx)
	if err != nil {
		return err
	}
	where := fmt.Sprintf("%s/orgs/%s/repos", g.API, url.PathEscape(owner))
	if strings.EqualFold(owner, me) {
		where = g.API + "/user/repos"
	}
	req, _ := json.Marshal(map[string]any{"name": name, "description": description, "private": true, "auto_init": true})
	_, err = g.do(ctx, http.MethodPost, where, req)
	return err
}
