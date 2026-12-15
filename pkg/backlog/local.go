package backlog

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cdalar/onctl/pkg/forge"
	"github.com/cdalar/onctl/pkg/project"
)

// Local is a CLI's backlog: kept in its file until Repos names a
// repository, and from then on the open issues labelled onctl in the
// repositories named (docs/plans/agent-layer.md). The repositories are
// listed one per line in <Path>.repos. Local is a Store, whichever it is,
// and has what the CLIs' backlog commands do to an item.
type Local struct {
	// Path is the backlog file.
	Path string
	// Tasks is the forge the issues are on; nil for GitHub, with the
	// token gh would use.
	Tasks func(ctx context.Context) (forge.Tasks, error)
	// Command is the CLI's, for what to tell you to run.
	Command string
	// Project, when set, is the project repository this backlog is the
	// ledger of, for good: Ledger is it, and it can't be set otherwise.
	Project string

	mu     sync.Mutex
	key    string  // the repositories issues is for
	issues *Issues // found once: Me is a call to the forge
}

func (l *Local) reposPath() string { return l.Path + ".repos" }

// Repos are the repositories whose issues are the backlog; none while
// it's the file.
func (l *Local) Repos() ([]string, error) {
	data, err := os.ReadFile(l.reposPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var repos []string
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			repos = append(repos, line)
		}
	}
	return repos, nil
}

// SetRepos makes repos' issues the backlog; none makes it the file
// again.
func (l *Local) SetRepos(repos []string) error {
	if l.Project != "" && len(repos) > 0 {
		return fmt.Errorf("this is the project %s's backlog, in its issues: its repositories are its project.yaml's", l.Project)
	}
	if err := os.MkdirAll(filepath.Dir(l.reposPath()), 0o700); err != nil {
		return err
	}
	data := strings.Join(repos, "\n")
	if data != "" {
		data += "\n"
	}
	return os.WriteFile(l.reposPath(), []byte(data), 0o600)
}

func (l *Local) ledgerPath() string { return l.Path + ".ledger" }

// Ledger is the project repository whose issues are the backlog, as a
// project's ledger (Issues.Project); "" when it isn't one.
func (l *Local) Ledger() (string, error) {
	if l.Project != "" {
		return l.Project, nil
	}
	data, err := os.ReadFile(l.ledgerPath())
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(data)), err
}

// SetLedger makes repo's issues the backlog, as its project's ledger; ""
// stops that. Items already elsewhere stay where they are: nothing is
// moved.
func (l *Local) SetLedger(repo string) error {
	if l.Project != "" {
		return fmt.Errorf("this is the project %s's backlog, in its issues: it stays there", l.Project)
	}
	if repo == "" {
		err := os.Remove(l.ledgerPath())
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.ledgerPath()), 0o700); err != nil {
		return err
	}
	return os.WriteFile(l.ledgerPath(), []byte(repo+"\n"), 0o600)
}

// fileReader is a forge that can read a repository's files: what a
// ledger needs to read its project.yaml.
type fileReader interface {
	File(ctx context.Context, repo, path string) ([]byte, error)
}

// Store is where the backlog is: the file, the issues of Repos, or a
// project's ledger (Ledger).
func (l *Local) Store(ctx context.Context) (Store, error) {
	repos, err := l.Repos()
	if err != nil {
		return nil, err
	}
	ledger, err := l.Ledger()
	if err != nil {
		return nil, err
	}
	switch {
	case ledger != "" && len(repos) > 0:
		return nil, fmt.Errorf("the backlog is set to both a ledger (%s) and repositories' issues (%s): %s backlog ledger none, or %s backlog repos rm", ledger, strings.Join(repos, ", "), l.Command, l.Command)
	case ledger != "":
		repos = []string{ledger}
	case len(repos) == 0:
		return File(l.Path), nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	key := ledger + "|" + strings.Join(repos, ",")
	if l.issues != nil && l.key == key {
		return l.issues, nil
	}
	find := l.Tasks
	if find == nil {
		find = githubTasks
	}
	tasks, err := find(ctx)
	if err != nil {
		return nil, err
	}
	me, err := tasks.Me(ctx)
	if err != nil {
		return nil, fmt.Errorf("asking the forge who you are: %w", err)
	}
	is := &Issues{Tasks: tasks, Repos: repos, Path: l.Path, Me: me}
	if ledger != "" {
		// Read once: a project.yaml changed while this runs is read by
		// the next process.
		files, ok := tasks.(fileReader)
		if !ok {
			return nil, errors.New("a ledger needs a forge that reads its project.yaml: GitHub")
		}
		data, err := files.File(ctx, ledger, project.ProjectFile)
		if err != nil {
			return nil, fmt.Errorf("the ledger %s's %s: %w", ledger, project.ProjectFile, err)
		}
		if is.Project, err = project.Parse(data); err != nil {
			return nil, fmt.Errorf("the ledger %s: %w", ledger, err)
		}
	}
	l.issues, l.key = is, key
	return l.issues, nil
}

func githubTasks(ctx context.Context) (forge.Tasks, error) {
	token, err := forge.GitHubToken(ctx, "github.com")
	if err != nil {
		return nil, err
	}
	return forge.NewGitHub("github.com", token), nil
}

func (l *Local) Load(ctx context.Context) (*Backlog, error) {
	s, err := l.Store(ctx)
	if err != nil {
		return nil, err
	}
	return s.Load(ctx)
}

func (l *Local) Update(ctx context.Context, fn func(q *Backlog) error) error {
	s, err := l.Store(ctx)
	if err != nil {
		return err
	}
	return s.Update(ctx, fn)
}

// Import moves the file's open items of Repos to issues (Issues.Import).
func (l *Local) Import(ctx context.Context) ([]string, error) {
	s, err := l.Store(ctx)
	if err != nil {
		return nil, err
	}
	is, ok := s.(*Issues)
	if !ok {
		return nil, fmt.Errorf("the backlog is in %s: name its repositories first (%s backlog repos add owner/name)", filepath.Base(l.Path), l.Command)
	}
	return is.Import(ctx)
}

// ImportFrom copies the open items of the backlog file at path into this
// backlog (Backlog.Import), and returns the copies. While the backlog is
// repositories' issues, an item of a repository that isn't one of them
// refuses the import, as Add refuses it.
func (l *Local) ImportFrom(ctx context.Context, path string) ([]*Item, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	from, err := Load(path)
	if err != nil {
		return nil, err
	}
	repos, err := l.Repos()
	if err != nil {
		return nil, err
	}
	for _, it := range from.Items {
		if len(repos) > 0 && it.State != Done && it.State != Cancelled && !slices.Contains(repos, it.Repo) {
			return nil, fmt.Errorf("the backlog is the issues of %s, not %s: %s backlog repos add %s first", strings.Join(repos, ", "), it.Repo, l.Command, it.Repo)
		}
	}
	var added []*Item
	err = l.Update(ctx, func(q *Backlog) error {
		added = q.Import(from)
		return nil
	})
	return added, err
}

// Add queues a task on repo. A repository whose issues aren't the
// backlog is refused: its issue would be opened and then never read. On
// a ledger, a repository its project doesn't list is refused when its
// issue is opened (Issues.open).
func (l *Local) Add(ctx context.Context, repo, goal, model, harness string, priority int) (*Item, error) {
	repos, err := l.Repos()
	if err != nil {
		return nil, err
	}
	if ledger, err := l.Ledger(); err != nil || ledger != "" {
		repos = nil // checked against project.yaml instead
		if err != nil {
			return nil, err
		}
	}
	if len(repos) > 0 && !slices.Contains(repos, repo) {
		return nil, fmt.Errorf("the backlog is the issues of %s, not %s: %s backlog repos add %s first", strings.Join(repos, ", "), repo, l.Command, repo)
	}
	var it *Item
	err = l.Update(ctx, func(q *Backlog) error {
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
