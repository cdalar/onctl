// Package forge is what onctl asks of the forge a run's repository is on:
// its pull requests (Code). See docs/plans/agent-layer.md.
package forge

import (
	"context"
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
