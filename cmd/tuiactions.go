package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"

	"github.com/cdalar/onctl/internal/tools"
	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/pflag"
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
	case m.build != nil:
		return m.handleBuildKey(msg)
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
	if msg.String() == "ctrl+t" && !m.picking {
		return m, m.enter(m.app.other())
	}
	if m.atTop {
		return m.handleTopKey(msg)
	}
	switch m.top().kind {
	case pageText:
		return m.handleTextKey(msg)
	case pageHome:
		return m.handleHomeKey(msg)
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
// and the other commands. Aliases (`:vm`, `:ctx`) are typed out.
func tuiCommands() []string {
	names := []string{"create", "ssh", "claude", "help", "home", "agents", "q"}
	for _, v := range tuiViews {
		names = append(names, v.name)
	}
	sort.Strings(names)
	return names
}

// completeCommand is tab (step 1) and shift-tab (-1) at the `:` prompt:
// the first word becomes the first command it starts (`:pro` ->
// `:projects `), and while the line is still that completion, tab again
// goes on to the next (`:providers `), round and round; the candidates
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

// runCommand is a `:` command: a view's name, q, help, create, ssh,
// claude or provider.
func (m tuiModel) runCommand(line string) (tea.Model, tea.Cmd) {
	words := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), ":"))
	if len(words) == 0 {
		return m, nil
	}
	if m.picking {
		switch words[0] {
		case "q", "quit", "exit", "help", "h", "?", "provider", "providers", "pv", "ctx":
		default:
			return m, m.fail("pick a provider first (enter on one)")
		}
	}
	switch words[0] {
	case "q", "quit", "exit":
		return m, tea.Quit
	case "help", "h", "?":
		m.atTop = false
		m.pushHelp()
		return m, nil
	case "home", "main", "top":
		m.goTop()
		return m, nil
	case "agents", "agent", "work":
		cmd := m.enter(agentsApp)
		m.goHome()
		return m, cmd
	case "create", "new":
		cmd := m.enter(vmsApp)
		next, more := m.openCreate("", "")
		return next, tea.Batch(cmd, more)
	case "ssh", "shell":
		if len(words) < 2 {
			return m, m.fail("usage: :ssh <vm>")
		}
		return m.ssh(words[1])
	case "claude":
		if len(words) > 1 {
			return m.claude(words[1])
		}
		return m.claude("")
	case "provider", "providers", "ctx", "cloud":
		if len(words) > 1 {
			return m.switchProvider(words[1])
		}
		return m, m.openView(providersView)
	}
	if v := findView(words[0]); v != nil {
		cmd := m.openView(v)
		if len(words) > 1 {
			// `:vms web` opens the view filtered, like k9s's `:pods nginx`.
			m.filter.SetValue(strings.Join(words[1:], " "))
		}
		return m, cmd
	}
	return m, m.fail("unknown command %q (try :home, :vms, :runs, :images, :sizes, :repos, :agents, :provider, :claude, :help, :q)", words[0])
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
	if t.view == runsView {
		if next, cmd, ok := m.handleRunsKey(key); ok {
			return next, cmd
		}
	}
	if t.view == backlogView {
		if next, cmd, ok := m.handleBacklogKey(key); ok {
			return next, cmd
		}
	}
	if t.view == reposView {
		if next, cmd, ok := m.handleReposKey(key); ok {
			return next, cmd
		}
	}
	if t.view == projectsView {
		if next, cmd, ok := m.handleProjectsKey(key); ok {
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
	case "esc":
		switch {
		case m.filter.Value() != "":
			m.filter.SetValue("")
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
	case "R", "ctrl+r", "f5":
		if t.view == reposView {
			return m, tea.Batch(m.list("vms"), m.listRepos(true), m.spinIfBusy())
		}
		return m, m.refreshAll()
	case "0", "1", "2":
		if t.view == vmsView {
			m.stateFilter = stateFilter(key[0] - '0')
		}
		return m, nil
	case "c":
		switch t.view {
		case imagesView:
			if r := m.currentRow(); r != nil {
				return m.openCreate(r.key, "")
			}
		case sizesView:
			if r := m.currentRow(); r != nil {
				return m.openCreate("", r.key)
			}
		}
		return m.openCreate("", "")
	case "b":
		if t.view == imagesView {
			return m.openBuild()
		}
	case "enter":
		if r := m.currentRow(); r != nil {
			switch t.view {
			case providersView:
				return m.switchProvider(r.key)
			case reposView:
				return m.setActiveRepo(r.key)
			}
		}
		if t.view == providersView || t.view == reposView {
			return m, nil
		}
		// On a VM, enter opens its shell, as s does; d describes it.
		if t.view == vmsView {
			if vm := m.currentVM(); vm != nil {
				return m.ssh(vm.Name)
			}
			return m, nil
		}
		return m.describe()
	case "d":
		return m.describe()
	case "y":
		return m.showJSON()
	case " ":
		if r := m.currentRow(); r != nil && t.view == vmsView {
			if m.marked[r.key] {
				delete(m.marked, r.key)
			} else {
				m.marked[r.key] = true
			}
			m.move(1)
		}
		return m, nil
	case "ctrl+d":
		if t.view == vmsView && len(m.markedVMs()) > 0 {
			return m.askDestroyMarked()
		}
		return m.askDestroy()
	}
	// shift+letter sorts by the column with that letter.
	if len(key) == 1 && key[0] >= 'A' && key[0] <= 'Z' {
		for i, col := range t.view.columns {
			if col.sort == rune(key[0]) {
				if t.sortCol == i {
					t.sortDesc = !t.sortDesc
				} else {
					t.sortCol, t.sortDesc = i, false
				}
				return m, nil
			}
		}
	}
	return m.handleVMKey(msg)
}

// handleVMKey is the keys that act on the page's VM: the row's in the
// vms view, or the one a describe page is about.
func (m tuiModel) handleVMKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	vm := m.currentVM()
	if vm == nil {
		return m, nil
	}
	c := m.c
	switch msg.String() {
	case "s":
		return m.ssh(vm.Name)
	case "a":
		return m.claude(vm.Name)
	case "p":
		return m.askPause(vm)
	case "r":
		// resume.go: make sure the onctl SSH key exists and attach it.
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
	case "t":
		return m.askRestart(vm)
	}
	return m, nil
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
		fmt.Sprintf("Data is preserved; resume with r (onctl resume %s).", name),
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

// askRestart is restart.go: a cold boot from the VM's own disk, on the
// providers that can (cloud.Restarter), after asking -- what's only in
// the VM's memory is lost. Any state will do: restart also brings back
// a paused VM and one whose process died.
func (m tuiModel) askRestart(vm *cloud.Vm) (tea.Model, tea.Cmd) {
	c := m.c
	if !c.CanRestart() {
		return m, m.fail("this provider does not support restart (only fc does)")
	}
	if v, ok := m.pending[vm.Name]; ok {
		return m, m.fail("%s is being %s", vm.Name, pastTense(v))
	}
	name := vm.Name
	m.ask(fmt.Sprintf("Restart %s?", name), []string{
		fmt.Sprintf("This will reboot VM %q from its disk.", name),
		"Anything only in its memory is lost.",
	}, func(m tuiModel) (tea.Model, tea.Cmd) {
		vm := m.vm(name)
		if vm == nil {
			return m, nil
		}
		return m.act(vm, "restart", -1, func() (string, error) {
			restarted, err := c.Restart(name, cloud.RestartOptions{})
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("restarted %s (IP %s)", name, orDash(restarted.IP)), nil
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
		{":<view>", "switch view: vms, images, sizes, providers; runs, backlog, repos (`:vms web` filters too)"},
		{":home", "the split above the VMs and the agents (esc on a side's home too)"},
		{"ctrl-t", "switch between the VMs and the agents (each stays where you left it)"},
		{":create", "create a VM"}, {":ssh <vm>", "open a terminal on a VM"},
		{":claude [vm]", "run Claude Code on a VM (the project's box without one)"},
		{":provider [name]", "switch cloud provider (a list to pick from without a name)"},
		{":help", "this page"}, {":q", "quit (ctrl-c too)"},
		{"tab", "complete the command; again for the next (`:pro` -> `:projects`, `:providers`)"},
		{"/text", "filter the rows; esc clears"},
		{"j/k ↑/↓", "move; ctrl-f/ctrl-b page; g/G top/bottom"},
		{"shift+letter", "sort by that column (again: the other way)"},
		{"esc", "back to the previous page"}, {"R", "refresh now (the VMs also every " + tuiRefreshEvery.String() + ")"},
	}
	for _, g := range general {
		lines = append(lines, fmt.Sprintf("  %-18s %s", g[0], g[1]))
	}
	lines = append(lines, "", v.title, "")
	for _, h := range m.hotkeys(v) {
		lines = append(lines, fmt.Sprintf("  %-14s %s", h.key, h.label))
	}
	var sorts []string
	for _, col := range v.columns {
		if col.sort != 0 {
			sorts = append(sorts, fmt.Sprintf("shift-%c %s", col.sort+'a'-'A', col.title))
		}
	}
	if len(sorts) > 0 {
		lines = append(lines, "", "  sort:          "+strings.Join(sorts, ", "))
	}
	if v == reposView {
		lines = append(lines, "", "GitHub Repos",
			"  The repositories gh's account can reach (gh api user/repos), newest push first.",
			"  enter makes the row the active repo (● in the list, Repo: on the header, kept in ~/.onctl/tui-repo):",
			"  n on :runs and :backlog works on it, and :backlog lists its items. On the row's repo, whichever is active:",
			"  a, Claude on a box: `onctl claude --repo owner/name` on this provider, a box with the repo",
			"  cloned on a new onctl/... branch and you attached to Claude in herdr. It asks which box: n, a new one",
			"  (<name>-<word>-<word>-<id>, so two pieces of work never share a box; kept when Claude exits, for :vms",
			"  to pause or destroy), or r, the repo's own box, claude-<name>, which later a's come back to.",
			"  r, a run: asks for the task; Claude works on it alone, detached on a new box, to a pull request (:runs).",
			"  b, a backlog task: asks for the task and queues it; dispatch runs it to a pull request (:backlog).",
			"  The list is cached (~/.onctl/repos.json) and asked of GitHub again when an hour old, or with R.",
			"  With an active project (:projects) it lists the project's repositories; 0 shows every one.")
	}
	if v == projectsView {
		lines = append(lines, "", "Projects",
			"  The repositories named <name>-project gh's account can reach, each confirmed by its project.yaml.",
			"  enter makes the row the active project (● in the list, Project: on the header, kept in ~/.onctl/tui-project;",
			"  `onctl project use` sets the same): :repos lists its repositories. enter on the active one makes none active.",
			"  a, Claude on a box: `onctl claude --project`, all the project's repositories cloned and its notes there.",
			"  It asks which box: n, a new one, or r, the project's own, claude-<name>-project.",
			"  The list is cached (~/.onctl/projects.json) and looked for again when an hour old, or with R.")
	}
	if v == runsView {
		lines = append(lines, "", "Runs",
			"  The boxes running Claude, polled over ssh: CLAUDE is herdr's status (working, blocked, idle, done).",
			"  n asks for the task's description on the active repo (enter on :repos sets it): `onctl claude --repo` runs detached on a new box,",
			"  in herdr, with a GitHub token stored there (ONCTL_GITHUB_TOKEN, else asked), and Claude is asked",
			"  to open a pull request when it's done. Once this view has been opened the boxes are polled on every",
			"  refresh, and a desktop notification goes out when a Claude starts waiting for you.",
			"  enter attaches (herdr: ctrl-b q comes back); o opens the PR; P pushes and runs gh pr create --fill;",
			"  ctrl-d destroys the box. Off the boxes provider only the VMs onctl claude started a run on from this machine are polled (~/.onctl/agents.json).")
	}
	if v == vmsView {
		lines = append(lines, "", "VMs",
			"  s shell runs `onctl ssh <vm>`; a runs `onctl claude --box <vm>` (Claude Code on the VM, with this directory's project);",
			"  c runs `onctl create` in the foreground with what the form asks;",
			"  p is `onctl pause` (a snapshot, then the server is deleted, on Hetzner); r is `onctl resume`;",
			"  t is `onctl restart` (a reboot from the VM's own disk; fc only), and asks first;",
			"  ctrl-d is `onctl destroy`, and asks first.")
	}
	m.push(page{kind: pageText, title: "help", lines: lines})
}

// --- actions --------------------------------------------------------------

// describe pushes the page's VM (or the repos view's repository) as a
// describe page.
func (m tuiModel) describe() (tea.Model, tea.Cmd) {
	t := m.top()
	if t.kind == pageTable && t.view == reposView {
		if r := m.currentRow(); r != nil {
			if repo := m.repo(r.key); repo != nil {
				m.push(page{kind: pageText, title: repo.FullName, lines: describeRepo(*repo)})
			}
		}
		return m, nil
	}
	vm := m.currentVM()
	if vm == nil {
		return m, nil
	}
	if t.kind == pageText && t.vm == vm.Name && t.title == vm.Name {
		return m, nil // already there
	}
	name := vm.Name
	m.push(page{kind: pageText, title: name, vm: name, lines: describeVM(*vm),
		refresh: func(m *tuiModel) []string {
			if vm := m.vm(name); vm != nil {
				return describeVM(*vm)
			}
			return nil
		}})
	return m, nil
}

// showJSON pushes the page's VM as the provider returns it (or the
// repos view's repository as GitHub does).
func (m tuiModel) showJSON() (tea.Model, tea.Cmd) {
	if t := m.top(); t.kind == pageTable && t.view == reposView {
		if r := m.currentRow(); r != nil {
			if repo := m.repo(r.key); repo != nil {
				m.push(page{kind: pageText, title: repo.FullName + ".json", lines: jsonLines(*repo)})
			}
		}
		return m, nil
	}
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
		return tuiActionMsg{name: name, verb: verb, err: err, result: result}
	}
	return m, tea.Batch(run, m.say("%s %s…", presentTense(verb), name), m.spinIfBusy())
}

// askDestroy is destroy's confirmation, then the call it makes.
func (m tuiModel) askDestroy() (tea.Model, tea.Cmd) {
	vm := m.currentVM()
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

// markedVMs is the names of the marked VMs still listed, in list order.
func (m tuiModel) markedVMs() []string {
	var names []string
	for _, vm := range m.vms {
		if m.marked[vm.Name] {
			names = append(names, vm.Name)
		}
	}
	return names
}

// askDestroyMarked is destroy's confirmation for the marked VMs, then a
// destroy of each; one that's busy with something else is left alone.
func (m tuiModel) askDestroyMarked() (tea.Model, tea.Cmd) {
	names := m.markedVMs()
	snapshots := map[string]bool{}
	body := []string{fmt.Sprintf("This will permanently destroy these %d VMs and all their data:", len(names))}
	for _, name := range names {
		line := "  " + name
		if vm := m.vm(name); vm != nil && m.isSnapshot(vm) {
			snapshots[name] = true
			line += "  (paused: only a snapshot)"
		}
		body = append(body, line)
	}
	title := fmt.Sprintf("Destroy %d VMs?", len(names))
	switch len(snapshots) {
	case 0:
	case len(names):
		title = fmt.Sprintf("Delete %d snapshots?", len(names))
	default:
		title = fmt.Sprintf("Destroy %d VMs, %d of them snapshots?", len(names), len(snapshots))
	}
	if len(snapshots) > 0 {
		body = append(body, "A paused one is only a snapshot (and the public IP kept for it): deleted, it can never be resumed.")
	}
	m.ask(title, append(body, "This cannot be undone."),
		func(m tuiModel) (tea.Model, tea.Cmd) {
			m.marked = map[string]bool{}
			var cmds []tea.Cmd
			for _, name := range names {
				vm := m.vm(name)
				if vm == nil {
					continue
				}
				next, cmd := m.act(vm, "destroy", -1, destroyCall(m.c, name, snapshots[name]))
				m, cmds = next.(tuiModel), append(cmds, cmd)
			}
			return m, tea.Batch(cmds...)
		})
	return m, nil
}

// ssh hands the terminal to `onctl ssh <name>` -- a separate process,
// so its terminal handling (raw mode, its own stdin reader) can't
// interfere with this program's.
func (m tuiModel) ssh(name string) (tea.Model, tea.Cmd) {
	if vm := m.vm(name); vm != nil && vmStateRank(vm.Status) == 1 {
		return m, m.fail("%s is %s; press r to resume it first", name, vm.Status)
	}
	return m.runChild("ssh", name, tuiChildArgs("ssh", name))
}

// claude hands the terminal to `onctl claude`: on the VM named name
// (--box), or, with none, on the project's own box, created if need
// be. As on the command line, the project is the directory the tui
// was started in. A paused VM is resumed by onctl claude itself.
func (m tuiModel) claude(name string) (tea.Model, tea.Cmd) {
	if name == "" {
		dir, err := projectDir()
		if err != nil {
			return m, m.fail("claude: %v", err)
		}
		name = boxrun.BoxName(dir)
	}
	return m.runChild("claude", name, claudeArgs(name))
}

// claudeArgs is the `onctl claude` command line for the box named name.
func claudeArgs(name string) []string {
	return append(tuiChildArgs("claude", "--box", name), tuiAgentArgs()...)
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
	return m, tea.ExecProcess(c, func(err error) tea.Msg {
		return tuiChildDoneMsg{verb: verb, name: name, err: err, stderr: stderr.String()}
	})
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
