package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/backlog"
	"github.com/cdalar/onctl/pkg/forge"
	boxrun "github.com/cdalar/onctl/pkg/run"
	tea "github.com/charmbracelet/bubbletea"
)

// `:board`: the tasks (the backlog's open items, tuibacklog.go) and the
// agent sessions working on them (the boxes onctl agent made, runs.go),
// grouped by what they need: NEEDS YOU, READY, WORKING, QUEUED. onctl
// only reads here -- the tasks, the sessions, and each pull request's
// state and checks on GitHub -- and starts nothing on its own: a on a
// queued task picks it up by hand, in a session you're attached to.
//
// The sessions are polled on every tick once the Board has been opened,
// in whichever view is showing, so a desktop notification still goes out
// when an agent starts waiting. The tasks and the pull requests cost a
// call each to GitHub, so they are listed when the Board opens, after an
// action, on R, and otherwise every backlogRefreshEvery while it shows.

// boardGroup is a Board group, in the order they show.
type boardGroup int

const (
	groupNeedsYou boardGroup = iota
	groupReady
	groupWorking
	groupQueued
)

var boardGroups = []struct{ title, colour string }{
	{"NEEDS YOU", "blocked"},
	{"READY", "done"},
	{"WORKING", "running"},
	{"QUEUED", ""},
}

// boardEntry is one Board row: a task, a session, or a task with its
// session.
type boardEntry struct {
	group boardGroup
	why   string // the STATE cell
	s     *boxrun.Run
	it    *backlog.Item
	repo  string
	prN   int
	pr    *forge.PR // nil until listed, or with no pull request
	// branch is the session's branch, else the task's: on GitHub, the
	// pull request it heads is found from it when nothing else says.
	branch string
}

// key is the entry's row key: "t:<id>" for a task, "s:<box>" for a
// session of none.
func (e boardEntry) key() string {
	if e.it != nil {
		return "t:" + strconv.Itoa(e.it.ID)
	}
	return "s:" + e.s.Box
}

// prURL is the entry's pull request, "" without one.
func (e boardEntry) prURL() string {
	if e.s != nil && e.s.PR != "" {
		return e.s.PR
	}
	switch {
	case e.prN == 0:
		return ""
	case boxrun.IsAzureDevOps(e.repo):
		return fmt.Sprintf("%s/pullrequest/%d", e.repo, e.prN)
	}
	return fmt.Sprintf("https://github.com/%s/pull/%d", e.repo, e.prN)
}

// prNumber finds the number in a pull request's URL: GitHub's .../pull/N,
// Azure DevOps' .../pullrequest/N.
var prNumber = regexp.MustCompile(`/pull(?:request)?/(\d+)(?:$|[/?#])`)

// prOf is the pull request number in a session's PR URL, 0 for none.
func prOf(url string) int {
	if m := prNumber.FindStringSubmatch(url); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

// prKey is a pull request's key in tuiModel.prs.
func prKey(repo string, n int) string { return strings.ToLower(repo) + "#" + strconv.Itoa(n) }

// boardEntries is the Board's rows, grouped and in order: a task with a
// live session is one row, the session's. Only those on Settings' Repos
// from forge.
func (m *tuiModel) boardEntries() []boardEntry {
	byBox := map[string]*boxrun.Run{}
	for i := range m.runs {
		byBox[m.runs[i].Box] = &m.runs[i]
	}
	used := map[string]bool{}
	var out []boardEntry
	for _, it := range m.backlog {
		e := boardEntry{it: it, repo: it.Repo, prN: it.PR, branch: it.Branch}
		if r := it.Current(); r != nil && byBox[r.Box] != nil {
			e.s, used[r.Box] = byBox[r.Box], true
			if e.prN == 0 {
				e.prN = prOf(e.s.PR)
			}
			if e.s.Branch != "" {
				e.branch = e.s.Branch
			}
		}
		out = append(out, m.classify(m.withBranchPR(e)))
	}
	for i := range m.runs {
		s := &m.runs[i]
		if used[s.Box] {
			continue
		}
		out = append(out, m.classify(m.withBranchPR(boardEntry{s: s, repo: s.Repo, prN: prOf(s.PR), branch: s.Branch})))
	}
	var sorted []boardEntry
	for g := range boardGroups {
		for _, e := range out {
			if int(e.group) == g && m.onForge(e.repo) {
				sorted = append(sorted, e)
			}
		}
	}
	return sorted
}

// branchKey is a branch's key in tuiModel.branchPRs.
func branchKey(repo, branch string) string { return strings.ToLower(repo) + "@" + branch }

// lookUpBranch reports whether e's pull request is to be found from its
// branch: it has none yet, and a branch of its own -- the one the box is
// on now, which an agent may have switched to.
func (e boardEntry) lookUpBranch() bool {
	return e.prN == 0 && e.branch != "" && e.branch != "main" && e.branch != "master"
}

// withBranchPR is e with the pull request its branch heads, when that's
// all that says which.
func (m *tuiModel) withBranchPR(e boardEntry) boardEntry {
	if e.lookUpBranch() {
		e.prN = m.branchPRs[branchKey(e.repo, e.branch)]
	}
	return e
}

// recordPRs writes on each task the pull request the Board found for it
// and the task doesn't have yet, with its branch: the box that knew it may
// go, and the issue is the task's record.
func (m *tuiModel) recordPRs() tea.Cmd {
	var cmds []tea.Cmd
	for _, e := range m.boardEntries() {
		if e.it == nil || e.it.PR != 0 || e.prN == 0 {
			continue
		}
		id, n, branch := e.it.ID, e.prN, e.branch
		e.it.PR = n // the Board's copy too, so the next refresh doesn't record it again
		cmds = append(cmds, m.backlogAct(id, "link", func(ctx context.Context, l *backlog.Local) (string, error) {
			return fmt.Sprintf("#%d's pull request is #%d", id, n), l.Change(ctx, id, func(it *backlog.Item) error {
				it.PR = n
				if it.Branch == "" {
					it.Branch = branch
				}
				return nil
			})
		}))
	}
	return tea.Batch(cmds...)
}

// classify puts e in its group, saying why.
func (m *tuiModel) classify(e boardEntry) boardEntry {
	if e.prN != 0 {
		e.pr = m.prs[prKey(e.repo, e.prN)]
	}
	set := func(g boardGroup, why string) boardEntry { e.group, e.why = g, why; return e }
	switch {
	case e.s != nil && e.s.Err != "":
		return set(groupNeedsYou, "can't reach the box: "+e.s.Err)
	case e.s != nil && e.s.Waiting():
		return set(groupNeedsYou, "waiting for you")
	case e.pr != nil && e.pr.State == "MERGED":
		return set(groupNeedsYou, "merged: ctrl-d closes the task")
	case e.pr != nil && e.pr.State == "CLOSED":
		return set(groupNeedsYou, "pull request closed")
	case e.pr != nil && e.pr.Checks == "failure":
		return set(groupNeedsYou, "CI failed: "+strings.Join(e.pr.Failed, ", "))
	case e.pr != nil && e.pr.Mergeable == "CONFLICTING":
		return set(groupNeedsYou, "conflicts with "+e.pr.Base)
	case e.it != nil && e.it.State == backlog.NeedsYou:
		return set(groupNeedsYou, orDash(e.it.Note))
	case e.pr != nil && (e.pr.Checks == "success" || e.pr.Checks == "none") && e.s == nil:
		if e.pr.Checks == "none" {
			return set(groupReady, "no CI")
		}
		return set(groupReady, "CI passed")
	case e.s != nil:
		return set(groupWorking, orDash(e.s.Status))
	case e.pr != nil && e.pr.Checks == "pending":
		return set(groupWorking, "CI running")
	case e.prN != 0:
		return set(groupWorking, "pull request open")
	case e.it != nil && e.it.State == backlog.Queued:
		return set(groupQueued, "queued")
	case e.it != nil && starting(e.it):
		// Its box isn't listed yet: still being made, as its log says.
		why := "starting"
		if log := m.startLogs[e.it.Current().Box]; log != nil {
			line := lastLine(log.String())
			if i := strings.LastIndex(line, "\r"); i >= 0 {
				line = strings.TrimSpace(line[i+1:]) // a progress line redrawn in place
			}
			if line != "" {
				why += ": " + line
			}
		}
		return set(groupWorking, why)
	}
	return set(groupNeedsYou, "its session is gone")
}

// boardTaskWidth is the most of a task's first line the Board shows;
// enter shows all of it.
const boardTaskWidth = 50

var boardView = &tableView{
	name:     "board",
	title:    "Board",
	resource: "board",
	columns:  []string{"TASK", "REPO", "STATE", "PR", "BOX"},
	stateCol: 2,
	empty:    "Nothing on the board. Press n to add a task.",
	hotkeys: []hotkey{
		{"enter", "open"}, {"n", "new"}, {"a", "agent"}, {"m", "merge"}, {"r", "redo"},
		{"P", "push+PR"}, {"o", "open PR"}, {"L", "start log"}, {"y", "json"}, {"ctrl-d", "delete"},
	},
	rows: func(m *tuiModel) []tableRow {
		var rows []tableRow
		entries := m.boardEntries()
		for g, grp := range boardGroups {
			n := 0
			for _, e := range entries {
				if int(e.group) == g {
					n++
				}
			}
			if n == 0 {
				continue
			}
			rows = append(rows, tableRow{key: "g:" + grp.title, heading: true, cells: []string{fmt.Sprintf("%s (%d)", grp.title, n), "", "", "", ""}})
			for _, e := range entries {
				if int(e.group) != g {
					continue
				}
				task, box, pr := "  ● a session, no task", "-", "-"
				if e.it != nil {
					// Cut, so a long task doesn't push STATE -- why
					// the row is where it is -- off the screen.
					task = fmt.Sprintf("  #%d %s", e.it.ID, truncateLine(firstLine(e.it.Goal), boardTaskWidth))
				}
				switch {
				case e.s != nil:
					box = e.s.Box
				case e.it != nil && e.it.Current() != nil:
					box = e.it.Current().Box // still starting, or gone
				}
				if e.prN != 0 {
					pr = "#" + strconv.Itoa(e.prN)
				}
				rows = append(rows, tableRow{key: e.key(), state: grp.colour,
					cells: []string{task, orDash(repoLabel(e.repo)), e.why, pr, box}})
			}
		}
		return rows
	},
}

// boardEntry is the Board's entry with row key key, nil for a heading.
func (m *tuiModel) boardEntry(key string) *boardEntry {
	for _, e := range m.boardEntries() {
		if e.key() == key {
			return &e
		}
	}
	return nil
}

// boardCount is the Board tile's line: "2 need you, 1 ready, 3 working".
func (m tuiModel) boardCount() string {
	if !m.loaded["backlog"] && !m.loaded["runs"] {
		return "open to list"
	}
	if s := m.boardTally(nil); s != "" {
		return s
	}
	return "empty"
}

// boardTally counts the Board's rows by group, "2 need you, 1 ready",
// only those on repos when it isn't nil; "" for none.
func (m tuiModel) boardTally(repos []string) string {
	n := make([]int, len(boardGroups))
	for _, e := range m.boardEntries() {
		if repos == nil || slices.ContainsFunc(repos, func(r string) bool { return strings.EqualFold(r, e.repo) }) {
			n[e.group]++
		}
	}
	var parts []string
	for g, word := range []string{"need you", "ready", "working", "queued"} {
		if n[g] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n[g], word))
		}
	}
	return strings.Join(parts, ", ")
}

// listBoard lists what the Board shows: the sessions and the tasks, and
// then (gotBoardPart) their pull requests.
func (m *tuiModel) listBoard() tea.Cmd {
	return tea.Batch(m.list("runs"), m.list("backlog"))
}

// listPRs looks the Board's pull requests up, on GitHub and on Azure
// DevOps: state, checks, head -- and, for a session that didn't say, which
// pull request its branch heads.
func (m *tuiModel) listPRs() tea.Cmd {
	if m.loading["prs"] {
		return nil
	}
	var gh, ado []boardEntry
	for _, e := range m.boardEntries() {
		if e.prN == 0 && !e.lookUpBranch() {
			continue
		}
		if boxrun.IsAzureDevOps(e.repo) {
			ado = append(ado, e)
		} else {
			gh = append(gh, e)
		}
	}
	if len(gh) == 0 && len(ado) == 0 {
		return nil
	}
	m.loading["prs"] = true
	return func() tea.Msg {
		ctx, cancel := backlogCtx(context.Background())
		defer cancel()
		msg := tuiListMsg{resource: "prs", prs: map[string]*forge.PR{}, byBranch: map[string]int{}}
		if len(gh) > 0 {
			code, err := backlogForge(ctx)
			if err != nil {
				msg.err = err
			} else {
				lookUpPRs(ctx, code, gh, func(e boardEntry) string { return e.repo }, false, &msg)
			}
		}
		for _, e := range ado {
			collection, repo, err := forge.AzureRepoURL(e.repo)
			if err != nil {
				continue
			}
			pat, _ := azureDevOpsLogin(e.repo)
			lookUpPRs(ctx, boardAzure(collection, pat), []boardEntry{e}, func(boardEntry) string { return repo }, true, &msg)
		}
		return msg
	}
}

// boardAzure is the Board's Azure DevOps, on collection with pat. A
// variable for tests.
var boardAzure = func(collection, pat string) forge.Code { return forge.NewAzureDevOps(collection, pat) }

// lookUpPRs finds entries' pull requests on code, which names a
// repository as name(e) does, into msg by the Board's own keys: by the
// branch for an entry that has no number, then how each is. One that
// can't be read stays an open pull request, its checks unknown. withHead
// gives the branch as the head: Azure DevOps needs it to say how far
// behind it is, GitHub reads it from the pull request.
func lookUpPRs(ctx context.Context, code forge.Code, entries []boardEntry, name func(boardEntry) string, withHead bool, msg *tuiListMsg) {
	find, _ := code.(forge.BranchPRs)
	for _, e := range entries {
		n := e.prN
		if n == 0 && find != nil {
			if found, err := find.PRForBranch(ctx, name(e), e.branch); err == nil && found != 0 {
				n = found
				msg.byBranch[branchKey(e.repo, e.branch)] = n
			}
		}
		if n == 0 {
			continue
		}
		head := ""
		if withHead {
			head = e.branch
		}
		if pr, err := code.PR(ctx, name(e), n, head); err == nil {
			msg.prs[prKey(e.repo, n)] = pr
		}
	}
}

// handleBoardKey is the Board's own keys; ok is false for the keys every
// table has.
func (m tuiModel) handleBoardKey(key string) (next tea.Model, cmd tea.Cmd, ok bool) {
	if key == "n" {
		next, cmd = m.newOnRepo("the task", tuiModel.askBacklogTask)
		return next, cmd, true
	}
	var e *boardEntry
	if r := m.currentRow(); r != nil {
		e = m.boardEntry(r.key)
	}
	switch key {
	case "enter", "a", "m", "r", "P", "o", "L", "y", "ctrl+d":
		if e == nil {
			return m, nil, true // a heading, or nothing
		}
	default:
		return m, nil, false
	}
	switch key {
	case "enter":
		if e.s != nil {
			next, cmd = m.attachRun(*e.s)
			return next, cmd, true
		}
		m.describeBacklogItem(e.it.ID)
		return m, nil, true
	case "a":
		switch {
		case e.s != nil:
			return m, m.fail("%s has a session already: enter attaches to it", e.s.Box), true
		case e.it == nil:
			return m, m.fail("a starts a session on a task; this session has none"), true
		case e.prN != 0:
			return m, m.fail("#%d has a pull request: r starts a session on it", e.it.ID), true
		case e.it.State == backlog.Done || e.it.State == backlog.Cancelled:
			return m, m.fail("#%d is %s", e.it.ID, e.it.State), true
		case starting(e.it):
			return m, m.fail("#%d's session is starting", e.it.ID), true
		}
		next, cmd = m.pickUp(e.it)
		return next, cmd, true
	case "m":
		if e.group != groupReady || e.pr == nil {
			return m, m.fail("only a READY pull request merges: CI passed on it, and no session is working on it"), true
		}
		next, cmd = m.askMerge(*e)
		return next, cmd, true
	case "r":
		if e.prN == 0 {
			return m, m.fail("r works on a pull request; %s has none yet", e.key()[2:]), true
		}
		next, cmd = m.askText(taskForRedo, e.repo, e.prN, fmt.Sprintf("what should the agent change on %s#%d?", e.repo, e.prN))
		nm := next.(tuiModel)
		if e.it != nil {
			nm.redoItem = e.it.ID
		}
		return nm, cmd, true
	case "P":
		if e.s == nil {
			return m, m.fail("P pushes a session's branch; this task has no session"), true
		}
		return m, tea.Batch(m.openPR(*e.s), m.say("pushing %s and opening a pull request…", e.s.Box)), true
	case "L":
		next, cmd = m.showStartLog(*e)
		return next, cmd, true
	case "o":
		if u := e.prURL(); u != "" {
			openbrowser(u)
			return m, nil, true
		}
		return m, m.fail("no pull request yet"), true
	case "y":
		var v any = e.s
		title := "session.json"
		if e.it != nil {
			v, title = e.it, fmt.Sprintf("#%d.json", e.it.ID)
		}
		m.push(page{kind: pageText, title: title, lines: jsonLines(v)})
		return m, nil, true
	case "ctrl+d":
		if e.s != nil {
			next, cmd = m.askDestroy()
			return next, cmd, true
		}
		id := e.it.ID
		m.ask(fmt.Sprintf("Close #%d?", id), []string{
			"Closes the task. Its pull request and branch stay.",
		}, func(m tuiModel) (tea.Model, tea.Cmd) {
			return m, m.backlogAct(id, "cancel", func(ctx context.Context, l *backlog.Local) (string, error) {
				return fmt.Sprintf("closed #%d", id), l.Cancel(ctx, id)
			})
		})
		return m, nil, true
	}
	return m, nil, false
}

// sessionBox names a new box for a session on repo about what, one no
// VM has.
func (m tuiModel) sessionBox(repo, what string) (string, error) {
	taken := map[string]bool{}
	for _, vm := range m.vms {
		taken[vm.Name] = true
	}
	for _, s := range m.runs {
		taken[s.Box] = true
	}
	n, err := generateName(repoBoxPrefix(repo), what, func(s string) bool { return taken[s] })
	if err != nil {
		return "", err
	}
	return n.box(), nil
}

// startingFor is how long a task's run counts as starting when the
// sessions' poll doesn't list its box yet: the box may still be booting.
// Older, the box is gone and a may start another session.
const startingFor = 5 * time.Minute

// starting is whether its current run began less than startingFor ago:
// a second a then would start a second session.
func starting(it *backlog.Item) bool {
	r := it.Current()
	return r != nil && time.Since(r.Started) < startingFor
}

// endGone ends its runs still marked going, whose boxes are gone: a
// starts a new one.
func endGone(it *backlog.Item, now time.Time) {
	for i := range it.Runs {
		if r := &it.Runs[i]; r.Ended == nil {
			r.Ended, r.Outcome, r.Error = &now, backlog.OutcomeLost, "its box is gone"
		}
	}
}

// pickUp is a on a task with no session -- queued, or one whose box is
// gone: a session on a new box with the task as its first message,
// started without you -- you stay on the Board, and enter on its row
// attaches to it, to watch or to talk to the agent, whenever you like.
// The task is marked working on that box, so the Board shows the two as
// one row: in the Board's copy at once, and in the backlog while the
// session starts -- a project's backlog is GitHub issues, seconds of
// round trips the tui would otherwise sit frozen through.
func (m tuiModel) pickUp(it *backlog.Item) (tea.Model, tea.Cmd) {
	box, err := m.sessionBox(it.Repo, it.Goal)
	if err != nil {
		return m, m.fail("naming a box for #%d: %v", it.ID, err)
	}
	if err := boxrun.AddToRegistry(box, it.Repo); err != nil {
		return m, m.fail("remembering %s: %v", box, err)
	}
	id, started := it.ID, time.Now()
	// The start's end waits for this: a start that fails must find its
	// run recorded, to end it and queue the task again.
	recorded := make(chan struct{})
	record := m.backlogAct(id, "pick up", func(ctx context.Context, l *backlog.Local) (string, error) {
		defer close(recorded)
		return fmt.Sprintf("#%d is worked on in %s", id, box), l.Change(ctx, id, func(it *backlog.Item) error {
			endGone(it, started)
			it.State = backlog.Active
			it.Runs = append(it.Runs, backlog.Run{Kind: backlog.Code, Box: box, Started: started, Launched: true})
			return nil
		})
	})
	// The Board's copy too, until the next listing: a second a on the
	// row would start a second session.
	endGone(it, started)
	it.State = backlog.Active
	it.Runs = append(it.Runs, backlog.Run{Kind: backlog.Code, Box: box, Started: started, Launched: true})
	args := sessionArgs(it.Repo, box, it.Goal)
	if m.activeProject != "" {
		args = append(args, "--project", m.activeProject)
	}
	github, note := detachedGitHub()
	args = append(append(args, "--detach"), github...)
	said := fmt.Sprintf("#%d started on %s: enter attaches%s", id, box, note)
	if m.startLogs == nil {
		m.startLogs, m.startsGoing = map[string]*tailBuffer{}, map[string]bool{}
	}
	log := &tailBuffer{max: 256 << 10}
	m.startLogs[box], m.startsGoing[box] = log, true
	return m, tea.Batch(record, m.backgroundChild(recorded, id, fmt.Sprintf("#%d", id), box, args, said, log), m.spinIfBusy())
}

// detachedGitHub is how a session started without you reaches GitHub,
// with nobody attached to lend it gh's login: this terminal's token kept
// on its box (githubToken: ONCTL_GITHUB_TOKEN, else gh's), so it pushes
// and opens its pull request itself; the egress proxy's, when Settings
// set one; or, with no token here, none -- then P pushes its branch and
// opens the pull request from here, which note says.
func detachedGitHub() (args []string, note string) {
	if slices.Contains(tuiAgentArgs(), "--egress") {
		return nil, ""
	}
	if strings.TrimSpace(os.Getenv("ONCTL_GITHUB_TOKEN")) == "" {
		if token, err := ghAuthToken(); err != nil || token == "" {
			return nil, "; no GitHub login here (gh auth login) to push with, so P opens its PR"
		}
	}
	return []string{"--github", "store"}, ""
}

// showStartLog is L on a row: what onctl agent printed starting its
// session -- making the box, cloning, starting the agent -- as it goes.
func (m tuiModel) showStartLog(e boardEntry) (tea.Model, tea.Cmd) {
	box := ""
	switch {
	case e.s != nil:
		box = e.s.Box
	case e.it != nil && e.it.Last() != nil:
		box = e.it.Last().Box
	}
	log := m.startLogs[box]
	if log == nil {
		return m, m.fail("no start log here: L shows a session this tui started")
	}
	lines := func(m *tuiModel) []string {
		out := strings.Split(strings.TrimRight(log.String(), "\n"), "\n")
		if m.startsGoing[box] {
			out = append(out, "", "… still starting")
		}
		return out
	}
	m.push(page{kind: pageText, title: box + " start", lines: lines(&m), refresh: lines})
	return m, nil
}

// sessionArgs is the `onctl agent` command line of a session the Board
// starts on repo, on the new box box, with first as its first message:
// in the multiplexer Settings name, else herdr (for its status, and so you
// can attach to the agent's own screen), asked for a pull request at the
// end. extra goes before the agent settings.
func sessionArgs(repo, box, first string, extra ...string) []string {
	args := tuiChildArgs(append([]string{"agent", "--repo", repo}, extra...)...)
	args = append(args, "--box", box)
	if v, _ := findAgentSetting("mux").value(agentFileSettings()); v == "" {
		args = append(args, "--mux", "herdr") // the agent settings give it otherwise
	}
	args = append(args, "--prompt", first+boxrun.PRInstruction)
	return append(args, tuiAgentArgs()...)
}

// redo is r's text typed: a session on a new box on the pull request's
// branch, asked to make the change, you attached. On a task, the session
// is recorded as its change run.
func (m tuiModel) redo(repo string, pr int, ask string) (tea.Model, tea.Cmd) {
	box, err := m.sessionBox(repo, ask)
	if err != nil {
		return m, m.fail("naming a box for %s#%d: %v", repo, pr, err)
	}
	if err := boxrun.AddToRegistry(box, repo); err != nil {
		return m, m.fail("remembering %s: %v", box, err)
	}
	if id := m.redoItem; id != 0 {
		ctx, cancel := backlogCtx(context.Background())
		defer cancel()
		if err := m.backlogLocal().Change(ctx, id, func(it *backlog.Item) error {
			it.State = backlog.Active
			it.Runs = append(it.Runs, backlog.Run{Kind: backlog.Change, Box: box, Started: time.Now(), Launched: true, Ask: ask})
			return nil
		}); err != nil {
			return m, m.fail("recording #%d's session: %v", id, err)
		}
	}
	return m.claudeChildFor(m.redoItem, fmt.Sprintf("%s#%d", repo, pr), box, sessionArgs(repo, box, ask, "--pr", strconv.Itoa(pr)))
}

// endFailedRun ends task item's run on box, whose `onctl agent` failed:
// recorded as failed, with why, and a task with no other run going is
// queued again -- not left waiting on a box that may never have been made.
// Its flash is the failure: "starting #3: why; it's queued again".
func (m *tuiModel) endFailedRun(item int, box, why string) tea.Cmd {
	if item == 0 || box == "" {
		return nil
	}
	return m.backlogAct(item, "start", func(ctx context.Context, l *backlog.Local) (string, error) {
		queued := false
		err := l.Change(ctx, item, func(it *backlog.Item) error {
			now := time.Now()
			for i := range it.Runs {
				if r := &it.Runs[i]; r.Box == box && r.Ended == nil {
					r.Ended, r.Outcome, r.Error = &now, backlog.OutcomeFailed, why
				}
			}
			if it.State == backlog.Active && it.Current() == nil {
				it.State, queued = backlog.Queued, true
			}
			return nil
		})
		switch {
		case err != nil:
			return "", fmt.Errorf("%s (and recording that on the task failed: %w)", why, err)
		case queued:
			return "", fmt.Errorf("%s; it's queued again", why)
		}
		return "", errors.New(why)
	})
}

// askMerge is m on a READY row: squash-merge at the head CI passed on --
// a push since makes GitHub refuse it -- and close its task.
func (m tuiModel) askMerge(e boardEntry) (tea.Model, tea.Cmd) {
	repo, n, head := e.repo, e.prN, e.pr.Head
	id := 0
	if e.it != nil {
		id = e.it.ID
	}
	m.ask(fmt.Sprintf("Merge %s#%d?", repo, n), []string{
		fmt.Sprintf("Squash-merges it at the commit CI passed on (%s).", shortSHA(head)),
		"A push since then makes GitHub refuse it.",
	}, func(m tuiModel) (tea.Model, tea.Cmd) {
		return m, m.backlogAct(id, "merge", func(ctx context.Context, l *backlog.Local) (string, error) {
			code, err := backlogForge(ctx)
			if err != nil {
				return "", err
			}
			if err := code.Merge(ctx, repo, n, "squash", head); err != nil {
				return "", err
			}
			if id == 0 {
				return fmt.Sprintf("merged %s#%d", repo, n), nil
			}
			if err := l.Change(ctx, id, func(it *backlog.Item) error { it.PR = n; return nil }); err != nil {
				return "", err
			}
			if err := l.Merged(ctx, id); err != nil {
				return "", fmt.Errorf("merged %s#%d, but couldn't close #%d: %w", repo, n, id, err)
			}
			return fmt.Sprintf("merged %s#%d; #%d is done", repo, n, id), nil
		})
	})
	return m, nil
}
