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

// `:backlog`: `onctl backlog` in the tui -- the open items, each a task
// ending in one pull request, acted on as the backlog's commands do. It
// lists every repo's items; n asks for a task (on which repo: newOnRepo)
// and queues it; m merges a ready item, ctrl-d cancels one. Nothing here
// works the tasks: onctl only reads them.
//
// With repositories named (onctl backlog repos) the backlog is their
// issues, and listing it reads every item's issue and comments, so it is
// listed when the view opens, after an action, on R, and otherwise only
// every backlogRefreshEvery while the view is showing.

// backlogRefreshEvery paces the view's own refreshes.
const backlogRefreshEvery = time.Minute

var backlogView = &tableView{
	name:     "backlog",
	title:    "Backlog",
	resource: "backlog",
	columns: []string{
		"ID", "PRI", "REPO", "STATE", "RUN", "PR", "NOTE", "TASK",
	},
	stateCol: 3,
	empty:    "The backlog is empty. Press n to add a task.",
	hotkeys: []hotkey{
		{"enter", "details"}, {"n", "new"}, {"m", "merge"}, {"o", "open PR"},
		{"y", "json"}, {"ctrl-d", "delete"},
	},
	rows: func(m *tuiModel) []tableRow {
		var rows []tableRow
		for _, it := range m.backlog {
			state, colour := string(it.State), ""
			switch {
			case it.ReadySHA != "":
				state, colour = "ready", "done" // yours to merge
			case it.State == backlog.Active:
				colour = "running"
			case it.State == backlog.NeedsYou:
				colour = "blocked"
			}
			id := strconv.Itoa(it.ID)
			rows = append(rows, tableRow{
				key:   id,
				state: colour,
				cells: []string{id, strconv.Itoa(it.Priority), it.Repo, state, backlogRunText(it), backlogPRText(it), orDash(it.Note), firstLine(it.Goal)},
			})
		}
		return rows
	},
}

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

// switchBacklog makes :backlog the active project's, now that it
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

// backlogCount is the backlog tile's line: "3 open, 1 ready, 1 needs you".
func (m tuiModel) backlogCount() string {
	ready, needs := 0, 0
	for _, it := range m.backlog {
		switch {
		case it.ReadySHA != "":
			ready++
		case it.State == backlog.NeedsYou:
			needs++
		}
	}
	s := fmt.Sprintf("%d open", len(m.backlog))
	if ready > 0 {
		s += fmt.Sprintf(", %d ready", ready)
	}
	if needs > 0 {
		s += fmt.Sprintf(", %d need you", needs)
	}
	return s
}

// handleBacklogKey is the backlog view's own keys; ok is false for the
// keys every table has.
func (m tuiModel) handleBacklogKey(key string) (next tea.Model, cmd tea.Cmd, ok bool) {
	var it *backlog.Item
	if r := m.currentRow(); r != nil {
		it = m.backlogItem(r.key)
	}
	switch key {
	case "n":
		next, cmd := m.newOnRepo("the task", tuiModel.askBacklogTask)
		return next, cmd, true
	case "enter":
		if it != nil {
			m.describeBacklogItem(it.ID)
		}
		return m, nil, true
	case "y":
		if it != nil {
			id := it.ID
			m.push(page{kind: pageText, title: fmt.Sprintf("#%d.json", id), lines: jsonLines(it),
				refresh: func(m *tuiModel) []string {
					if it := m.backlogItem(strconv.Itoa(id)); it != nil {
						return jsonLines(it)
					}
					return nil
				}})
		}
		return m, nil, true
	case "o":
		switch {
		case it == nil:
		case it.PR == 0:
			return m, m.fail("#%d has no pull request yet", it.ID), true
		default:
			openbrowser(fmt.Sprintf("https://github.com/%s/pull/%d", it.Repo, it.PR))
		}
		return m, nil, true
	case "m":
		if it == nil {
			return m, nil, true
		}
		if it.ReadySHA == "" {
			return m, m.fail("#%d isn't ready to merge (%s)", it.ID, orDash(it.Note)), true
		}
		id, repo, pr := it.ID, it.Repo, it.PR
		m.ask(fmt.Sprintf("Merge %s#%d?", repo, pr), []string{
			fmt.Sprintf("Squash-merges #%d's pull request at the commit CI passed on (%s).", id, shortSHA(it.ReadySHA)),
			"A push since then makes GitHub refuse it.",
		}, func(m tuiModel) (tea.Model, tea.Cmd) {
			return m, m.backlogAct(id, "merge", func(ctx context.Context, l *backlog.Local) (string, error) {
				it, err := backlogMergeItem(ctx, l, id, "squash")
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("merged %s#%d; #%d is done", it.Repo, it.PR, id), nil
			})
		})
		return m, nil, true
	case "ctrl+d":
		if it == nil {
			return m, nil, true
		}
		id := it.ID
		m.ask(fmt.Sprintf("Cancel #%d?", id), []string{
			"Closes the task. Its pull request and branch stay.",
		}, func(m tuiModel) (tea.Model, tea.Cmd) {
			return m, m.backlogAct(id, "cancel", func(ctx context.Context, l *backlog.Local) (string, error) {
				return fmt.Sprintf("cancelled #%d", id), l.Cancel(ctx, id)
			})
		})
		return m, nil, true
	}
	return m, nil, false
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
// backlog shown, or the project's n on :repos was under.
func (m tuiModel) addBacklogTask(repo, task string) (tea.Model, tea.Cmd) {
	l := m.backlogLocal()
	var land tea.Cmd
	if m.taskProject != "" && !strings.EqualFold(m.taskProject, m.activeProject) {
		l = backlogLocalFor(m.taskProject) // another project's: :backlog doesn't show it
	} else {
		land = m.landOn(backlogView)
	}
	return m, tea.Batch(land, m.backlogActOn(l, 0, "add", func(ctx context.Context, l *backlog.Local) (string, error) {
		it, err := l.Add(ctx, repo, task, "", "", 0)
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
