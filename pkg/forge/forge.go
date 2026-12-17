// Package forge is what onctl asks of the forge a run's repository is on:
// its pull requests (Code) and, later, its issues (Tasks). See
// docs/plans/agent-layer.md.
package forge

import (
	"context"
	"time"
)

// Code is a forge's pull requests: what the backlog needs to watch one
// through CI until it's merged. A repo is "owner/name".
type Code interface {
	// PR is how pull request n of repo is. head is its branch: how far
	// behind its base that is comes with it.
	PR(ctx context.Context, repo string, n int, head string) (*PR, error)
	// RerunFailed re-runs the failed jobs of one of a PR's CI runs
	// (PR.FailedRunIDs).
	RerunFailed(ctx context.Context, repo string, runID int64) error
	// UpdateBranch brings pull request n's branch up to date with its
	// base, if its head is still head.
	UpdateBranch(ctx context.Context, repo string, n int, head string) error
	// Merge merges pull request n by method ("merge", "squash" or
	// "rebase"), only if its head is still head: what CI passed on.
	Merge(ctx context.Context, repo string, n int, method, head string) error
}

// BranchPRs finds the pull request a branch is the head of: how a task
// whose session opened one by itself learns its number. A Code may have it.
type BranchPRs interface {
	// PRForBranch is the number of repo's newest pull request from
	// branch, open or not; 0 for none.
	PRForBranch(ctx context.Context, repo, branch string) (int, error)
}

// PR is how a pull request is.
type PR struct {
	State     string // OPEN, MERGED, CLOSED
	Mergeable string // MERGEABLE, CONFLICTING, UNKNOWN
	Head      string // the head commit
	Base      string // the base branch
	Checks    string // none, pending, success, failure: the head's checks together
	// Failed is the names of the head's failed checks.
	Failed []string
	// FailedRunIDs are the CI runs among the failed checks: what
	// RerunFailed can re-run.
	FailedRunIDs []int64
	BehindBy     int // commits on the base the head doesn't have
}

// Tasks is a forge's issues (Azure DevOps: work items): where the
// backlog's tasks live, with onctl's own labels for their state and
// priority and comments for their history.
type Tasks interface {
	// Issues is repo's open issues labelled label, with their comments.
	Issues(ctx context.Context, repo, label string) ([]Issue, error)
	// NewIssue opens an issue on repo.
	NewIssue(ctx context.Context, repo, title, body string, labels []string) (*Issue, error)
	// Relabel adds and removes labels on issue n.
	Relabel(ctx context.Context, repo string, n int, add, remove []string) error
	// Comment comments on issue n.
	Comment(ctx context.Context, repo string, n int, body string) error
	// Close closes issue n.
	Close(ctx context.Context, repo string, n int) error
	// Me is the user the forge is spoken to as: whose comments are the
	// backlog's own.
	Me(ctx context.Context) (string, error)
}

// Issue is an issue with its labels and comments, oldest first.
type Issue struct {
	Number   int
	URL      string
	Title    string
	Body     string
	Labels   []string
	Comments []Comment
}

// Comment is one comment on an issue.
type Comment struct {
	ID      int64
	Author  string
	Body    string
	Created time.Time
}
