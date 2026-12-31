package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"

	boxrun "github.com/cdalar/onctl/pkg/run"

	"github.com/cdalar/onctl/internal/tools"
	"github.com/cdalar/onctl/internal/ui"
	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/pflag"
	"golang.org/x/term"
)

// The tui's keys and the actions behind them: the `:` command prompt,
// the `/` filter, the y/N dialog, the table and text-page keys, and the
// provider call (or `onctl` child process) each action makes.

func (m tuiModel) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.Type == tea.KeyCtrlC {
		return m, tea.Quit
	}
	switch {
	case m.filtering:
		return m.handleFilterKey(msg)
	case m.commanding:
		return m.handleCommandKey(msg)
	case m.tasking:
		return m.handleTaskKey(msg)
	case m.dialog != nil:
		return m.handleDialogKey(msg)
	case m.create != nil:
		return m.handleCreateKey(msg)
	case m.restartForm != nil:
		return m.handleRestartKey(msg)
	}
	// Keys typed quickly (or held) can arrive as one message with
	// several runes; each is a keypress of its own here.
	if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 && !msg.Paste {
		var cmds []tea.Cmd
		var next tea.Model = m
		for _, r := range msg.Runes {
			var cmd tea.Cmd
			next, cmd = next.(tuiModel).handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
			cmds = append(cmds, cmd)
		}
		return next, tea.Batch(cmds...)
	}
	if m.top().kind == pageText {
		return m.handleTextKey(msg)
	}
	return m.handleTableKey(msg)
}

// --- the : prompt ---------------------------------------------------------

func (m tuiModel) handleCommandKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.commanding = false
		m.command.Blur()
		return m, nil
	case tea.KeyEnter:
		m.commanding = false
		m.command.Blur()
		line := m.command.Value()
		m.command.SetValue("")
		return m.runCommand(line)
	case tea.KeyTab:
		return m.completeCommand(1)
	case tea.KeyShiftTab:
		return m.completeCommand(-1)
	}
	var cmd tea.Cmd
	m.command, cmd = m.command.Update(msg)
	return m, cmd
}

// tuiCommands is what tab completes at the `:` prompt: the views' names
// and the other commands.
func tuiCommands() []string {
	names := []string{"help", "provider", "q"}
	for _, v := range tuiViews {
		names = append(names, v.name)
	}
	sort.Strings(names)
	return names
}

// completeCommand is tab (step 1) and shift-tab (-1) at the `:` prompt:
// the first word becomes the first command it starts (`:se` ->
// `:settings `), and while the line is still that completion, tab again
// goes on to the next one it starts, round and round; the candidates
// are flashed, the one filled in marked. Once the command has an
// argument, tab does nothing.
func (m tuiModel) completeCommand(step int) (tea.Model, tea.Cmd) {
	line := m.command.Value()
	if n := len(m.completions); n > 0 && line == m.completions[m.completeAt]+" " {
		m.completeAt = (m.completeAt + step + n) % n
	} else {
		if strings.ContainsAny(line, " \t") {
			return m, nil
		}
		word := strings.ToLower(line)
		m.completions, m.completeAt = nil, 0
		for _, c := range tuiCommands() {
			if strings.HasPrefix(c, word) {
				m.completions = append(m.completions, c)
			}
		}
		if len(m.completions) == 0 {
			return m, nil
		}
		if step < 0 {
			m.completeAt = len(m.completions) - 1
		}
	}
	m.command.SetValue(m.completions[m.completeAt] + " ")
	m.command.CursorEnd()
	if len(m.completions) == 1 {
		return m, nil
	}
	shown := make([]string, len(m.completions))
	for i, c := range m.completions {
		shown[i] = c
		if i == m.completeAt {
			shown[i] = "[" + c + "]"
		}
	}
	return m, m.say("%s  (tab: next)", strings.Join(shown, "  "))
}

// runCommand is a `:` command: a view's name (words after it filter
// it), provider [name], help or q.
func (m tuiModel) runCommand(line string) (tea.Model, tea.Cmd) {
	words := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), ":"))
	if len(words) == 0 {
		return m, nil
	}
	if m.picking {
		switch words[0] {
		case "q", "quit", "help", "provider":
		default:
			return m, m.fail("pick a provider first (enter on one)")
		}
	}
	switch words[0] {
	case "q", "quit":
		return m, tea.Quit
	case "help":
		m.pushHelp()
		return m, nil
	case "provider":
		if len(words) > 1 {
			return m.switchProvider(words[1])
		}
		return m, m.openView(providersView)
	}
	if v := findView(words[0]); v == settingsView {
		return m, m.openSettings()
	} else if v != nil {
		cmd := m.openView(v)
		if len(words) > 1 {
			// `:vms web` opens the view filtered, like k9s's `:pods nginx`.
			m.filter.SetValue(strings.Join(words[1:], " "))
		}
		return m, cmd
	}
	return m, m.fail("unknown command %q (try :board, :vms, :capacity, :settings, :provider, :help, :q)", words[0])
}

// --- the / filter ---------------------------------------------------------

func (m tuiModel) handleFilterKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.filter.SetValue("")
		m.filter.Blur()
		m.filtering = false
		return m, nil
	case tea.KeyEnter:
		m.filter.Blur()
		m.filtering = false
		if m.top().view == reposView { // the repo pick: enter picks at once
			return m.handleTableKey(msg)
		}
		return m, nil
	}
	var cmd tea.Cmd
	m.filter, cmd = m.filter.Update(msg)
	return m, cmd
}

// --- dialogs --------------------------------------------------------------

func (m tuiModel) handleDialogKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	d := m.dialog
	m.dialog = nil
	if d.alert {
		m.flash = "" // the popup said it; don't show it again once it's closed
	}
	s := msg.String()
	if !d.alert {
		last := dialogButtons(d) - 1
		switch s {
		case "left", "shift+tab":
			d.sel = max(d.sel-1, 0)
			m.dialog = d
			return m, nil
		case "right", "tab":
			d.sel = min(d.sel+1, last)
			m.dialog = d
			return m, nil
		case "enter":
			// The highlighted button; it starts on no/cancel, so enter
			// alone is still no, as in destroy's own [y/N].
			if d.yes != nil && d.sel == 0 {
				return d.yes(m)
			}
			if d.sel < len(d.choices) {
				return d.choices[d.sel].do(m)
			}
			return m, nil
		}
	}
	for _, c := range d.choices {
		if s == c.key {
			return c.do(m)
		}
	}
	if d.yes != nil && (s == "y" || s == "Y") {
		return d.yes(m)
	}
	return m, nil
}

// dialogButtons is how many buttons d has: yes and no for a question,
// each choice and cancel for a choice.
func dialogButtons(d *tuiDialog) int {
	if d.yes != nil {
		return 2
	}
	return len(d.choices) + 1
}

// ask opens a y/N question.
func (m *tuiModel) ask(title string, body []string, yes func(m tuiModel) (tea.Model, tea.Cmd)) {
	m.dialog = &tuiDialog{title: title, body: body, yes: yes, sel: 1}
}

// choose opens a choice between a few keys; any other key cancels.
func (m *tuiModel) choose(title string, body []string, choices ...tuiChoice) {
	m.dialog = &tuiDialog{title: title, body: body, choices: choices, sel: len(choices)}
}

// --- table keys -----------------------------------------------------------

// pickingKeys are the table keys that work before a provider is picked:
// moving, filtering, help, back/quit and enter on a provider.
var pickingKeys = map[string]bool{
	"up": true, "k": true, "down": true, "j": true, "pgup": true, "ctrl+b": true,
	"pgdown": true, "ctrl+f": true, "home": true, "g": true, "end": true, "G": true,
	":": true, "/": true, "?": true, "esc": true, "q": true, "enter": true,
}

func (m tuiModel) handleTableKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	t := m.top()
	key := msg.String()
	if m.picking && !pickingKeys[key] {
		return m, nil
	}
	if t.view == boardView {
		if next, cmd, ok := m.handleBoardKey(key); ok {
			return next, cmd
		}
	}
	if t.view == reposView {
		if next, cmd, ok := m.handleReposKey(key); ok {
			return next, cmd
		}
	}
	if t.view == settingsView {
		if next, cmd, ok := m.handleSettingsKey(key); ok {
			return next, cmd
		}
	}
	switch key {
	case "up", "k":
		m.move(-1)
		return m, nil
	case "down", "j":
		m.move(1)
		return m, nil
	case "pgup", "ctrl+b":
		m.move(-m.tableHeight())
		return m, nil
	case "pgdown", "ctrl+f":
		m.move(m.tableHeight())
		return m, nil
	case "home", "g":
		m.moveTo(false)
		return m, nil
	case "end", "G":
		m.moveTo(true)
		return m, nil
	case ":":
		m.commanding = true
		m.command.SetValue("")
		return m, m.command.Focus()
	case "/":
		m.filtering = true
		return m, m.filter.Focus()
	case "?":
		m.pushHelp()
		return m, nil
	case ",":
		return m, m.openSettings()
	case "esc":
		switch {
		case m.filter.Value() != "":
			m.filter.SetValue("")
		case t.view == vmsView && len(m.markedVMs()) > 0:
			clear(m.marked)
		case t.view == vmsView && m.vmOnly != "":
			m.vmOnly = ""
		case len(m.pages) > 1:
			m.pop()
		}
		return m, nil
	case "q":
		if len(m.pages) > 1 {
			m.pop()
			return m, nil
		}
		return m, tea.Quit
	case "R", "f5":
		if t.view == reposView {
			return m, tea.Batch(m.list("vms"), m.listRepos(true), m.spinIfBusy())
		}
		return m, m.refreshAll()
	case "enter":
		r := m.currentRow()
		switch {
		case r == nil:
			return m, nil
		case t.view == providersView:
			return m.switchProvider(r.key)
		case t.view == imagePickView:
			return m.pickImage(r.key)
		case t.view == harnessPickView:
			return m.pickHarness(r.key)
		case t.view == vmsView:
			// On a VM, enter opens its shell, as s does; d describes it.
			return m.ssh(r.key)
		}
		return m, nil
	}
	if t.view == vmsView {
		if only, ok := vmFilters[key]; ok {
			if only == m.vmOnly {
				only = "" // the same key again: all of them
			}
			m.vmOnly = only
			return m, nil
		}
		switch key {
		case "n":
			return m.openCreate("", "")
		case " ":
			// Select the row's VM, or not any more, and go on to the next.
			if r := m.currentRow(); r != nil {
				if m.marked[r.key] {
					delete(m.marked, r.key)
				} else {
					m.marked[r.key] = true
				}
				m.move(1)
			}
			return m, nil
		case "x":
			m.showAgents = !m.showAgents
			if !m.showAgents {
				// ctrl-d mustn't be about VMs just put out of sight.
				for name := range m.agentVMs {
					delete(m.marked, name)
				}
			}
			return m, nil
		case "d":
			return m.describe()
		case "y":
			return m.showJSON()
		case "ctrl+d":
			return m.askDestroy()
		}
		return m.handleVMKey(msg)
	}
	return m, nil
}

// handleVMKey is the keys that act on the page's VM: the row's in the
// vms view, or the one a describe page is about.
func (m tuiModel) handleVMKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	vm := m.currentVM()
	if vm == nil {
		return m, nil
	}
	switch msg.String() {
	case "s":
		return m.ssh(vm.Name)
	case "a":
		return m.claude(vm.Name)
	case "p":
		// One key for both ways: a running VM is paused, after asking;
		// a paused one resumed.
		if vmStateRank(vm.Status) == 1 {
			return m.resume(vm)
		}
		return m.askPause(vm)
	case "ctrl+r":
		return m.restart(vm)
	}
	return m, nil
}

// restart is restart.go. A dead VM restarts at once: there is nothing left
// to lose. Any other is asked about first, as its memory goes.
func (m tuiModel) restart(vm *cloud.Vm) (tea.Model, tea.Cmd) {
	if v, ok := m.pending[vm.Name]; ok {
		return m, m.fail("%s is being %s", vm.Name, pastTense(v))
	}
	c := m.c
	if !c.CanRestart() {
		return m, m.fail("%s can't restart a VM (only fc can)", cloudProvider)
	}
	name := vm.Name
	run := func(m tuiModel, vm *cloud.Vm) (tea.Model, tea.Cmd) {
		return m.act(vm, "restart", -1, func() (string, error) {
			restarted, err := c.Restart(name, cloud.RestartOptions{})
			if err != nil {
				return "", err
			}
			if restarted.EgressCut { // why is only in the log
				return fmt.Sprintf("restarted %s, but it has no network: create it again", name), nil
			}
			return "", nil
		})
	}
	if c.IsDead(*vm) {
		return run(m, vm)
	}
	lost := "Its disk is kept; anything only in its memory is lost."
	if vmStateRank(vm.Status) == 1 {
		lost = "It boots from its disk instead of resuming (p): what was in its memory when it was paused is lost."
	}
	m.ask(fmt.Sprintf("Restart %s?", name), []string{
		fmt.Sprintf("This will reboot VM %q.", name), lost,
	}, func(m tuiModel) (tea.Model, tea.Cmd) {
		vm := m.vm(name)
		if vm == nil {
			return m, nil
		}
		return run(m, vm)
	})
	return m, nil
}

// resume is resume.go: make sure the onctl SSH key exists and attach it.
func (m tuiModel) resume(vm *cloud.Vm) (tea.Model, tea.Cmd) {
	if v, ok := m.pending[vm.Name]; ok {
		return m, m.fail("%s is being %s", vm.Name, pastTense(v))
	}
	c := m.c
	name := vm.Name
	return m.act(vm, "resume", 1, func() (string, error) {
		keyID, err := resumeKey(c)
		if err != nil {
			return "", err
		}
		resumed, err := c.Resume(name, keyID)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("resumed %s (IP %s)", name, orDash(resumed.IP)), nil
	})
}

// askPause is pause.go, after asking as pause.go does without -f: on a
// cloud provider a pause snapshots the VM and deletes the server, so one
// stray keypress on the selected row took down whatever ran there. A VM
// that's already pending or isn't running is refused before the question.
func (m tuiModel) askPause(vm *cloud.Vm) (tea.Model, tea.Cmd) {
	if v, ok := m.pending[vm.Name]; ok {
		return m, m.fail("%s is being %s", vm.Name, pastTense(v))
	}
	if vmStateRank(vm.Status) != 0 {
		return m, m.fail("%s is %s, not running; can't pause it", vm.Name, vm.Status)
	}
	c := m.c
	name := vm.Name
	m.ask(fmt.Sprintf("Pause %s?", name), []string{
		fmt.Sprintf("This will pause VM %q to stop its compute cost; it stops until resumed.", name),
		fmt.Sprintf("Data is preserved; resume with p (onctl resume %s).", name),
	}, func(m tuiModel) (tea.Model, tea.Cmd) {
		vm := m.vm(name)
		if vm == nil {
			return m, nil
		}
		// pause.go: the name is all the providers need.
		return m.act(vm, "pause", 0, func() (string, error) {
			return "", c.Pause(name, false)
		})
	})
	return m, nil
}

// --- text pages -----------------------------------------------------------

func (m tuiModel) handleTextKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	t := m.top()
	h := m.tableHeight()
	switch msg.String() {
	case "up", "k":
		t.scroll = max(t.scroll-1, 0)
	case "down", "j":
		t.scroll = min(t.scroll+1, max(len(t.lines)-h, 0))
	case "pgup", "ctrl+b", "b":
		t.scroll = max(t.scroll-h, 0)
	case "pgdown", "ctrl+f", "f", " ":
		t.scroll = min(t.scroll+h, max(len(t.lines)-h, 0))
	case "home", "g":
		t.scroll = 0
	case "end", "G":
		t.scroll = max(len(t.lines)-h, 0)
	case "esc", "q":
		m.pop()
	case ":":
		m.commanding = true
		m.command.SetValue("")
		return m, m.command.Focus()
	case "?":
		m.pushHelp()
	case ",":
		return m, m.openSettings()
	case "y":
		return m.showJSON()
	case "d", "enter":
		return m.describe()
	case "ctrl+d":
		return m.askDestroy()
	default:
		return m.handleVMKey(msg)
	}
	return m, nil
}

// pushHelp shows the keys: the view's hotkeys, the common ones, and the
// sort letters.
func (m *tuiModel) pushHelp() {
	v := vmsView
	for i := len(m.pages) - 1; i >= 0; i-- {
		if m.pages[i].kind == pageTable {
			v = m.pages[i].view
			break
		}
	}
	lines := []string{"General", ""}
	general := [][2]string{
		{":<view> [text]", "switch view: board, vms, capacity, settings (`:vms web` filters too)"},
		{":provider [name]", "switch cloud provider (a list to pick from without a name)"},
		{":help", "this page"}, {":q", "quit (ctrl-c too)"},
		{", (comma)", "Settings, over the page you're on; esc comes back to it (:settings too)"},
		{"tab", "complete the command; again for the next (`:se` -> `:settings `)"},
		{"/text", "filter the rows; esc clears"},
		{"j/k ↑/↓", "move; ctrl-f/ctrl-b page; g/G top/bottom"},
		{"esc", "back to the previous page, and from a view to the Board"}, {"R", "refresh now (the VMs also every " + tuiRefreshEvery.String() + ")"},
		{"q", "quit (on a page: back)"},
	}
	for _, g := range general {
		lines = append(lines, fmt.Sprintf("  %-18s %s", g[0], g[1]))
	}
	lines = append(lines, "", v.title, "")
	for _, h := range v.hotkeys {
		lines = append(lines, fmt.Sprintf("  %-14s %s", h.key, h.label))
	}
	if v == reposView {
		lines = append(lines, "", "Repos",
			"  n on the Board brought you here, to pick the repository the task is on: type to filter, enter",
			"  picks, esc goes back. The repositories are those of Settings' Repos from: gh's account's (gh api",
			"  user/repos), or the Azure DevOps collections' in Settings, one flat list, newest push first.",
			"  The lists are cached (~/.onctl/repos.json, projects.json) and asked of GitHub again when an hour old, or with R.")
	}
	if v == boardView {
		lines = append(lines, "", "Board",
			"  The tasks in ~/.onctl/board.json (`onctl board`), one row each, and nothing else. STATE is the task's,",
			"  from the file: todo (no box yet), active (a box is on it), done (onctl board done). AGENT is what the",
			"  box of an active task says: working, asking you (a question, in the middle of its work), your",
			"  turn (its turn ended: read, and answer or mark the task done), paused or stopped (enter continues),",
			"  not started (enter starts it), saved (the box is gone, its conversation is kept on this machine:",
			"  enter carries on with it on a new box), box gone (nothing kept: enter starts over) or unreachable.",
			"  A done task's box is deleted at once when all its work is committed and pushed and no terminal",
			"  is open on it. Otherwise its AGENT says how long the box has left (rm in 12m) and it goes 30",
			"  minutes after the task got done. Its conversation is kept here first.",
			"  d shows a task's details: the whole of its text, with its repo, state, agent, box, pull request,",
			"  harness, what it was started with and when it was added; esc comes back. It follows the Board.",
			"  l shows a task's log: its conversation as kept on this machine (you, the agent, the tools it used),",
			"  for any task whose box was copied from -- there, at work or gone. A running box is copied again",
			"  first. j/k scroll it, G is its end, where it opens. Nothing else starts on its own.",
			"  enter takes you to the task's agent: attached to its box when that's there (ctrl-q",
			"  detaches; the agent keeps working). On a task with no box it asks which image the new box is",
			"  made from -- the default is Settings' Default image -- and starts the agent on it, with the task",
			"  as its first message; you are not attached. r starts a task's agent at once, asking nothing, on",
			"  the default image. On a done task that still has its box, r makes it active again: the box",
			"  stays and the conversation goes on; enter only looks, and the box still goes. ctrl-r starts a task again from the beginning, on a new box: a form asks",
			"  for its agent, LLM (empty: Anthropic), model, and the box's size and image, filled in with",
			"  Settings'; enter restarts. The agent, LLM and model are the task's own from then on, whatever",
			"  Settings say later; the box it was on stays, for :vms. n adds a task: pick its repo from the list, then type it, or",
			"  leave it empty for a session with nothing asked of the agent yet. h gives a task a harness of",
			"  its own in place of Settings' Harness, picked from the list (`onctl harness ls`), none, or one",
			"  typed in. A task that has started moves to a new box under it, with its conversation; its old",
			"  box is deleted, after saying what on it isn't pushed and asking. o opens the pull",
			"  request the agent opened, which its box reports and the Board writes into the task; ctrl-d takes",
			"  a task off the Board and deletes its box, with what on it isn't pushed (asking first). The boxes are polled on every",
			"  refresh, and a desktop notification goes out when an agent starts waiting.",
			"  space selects a task (* before its id), space again unselects it; ctrl-a selects every task listed, after",
			"  the state and / filters (2, ctrl-a: the active ones), and unselects them when they all are; esc unselects all.",
			"  With tasks selected, ctrl-d deletes those, asking once, instead of the one under the cursor; a task",
			"  whose box can't be deleted stays selected, to try again. The other keys stay the cursor's.",
			"  v shows the tasks as cards, one each, with the whole title, the task's text, and its repo, pull",
			"  request, box and harness; v again brings the rows back. On the cards the arrows move across too.",
			"  Each state has a mark and a colour: ○ todo, ◐ active, ✔ done (greyed). So has the agent: ● at work",
			"  (green), ▲ waiting for you (yellow), ‖ paused or stopped, ✘ gone or not started (red), ! out of",
			"  reach. The title tallies the tasks by the same marks. A card's border is its agent's colour.",
			"  1, 2 and 3 list only the tasks that are todo, active or done; 4 only those whose agent waits for",
			"  you (asking you, your turn). The same key again, 0 or esc lists them all. / narrows what is listed.")
	}
	if v == settingsView {
		lines = append(lines, "", "Settings",
			"  Where boxes are made and what runs on them. FROM says where each value comes from: a flag of",
			"  `onctl agent` beats an environment variable (ONCTL_AGENT, ONCTL_LLM_BASE_URL, ONCTL_LLM_MODEL,",
			"  ONCTL_EGRESS, ONCTL_AGENT_BIN), which beats the agent: section of the onctl.yaml on the File row.",
			"  enter changes a row: the Provider opens the provider pick (as :provider), the rest are written",
			"  to onctl.yaml, its comments kept. The API key is ONCTL_LLM_API_KEY's only: never written to a file.",
			"  Repos from is whose repositories the Board's n lists: GitHub's or Azure DevOps'.",
			"  Azure DevOps is the collections whose repositories it lists. Its login is this terminal's: ONCTL_ADO_PAT,",
			"  else the one git has stored for the server, else az login's; enter on that row checks it.")
	}
	if v == vmsView {
		lines = append(lines, "", "VMs",
			"  The VMs `onctl agent` ran on are under AI SESSIONS, the rest under OTHER VMS (no headings without sessions).",
			"  The sessions are hidden, only counted, until x shows them (x again hides them); / finds them either way.",
			"  1 lists only the running VMs, 2 the paused, 3 the dead; 0, the same number again or esc lists them all.",
			"  A number finds the hidden sessions too.",
			"  Running first, newest first. enter and s run `onctl ssh <vm>`; d describes the VM;",
			"  a runs `onctl agent --box <vm>` (a coding agent on the VM, with this directory's project;",
			"  on an AI session, with --continue: back to its conversation, the box resumed if it's paused);",
			"  n runs `onctl create` in the foreground with what the form asks;",
			"  p pauses a running VM, after asking (`onctl pause`: a snapshot, then the server is deleted, on Hetzner),",
			"  and resumes a paused one (`onctl resume`); ctrl-d is `onctl destroy`, and asks first.",
			"  space selects a VM (* before its name), space again unselects it, esc unselects all; with VMs selected,",
			"  ctrl-d destroys those, asking once, instead of the one under the cursor. The other keys stay the cursor's.",
			"  ctrl-r restarts a VM from its own disk (`onctl restart`, fc only): a dead one at once, any other after asking.")
	}
	m.push(page{kind: pageText, title: "help", lines: lines})
}

// --- actions --------------------------------------------------------------

// describe pushes the page's VM as a describe page.
func (m tuiModel) describe() (tea.Model, tea.Cmd) {
	t := m.top()
	vm := m.currentVM()
	if vm == nil {
		return m, nil
	}
	if t.kind == pageText && t.vm == vm.Name && t.title == vm.Name {
		return m, nil // already there
	}
	name := vm.Name
	m.push(page{kind: pageText, title: name, vm: name, lines: m.describeVMPage(*vm),
		refresh: func(m *tuiModel) []string {
			if vm := m.vm(name); vm != nil {
				return m.describeVMPage(*vm)
			}
			return nil
		}})
	return m, nil
}

// showJSON pushes the page's VM as the provider returns it.
func (m tuiModel) showJSON() (tea.Model, tea.Cmd) {
	vm := m.currentVM()
	if vm == nil {
		return m, nil
	}
	name := vm.Name
	m.push(page{kind: pageText, title: name + ".json", vm: name, lines: jsonLines(*vm),
		refresh: func(m *tuiModel) []string {
			if vm := m.vm(name); vm != nil {
				return jsonLines(*vm)
			}
			return nil
		}})
	return m, nil
}

func jsonLines(v any) []string {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return []string{err.Error()}
	}
	return strings.Split(string(data), "\n")
}

// act runs one of the provider's per-VM calls on vm in the background,
// with the VM marked pending meanwhile. wantRank, when not -1, is the
// state group (vmStateRank) the VM must be in -- pause needs a live VM,
// resume a paused one -- so a sure-to-fail call isn't made. fn's
// string, if any, is what to flash on success.
func (m tuiModel) act(vm *cloud.Vm, verb string, wantRank int, fn func() (string, error)) (tea.Model, tea.Cmd) {
	if v, ok := m.pending[vm.Name]; ok {
		return m, m.fail("%s is being %s", vm.Name, pastTense(v))
	}
	if wantRank != -1 && vmStateRank(vm.Status) != wantRank {
		want := "running"
		if wantRank == 1 {
			want = "paused"
		}
		return m, m.fail("%s is %s, not %s; can't %s it", vm.Name, vm.Status, want, verb)
	}
	name := vm.Name
	m.pending[name] = verb
	run := func() tea.Msg {
		result, err := fn()
		// relist: with several VMs destroyed at once, the listing in flight
		// when the last is done may still have it.
		return tuiActionMsg{name: name, verb: verb, err: err, result: result, relist: "vms"}
	}
	return m, tea.Batch(run, m.say("%s %s…", presentTense(verb), name), m.spinIfBusy())
}

// askDestroy is destroy's confirmation, then the call it makes: for the
// VMs selected in the table, else the page's VM.
func (m tuiModel) askDestroy() (tea.Model, tea.Cmd) {
	vm := m.currentVM()
	if marked := m.markedVMs(); m.top().kind == pageTable && len(marked) > 0 {
		vm = marked[0]
		var idle []*cloud.Vm // those nothing is being done to already
		for _, v := range marked {
			if _, ok := m.pending[v.Name]; !ok {
				idle = append(idle, v)
			}
		}
		if len(idle) > 1 {
			return m.askDestroyAll(idle)
		}
		if len(idle) == 1 {
			vm = idle[0]
		}
	}
	if vm == nil {
		return m, nil
	}
	if v, ok := m.pending[vm.Name]; ok {
		return m, m.fail("%s is being %s", vm.Name, pastTense(v))
	}
	name, snapshot := vm.Name, m.isSnapshot(vm)
	title := fmt.Sprintf("Destroy %s?", name)
	body := []string{fmt.Sprintf("This will permanently destroy VM %q and all its data.", name), "This cannot be undone."}
	if snapshot {
		title = fmt.Sprintf("Delete %s's snapshot?", name)
		body = []string{
			fmt.Sprintf("%s is paused: all that's left of it is a snapshot (and the public IP kept for it).", name),
			"Deleting the snapshot means it can never be resumed. This cannot be undone.",
		}
	}
	m.ask(title, body, func(m tuiModel) (tea.Model, tea.Cmd) {
		vm := m.vm(name)
		if vm == nil {
			return m, nil
		}
		return m.act(vm, "destroy", -1, destroyCall(m.c, name, snapshot))
	})
	return m, nil
}

// destroyListed is how many VMs the question about several names, so its
// buttons stay on a small screen.
const destroyListed = 12

// askDestroyAll asks once about several VMs, then destroys each as
// askDestroy would.
func (m tuiModel) askDestroyAll(vms []*cloud.Vm) (tea.Model, tea.Cmd) {
	var names []string
	snapshots := 0
	for _, vm := range vms {
		names = append(names, vm.Name)
		if m.isSnapshot(vm) {
			snapshots++
		}
	}
	listed := strings.Join(names[:min(len(names), destroyListed)], ", ")
	if more := len(names) - destroyListed; more > 0 {
		listed += fmt.Sprintf(" and %d more", more)
	}
	body := append(wrapLines(listed, m.alertWidth()), "", "This will permanently destroy these VMs and all their data.")
	if snapshots > 0 {
		body = append(body, fmt.Sprintf("%d paused: only a snapshot is left, and it is deleted.", snapshots))
	}
	body = append(body, "This cannot be undone.")
	m.ask(fmt.Sprintf("Destroy %d VMs?", len(names)), body, func(m tuiModel) (tea.Model, tea.Cmd) {
		var cmds []tea.Cmd
		for _, name := range names {
			vm := m.vm(name)
			if vm == nil || m.pending[name] != "" {
				continue // gone, or being worked on, since the question
			}
			next, cmd := m.act(vm, "destroy", -1, destroyCall(m.c, name, m.isSnapshot(vm)))
			m = next.(tuiModel)
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(append(cmds, m.say("destroying %d VMs…", len(cmds)))...)
	})
	return m, nil
}

// isSnapshot tells whether vm is paused on a provider where that leaves
// only a snapshot (Hetzner), which destroy says, and deletes as such.
// Exactly "paused", ListPaused's: a powered-off server ("off") is filed
// with the paused ones too, but it's still a server.
func (m tuiModel) isSnapshot(vm *cloud.Vm) bool {
	_, ok := m.c.Provider().(cloud.SnapshotDestroyer)
	return ok && vm.Status == "paused"
}

// destroyCall destroys the VM named name through pkg/box, which deletes
// its snapshot when that's all there is of it; snapshot only picks the
// message saying so.
func destroyCall(c *box.Client, name string, snapshot bool) func() (string, error) {
	if snapshot {
		return func() (string, error) {
			return "deleted " + name + "'s snapshot", c.Destroy(name)
		}
	}
	return func() (string, error) { return "", c.Destroy(name) }
}

// ssh hands the terminal to `onctl ssh <name>` -- a separate process,
// so its terminal handling (raw mode, its own stdin reader) can't
// interfere with this program's.
func (m tuiModel) ssh(name string) (tea.Model, tea.Cmd) {
	if vm := m.vm(name); vm != nil && vmStateRank(vm.Status) == 1 {
		return m, m.fail("%s is %s; press p to resume it first", name, vm.Status)
	}
	return m.runChild("ssh", name, tuiChildArgs("ssh", name))
}

// claude hands the terminal to `onctl agent`: on the VM named name
// (--box), or, with none, on the project's own box, created if need
// be. As on the command line, the project is the directory the tui
// was started in. A paused VM is resumed by onctl agent itself.
func (m tuiModel) claude(name string) (tea.Model, tea.Cmd) {
	if name == "" {
		dir, err := projectDir()
		if err != nil {
			return m, m.fail("claude: %v", err)
		}
		name = boxrun.BoxName(dir)
	}
	args := claudeArgs(name)
	if m.agentVMs[name] {
		args = append(args, "--continue") // its session, not a new one
	}
	return m.runChild("claude", name, args)
}

// claudeArgs is the `onctl agent` command line for the box named name.
func claudeArgs(name string) []string {
	return append(tuiChildArgs("agent", "--box", name), tuiAgentArgs()...)
}

// switchProvider is `:provider name`: the tui quits, and tuiCmd starts
// it again on that provider (see switchProvider in tui.go for why it
// isn't done in place).
func (m tuiModel) switchProvider(name string) (tea.Model, tea.Cmd) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !tools.Contains(cloudProviderList, name) {
		return m, m.fail("unknown provider %q (one of %s)", name, strings.Join(cloudProviderList, ", "))
	}
	// fc or ch on a Mac: say so now, not at the first create.
	if err := box.LocalVMMCheck(name, hostOS); err != nil {
		return m, m.fail("%s", err)
	}
	if why := providerUnavailable(name); why != "" {
		return m, m.fail("%s %s", name, why)
	}
	if name == cloudProvider {
		return m, m.say("already on %s", name)
	}
	// boxes and openshell need no onctl.yaml (see initState); the others
	// fail without a .onctl directory, so offer the `onctl init` they ask
	// for.
	if !configOptional(name) && tuiNeedsInit() {
		return m.askInit(name)
	}
	m.switchTo = name
	return m, tea.Quit
}

// resumeKey puts the onctl SSH key on the provider and is its ID, for the
// VM a resume recreates (a variable so the page, with no ~/.ssh, can do
// without).
var resumeKey = func(c *box.Client) (string, error) {
	publicKeyFile, _ := getSSHKeyFilePaths("")
	return c.AddSSHKey(publicKeyFile)
}

// tuiNeedsInit reports that no .onctl directory exists yet (a variable so
// tests needn't depend on the home directory they run in).
var tuiNeedsInit = func() bool {
	_, err := resolveConfigDir()
	return err != nil
}

// tuiInitArgs is the `onctl init` the tui runs: it has asked already, so
// not the project-folder question init would add.
var tuiInitArgs = []string{"init", "--global"}

// askInit offers to run `onctl init` before switching to name; once it
// has run the tui switches, as if enter had been pressed again.
func (m tuiModel) askInit(name string) (tea.Model, tea.Cmd) {
	m.ask("Run onctl init?",
		[]string{"onctl isn't set up yet: no .onctl directory in this directory or your home.", fmt.Sprintf("`onctl init` creates it; then the tui switches to %s.", name)},
		func(m tuiModel) (tea.Model, tea.Cmd) {
			m.initThen = name
			return m.runChild("init", "", tuiInitArgs)
		})
	return m, nil
}

// runChild runs this binary again with args in the foreground (the
// alternate screen is left meanwhile, so the command's output shows as
// usual) and reports back when it exits. Its stderr is also kept, to
// show why it failed once the screen is back.
func (m tuiModel) runChild(verb, name string, args []string) (tea.Model, tea.Cmd) {
	if childInProcess != nil {
		return m, childInProcess(verb, name, args)
	}
	exe, err := os.Executable()
	if err != nil {
		return m, m.fail("finding onctl: %v", err)
	}
	c := exec.Command(exe, args...)
	var stderr bytes.Buffer
	c.Stderr = io.MultiWriter(os.Stderr, &stderr)
	c.Env = childEnv(os.Environ(), term.IsTerminal(int(os.Stderr.Fd())))
	return m, tea.ExecProcess(c, func(err error) tea.Msg {
		return tuiChildDoneMsg{verb: verb, name: name, err: err, stderr: stderr.String()}
	})
}

// childEnv is a child's environment: the tui's, and when the tui's stderr
// is a terminal, word that the child's stderr gets there too, though it is
// a pipe. Without it the child takes its output for a log's, and an
// image's download is a column of lines, not a progress bar.
func childEnv(env []string, stderrIsTerminal bool) []string {
	if !stderrIsTerminal {
		return env
	}
	return append(env[:len(env):len(env)], ui.StderrForwardedEnv+"=1")
}

// childInProcess, when set, does what runChild would start a child
// process for, in this process: the browser build (browser_js.go), which
// can't start one. It answers with a tuiChildDoneMsg, as the child would.
var childInProcess func(verb, name string, args []string) tea.Cmd

// tuiChildArgs is the argument list for an `onctl` child: the
// subcommand and its args, then the provider this tui resolved and
// every root flag given to it (--config, --gcp-project, ...), so the child
// lands on the same cloud and account.
func tuiChildArgs(args ...string) []string {
	args = append(args, "--provider", cloudProvider)
	rootCmd.PersistentFlags().VisitAll(func(f *pflag.Flag) {
		if f.Changed && f.Name != "provider" {
			args = append(args, "--"+f.Name, f.Value.String())
		}
	})
	return args
}
