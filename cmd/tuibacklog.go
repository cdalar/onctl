package cmd

import (
	"context"
	"fmt"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"strconv"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/backlog"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// `:backlog`: `onctl backlog` in the tui -- the open items, each a task
// ending in one pull request, with what the dispatcher is doing about
// it. The passes are `onctl backlog dispatch`'s, which the tui runs in
// the background (tuidispatch.go) unless another process does; this view
// watches them and acts on items as the backlog's commands do. It lists
// the active repo's items (0: every repo's); n asks for a task on the
// active repo and queues it; m merges a ready item, c
// asks for changes, x cancels, r retries, l shows what dispatch did.
//
// With repositories named (onctl backlog repos) the backlog is their
// issues, and listing it reads every item's issue and comments, so it is
// listed when the view opens, after an action, on R, and otherwise only
// every backlogRefreshEvery while the view is showing.

// backlogRefreshEvery paces the view's own refreshes.
const backlogRefreshEvery = time.Minute

var backlogView = &tableView{
	name:     "backlog",
	aliases:  []string{"bl", "tasks", "issues"},
	title:    "Backlog",
	resource: "backlog",
	columns: []column{
		{"ID", 'I'}, {"PRI", 'P'}, {"REPO", 'O'}, {"STATE", 'S'}, {"RUN", 0}, {"PR", 0}, {"NOTE", 0}, {"TASK", 'T'},
	},
	stateCol: 3,
	empty:    "The backlog is empty. Press n to add a task.",
	hotkeys: []hotkey{
		{"n", "new task"}, {"enter", "details"}, {"m", "merge"}, {"c", "ask for changes"},
		{"x", "cancel"}, {"r", "retry"}, {"o", "open PR"}, {"l", "dispatch log"}, {"t", "GitHub token"}, {"0", "all repos"},
	},
	rows: func(m *tuiModel) []tableRow {
		var rows []tableRow
		for _, it := range m.backlog {
			if !m.backlogShows(it) {
				continue
			}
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
				key:      id,
				state:    colour,
				cells:    []string{id, strconv.Itoa(it.Priority), it.Repo, state, backlogRunText(it), backlogPRText(it), orDash(it.Note), firstLine(it.Goal)},
				sortKeys: []string{fmt.Sprintf("%08d", it.ID), fmt.Sprintf("%08d", 1<<20-it.Priority)},
			})
		}
		return rows
	},
}

// backlogShows reports whether :backlog lists it: the active repo's
// items, or every repo's with none active or after 0.
func (m *tuiModel) backlogShows(it *backlog.Item) bool {
	return m.activeRepo == "" || m.backlogAllRepo || it.Repo == m.activeRepo
}

// backlogScope is :backlog's title note: whose items it lists.
func (m tuiModel) backlogScope() string {
	if m.activeRepo == "" || m.backlogAllRepo {
		return "all repos"
	}
	return m.activeRepo
}

// listBacklog is the backlog's open items, as `onctl backlog` lists
// them, and whether a dispatch is running its passes.
func listBacklog(l *backlog.Local) ([]*backlog.Item, bool, error) {
	ctx, cancel := backlogCtx(context.Background())
	defer cancel()
	q, err := l.Load(ctx)
	if err != nil {
		return nil, false, err
	}
	var items []*backlog.Item
	for _, it := range q.Sorted() {
		if it.State != backlog.Done && it.State != backlog.Cancelled {
			items = append(items, it)
		}
	}
	return items, q.Loop != "" && time.Since(q.LoopSeen) <= backlog.LoopStale, nil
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
// changed: its own items, and its dispatcher, started if it wasn't
// running (it is made active, so it is dispatched from now on) unless x
// stopped it.
func (m *tuiModel) switchBacklog() {
	m.bl, m.backlog, m.backlogAt, m.backlogAllRepo = nil, nil, time.Time{}, false
	delete(m.loaded, "backlog")
	delete(m.listErr, "backlog")
	if m.activeProject != "" && !boxrun.IsAzureDevOps(m.activeProject) && !dispatchStopped(m.activeProject) {
		m.disps.start(m.activeProject)
	}
	m.disp = m.disps.of(m.activeProject)
	if m.disp != nil {
		_, m.dispState, m.dispWhy = m.disp.drain()
	} else {
		m.dispState, m.dispWhy = dispatchStarting, ""
	}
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

// gotBacklog takes a listing, saying -- the first time, and when it
// stops -- that nothing runs the backlog's passes, since then nothing on
// it moves.
func (m *tuiModel) gotBacklog(items []*backlog.Item, dispatching bool) tea.Cmd {
	first := m.backlogAt.IsZero()
	was := m.dispatching
	if m.disp != nil {
		dispatching = dispatching || m.dispState == dispatchStarting || m.dispState == dispatchHere || m.dispState == dispatchElsewhere
	}
	m.backlog, m.dispatching, m.backlogAt = items, dispatching, time.Now()
	if dispatching || !(first || was) {
		return nil
	}
	switch {
	case m.disp == nil:
		return m.say("nothing is running the backlog: run onctl backlog dispatch in a terminal, or this tui on boxes")
	case m.dispState == dispatchNeedsToken:
		return m.askToken(false)
	}
	return m.setFlash(m.disp.label(m.dispState, m.dispWhy), true)
}

// gotDispatch takes what the tui's passes did since the last tick: on
// :backlog flashed, the backlog listed again since they changed it, and
// the GitHub token asked for when they wait for it.
func (m *tuiModel) gotDispatch() tea.Cmd {
	// The other projects' dispatchers: what they did stays in their own
	// log (l, on :backlog with the project active), not flashed here.
	for _, d := range m.disps {
		if d != m.disp {
			d.drain()
		}
	}
	if m.disp == nil {
		return nil
	}
	events, state, why := m.disp.drain()
	m.dispState, m.dispWhy = state, why
	if t := m.top(); m.atTop || t.kind != pageTable || t.view != backlogView {
		return nil
	}
	var cmds []tea.Cmd
	if len(events) > 0 {
		last := events[len(events)-1]
		text := last.Text
		if len(events) > 1 {
			text += fmt.Sprintf(" (and %d more: l)", len(events)-1)
		}
		cmds = append(cmds, m.setFlash(text, last.Err), m.list("backlog"), m.spinIfBusy())
	}
	if state == dispatchNeedsToken {
		cmds = append(cmds, m.askToken(false))
	}
	return tea.Batch(cmds...)
}

// askToken opens the prompt for the GitHub token the passes need: once
// by itself, again on t (again).
func (m *tuiModel) askToken(again bool) tea.Cmd {
	if m.disp == nil || (m.tokenAsked && !again) || m.tasking || m.dialog != nil || m.create != nil || m.build != nil {
		return nil
	}
	m.tokenAsked = true
	m.startTask(taskForToken, "", 0, "the GitHub token runs keep on their boxes: fine-grained, the backlog's repos, Contents + Pull requests read/write (github.com/settings/personal-access-tokens/new)")
	m.task.EchoMode = textinput.EchoPassword
	return tea.Batch(m.task.Focus(), m.say("dispatch needs a GitHub token for its runs; esc: later (t)"))
}

// saveToken saves the token typed and starts the passes with it.
func (m *tuiModel) saveToken(token string) tea.Cmd {
	d := m.disp
	return func() tea.Msg {
		where, err := d.setToken(token)
		return tuiActionMsg{name: "the GitHub token", verb: "save", err: err,
			result: "saved the GitHub token " + where + "; dispatch starts"}
	}
}

// dispatchLabel is the backlog's title note: who runs its passes.
func (m tuiModel) dispatchLabel() string {
	if m.disp == nil {
		if m.dispatching {
			return "dispatching"
		}
		return "no dispatch"
	}
	switch m.dispState {
	case dispatchHere:
		return "dispatching here"
	case dispatchElsewhere:
		return "dispatching elsewhere"
	case dispatchNeedsToken:
		return "dispatch needs a token: t"
	case dispatchCant:
		return "no dispatch: l"
	}
	return "dispatch starting"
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
		next, cmd := m.newOnActiveRepo(tuiModel.askBacklogTask)
		return next, cmd, true
	case "0":
		if m.activeRepo != "" {
			m.backlogAllRepo = !m.backlogAllRepo
		}
		return m, nil, true
	case "enter", "d":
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
	case "c":
		if it == nil {
			return m, nil, true
		}
		if it.PR == 0 {
			return m, m.fail("#%d has no pull request yet", it.ID), true
		}
		next, cmd := m.askText(taskForChange, it.Repo, it.ID, fmt.Sprintf("what should change on %s#%d? (a run makes it on the PR's branch)", it.Repo, it.PR))
		return next, cmd, true
	case "x":
		if it == nil {
			return m, nil, true
		}
		id := it.ID
		m.ask(fmt.Sprintf("Cancel #%d?", id), []string{
			"Stops working on it: the next pass deletes its boxes.",
			"Its pull request and branch stay.",
		}, func(m tuiModel) (tea.Model, tea.Cmd) {
			return m, m.backlogAct(id, "cancel", func(ctx context.Context, l *backlog.Local) (string, error) {
				return fmt.Sprintf("cancelled #%d", id), l.Cancel(ctx, id)
			})
		})
		return m, nil, true
	case "l":
		if m.disp == nil {
			return m, m.fail("this tui runs no dispatch: the backlog's runs go on boxes, and it's on %s", cloudProvider), true
		}
		m.push(page{kind: pageText, title: "dispatch", lines: m.disp.lines(),
			refresh: func(m *tuiModel) []string { return m.disp.lines() }})
		return m, nil, true
	case "t":
		if m.disp == nil {
			return m, m.fail("this tui runs no dispatch: the backlog's runs go on boxes, and it's on %s", cloudProvider), true
		}
		return m, m.askToken(true), true
	case "r":
		if it == nil {
			return m, nil, true
		}
		id := it.ID
		return m, m.backlogAct(id, "retry", func(ctx context.Context, l *backlog.Local) (string, error) {
			return fmt.Sprintf("#%d is active again", id), l.Retry(ctx, id)
		}), true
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
// backlog shown, or b on :projects' project's.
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
		s := fmt.Sprintf("queued #%d on %s", it.ID, it.Repo)
		if q, err := l.Load(ctx); err == nil && (q.Loop == "" || time.Since(q.LoopSeen) > backlog.LoopStale) {
			s += "; nothing is running the backlog: onctl backlog dispatch"
		}
		return s, nil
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
