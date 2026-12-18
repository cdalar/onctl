package backlog

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/cdalar/onctl/pkg/project"
)

// Local is a CLI's backlog, kept in its file on this machine: nothing of
// it is read from or written to a forge. Local is a Store, and has what
// the CLIs' backlog commands do to an item.
type Local struct {
	// Path is the backlog file.
	Path string
	// Command is the CLI's, for what to tell you to run.
	Command string
	// Project, when set, is the project repository this backlog is for.
	Project string
	// ReadProject, when set, is Project's project.yaml: a task on a
	// repository it doesn't list is refused.
	ReadProject func(ctx context.Context) (*project.Project, error)
}

func (l *Local) Load(context.Context) (*Backlog, error) { return Load(l.Path) }

func (l *Local) Update(_ context.Context, fn func(q *Backlog) error) error {
	return Update(l.Path, fn)
}

// ImportFrom copies the open items of the backlog file at path into this
// backlog (Backlog.Import), and returns the copies.
func (l *Local) ImportFrom(ctx context.Context, path string) ([]*Item, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	from, err := Load(path)
	if err != nil {
		return nil, err
	}
	var added []*Item
	err = l.Update(ctx, func(q *Backlog) error {
		added = q.Import(from)
		return nil
	})
	return added, err
}

// Add queues a task on repo. On a project, a repository its project.yaml
// doesn't list is refused.
func (l *Local) Add(ctx context.Context, repo, goal, model, harness string, priority int) (*Item, error) {
	if l.Project != "" && l.ReadProject != nil {
		p, err := l.ReadProject(ctx)
		if err != nil {
			return nil, fmt.Errorf("the project %s's %s: %w", l.Project, project.ProjectFile, err)
		}
		if p.RepoFor(repo) == nil {
			return nil, fmt.Errorf("%s isn't a repository of the project %s (its %s)", repo, p.Name, project.ProjectFile)
		}
	}
	var it *Item
	err := l.Update(ctx, func(q *Backlog) error {
		it = q.Add(repo, goal, model, priority, time.Now())
		it.Harness = harness
		return nil
	})
	return it, err
}

// SetLimits sets the limits given (nil leaves one as it is) and returns
// them all.
func (l *Local) SetLimits(ctx context.Context, global, perRepo *int) (Limits, error) {
	var lim Limits
	err := l.Update(ctx, func(q *Backlog) error {
		if global != nil {
			q.Limits.Global = *global
		}
		if perRepo != nil {
			q.Limits.PerRepo = *perRepo
		}
		if q.Limits.Global < 1 || q.Limits.PerRepo < 1 {
			return errors.New("a limit is at least 1")
		}
		lim = q.Limits
		return nil
	})
	return lim, err
}

// Change applies fn to item id.
func (l *Local) Change(ctx context.Context, id int, fn func(it *Item) error) error {
	return l.Update(ctx, func(q *Backlog) error {
		it := q.Item(id)
		if it == nil {
			return fmt.Errorf("no backlog item #%d", id)
		}
		if err := fn(it); err != nil {
			return err
		}
		it.Updated = time.Now()
		return nil
	})
}

// Cancel stops working on item id; its pull request and branch stay,
// and the next pass deletes its boxes.
func (l *Local) Cancel(ctx context.Context, id int) error {
	return l.Change(ctx, id, func(it *Item) error {
		if it.State == Done || it.State == Cancelled {
			return fmt.Errorf("#%d is %s already", id, it.State)
		}
		it.State, it.Note = Cancelled, "cancelled"
		if r := it.Current(); r != nil {
			now := time.Now()
			r.Ended, r.Outcome, r.Error = &now, OutcomeLost, "cancelled"
		}
		return nil
	})
}

// Merged records a merge made here at once, rather than leaving the item
// ready to merge until a pass sees the pull request merged. The pass
// still deletes its boxes (done items keep none).
func (l *Local) Merged(ctx context.Context, id int) error {
	return l.Change(ctx, id, func(it *Item) error {
		if it.State == Cancelled {
			return nil
		}
		it.State, it.Note, it.ReadySHA = Done, "merged", ""
		return nil
	})
}

// RequestChange asks for changes to item id's pull request.
func (l *Local) RequestChange(ctx context.Context, id int, text string) error {
	return l.Change(ctx, id, func(it *Item) error { return RequestChange(it, text, time.Now()) })
}

// Retry gives an item that needs you one more run of each kind.
func (l *Local) Retry(ctx context.Context, id int) error {
	return l.Change(ctx, id, func(it *Item) error {
		if it.State != NeedsYou {
			return fmt.Errorf("#%d is %s, not waiting for you", id, it.State)
		}
		it.State, it.Note, it.Extra = Active, "retrying", it.Extra+1
		// A failure seen before counts as new: re-run its jobs again first.
		it.Reruns, it.Updates = nil, nil
		return nil
	})
}

var _ Store = (*Local)(nil)
