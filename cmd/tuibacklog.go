package cmd

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/backlog"
	tea "github.com/charmbracelet/bubbletea"
)

// The backlog's open items, each a task ending in one pull request: the
// Board's tasks (tuiboard.go). n queues one, as `onctl backlog add`
// does. Nothing here works the tasks: onctl only reads them.
//
// With repositories named (onctl backlog repos) the backlog is their
// issues, and listing it reads every item's issue and comments, so it is
// listed when the Board opens, after an action, on R, and otherwise on
// every tick (tuiRefreshEvery, as the header's "Refreshed" clock) while
// the Board is showing, so a task added elsewhere shows up by itself.

// backlogRefreshEvery paces the Board's own refreshes of the tasks.
const backlogRefreshEvery = tuiRefreshEvery

// prRefreshEvery paces the pull-request lookups the Board makes along
// with its own refreshes of the tasks: a call to GitHub per pull request.
const prRefreshEvery = time.Minute

// listBacklog is the backlog's open items, as `onctl backlog` lists
// them.
func listBacklog(l *backlog.Local) ([]*backlog.Item, error) {
	ctx, cancel := backlogCtx(context.Background())
	defer cancel()
	q, err := l.Load(ctx)
	if err != nil {
		return nil, err
	}
	var items []*backlog.Item
	for _, it := range q.Sorted() {
		if it.State != backlog.Done && it.State != backlog.Cancelled {
			items = append(items, it)
		}
	}
	return items, nil
}

// backlogLocal is the model's backlog, the active project's (else this
// machine's own), made once per project: with repositories named, it
// keeps who the forge says you are.
func (m *tuiModel) backlogLocal() *backlog.Local {
	if m.bl == nil {
		m.bl = backlogLocalFor(m.activeProject)
	}
	return m.bl
}

// switchBacklog makes the Board's tasks the active project's, now that it
// changed: its own items.
func (m *tuiModel) switchBacklog() {
	m.bl, m.backlog, m.backlogAt = nil, nil, time.Time{}
	delete(m.loaded, "backlog")
	delete(m.listErr, "backlog")
}

// backlogItem is the item with ID key, nil when there's none.
func (m *tuiModel) backlogItem(key string) *backlog.Item {
	for _, it := range m.backlog {
		if strconv.Itoa(it.ID) == key {
			return it
		}
	}
	return nil
}

// backlogAct does one thing to the backlog in the background, flashing
// what it did and listing the backlog again.
func (m *tuiModel) backlogAct(id int, verb string, do func(ctx context.Context, l *backlog.Local) (string, error)) tea.Cmd {
	return m.backlogActOn(m.backlogLocal(), id, verb, do)
}

// backlogActOn is backlogAct on the backlog l.
func (m *tuiModel) backlogActOn(l *backlog.Local, id int, verb string, do func(ctx context.Context, l *backlog.Local) (string, error)) tea.Cmd {
	name := "#" + strconv.Itoa(id)
	if id == 0 {
		name = "a task"
	}
	m.pending[name] = verb
	return tea.Batch(func() tea.Msg {
		ctx, cancel := backlogCtx(context.Background())
		defer cancel()
		result, err := do(ctx, l)
		return tuiActionMsg{name: name, verb: verb, err: err, result: result, relist: "backlog"}
	}, m.spinIfBusy())
}

// addBacklogTask queues task on repo, as `onctl backlog add` does: on the
// Board's backlog, or the project's n on :repos was under.
func (m tuiModel) addBacklogTask(repo, task string) (tea.Model, tea.Cmd) {
	l := m.backlogLocal()
	var land tea.Cmd
	if m.taskProject != "" && !strings.EqualFold(m.taskProject, m.activeProject) {
		l = backlogLocalFor(m.taskProject) // another project's: the Board doesn't show it
	} else {
		land = m.landOn(boardView)
	}
	return m, tea.Batch(land, m.backlogActOn(l, 0, "add", func(ctx context.Context, l *backlog.Local) (string, error) {
		// The title goes first: the Board's row and the issue's title.
		goal := strings.TrimSpace(task)
		if title := taskTitle(ctx, goal); title != goal {
			goal = title + "\n\n" + goal
		}
		it, err := l.Add(ctx, repo, goal, "", "", 0)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("queued #%d on %s", it.ID, it.Repo), nil
	}))
}

// describeBacklogItem pushes item id's page: everything the backlog
// knows of it, its runs newest last, following it as the backlog is
// listed again.
func (m *tuiModel) describeBacklogItem(id int) {
	key := strconv.Itoa(id)
	m.push(page{kind: pageText, title: "#" + key, lines: describeBacklogItem(m.backlogItem(key)),
		refresh: func(m *tuiModel) []string {
			if it := m.backlogItem(key); it != nil {
				return describeBacklogItem(it)
			}
			return nil
		}})
}

func describeBacklogItem(it *backlog.Item) []string {
	if it == nil {
		return nil
	}
	kv := func(k, v string) string { return fmt.Sprintf("%-12s%s", k+":", v) }
	state := string(it.State)
	if it.ReadySHA != "" {
		state += ", ready to merge at " + shortSHA(it.ReadySHA)
	}
	lines := []string{
		kv("ID", "#"+strconv.Itoa(it.ID)),
		kv("Repo", it.Repo),
		kv("State", state),
		kv("Priority", strconv.Itoa(it.Priority)),
		kv("Note", orDash(it.Note)),
		kv("PR", backlogPRText(it)),
		kv("Branch", orDash(it.Branch)),
		kv("Model", orDash(it.Model)),
	}
	if it.Change != "" {
		lines = append(lines, "", "Changes asked for, not yet taken on:")
		for _, l := range strings.Split(it.Change, "\n") {
			lines = append(lines, "  "+l)
		}
	}
	lines = append(lines, "", "Runs:")
	if len(it.Runs) == 0 {
		lines = append(lines, "  none yet")
	}
	for _, r := range it.Runs {
		outcome := "running"
		if r.Ended != nil {
			outcome = r.Outcome
		}
		line := fmt.Sprintf("  %-12s %-28s %-8s %s", r.Kind, r.Box, outcome, vmAge(r.Started)+" ago")
		if r.Error != "" {
			line += " -- " + r.Error
		}
		lines = append(lines, line)
	}
	lines = append(lines, "", "Task:")
	for _, l := range strings.Split(it.Goal, "\n") {
		lines = append(lines, "  "+l)
	}
	return lines
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
