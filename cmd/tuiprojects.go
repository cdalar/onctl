package cmd

import (
	"context"
	"fmt"
	"github.com/cdalar/onctl/pkg/backlog"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// `:projects`: the projects your GitHub account can reach (project.go),
// newest push first. enter makes one the active project (● in the list,
// Project: on the header, kept in ~/.onctl/tui-project): :repos then
// lists its repositories, 0 every one. a is Claude on a box on the whole
// project, `onctl claude --project`, as a on :repos is on one repository.

var projectsView = &tableView{
	name:     "projects",
	aliases:  []string{"project", "proj", "pj"},
	title:    "Projects",
	resource: "projects",
	columns:  []column{{"PROJECT", 'P'}, {"OWNER", 'O'}, {"REPOS", 0}, {"PUSHED", 'U'}, {"BACKLOG", 0}},
	stateCol: -1,
	empty:    "No projects: a project is a private repository named <name>-project, with a project.yaml (onctl claude --project owner/<name>-project --bootstrap --repo ...).",
	hotkeys:  []hotkey{{"enter", "make active"}, {"a", "claude on a box"}, {"r", "run"}, {"b", "backlog task"}, {"x", "stop/resume dispatch"}, {"d", "describe"}, {"y", "json"}, {"R", "refresh"}},
	rows: func(m *tuiModel) []tableRow {
		var rows []tableRow
		for _, p := range m.projects {
			name := "  " + projectShortName(m.projects, p.Repo)
			if strings.EqualFold(p.Repo, m.activeProject) {
				name = "● " + projectShortName(m.projects, p.Repo)
			}
			rows = append(rows, tableRow{
				key:      p.Repo,
				cells:    []string{name, p.Owner(), fmt.Sprint(len(p.Repos)), vmAge(p.PushedAt), m.projectDispatch(p.Repo)},
				sortKeys: []string{p.Name, p.Owner(), "", newestFirstKey(p.PushedAt), ""},
			})
		}
		return rows
	},
}

// listProjects is list("projects"): the cache at once, then GitHub in the
// background when it is an hour old, or always with force (R).
func (m *tuiModel) listProjects(force bool) tea.Cmd {
	if m.loading["projects"] {
		return nil
	}
	if c := readProjectCache(); c != nil && !m.loaded["projects"] {
		m.gotProjects(c)
	}
	if !force && !m.projectsAt.IsZero() && time.Since(m.projectsAt) < repoCacheMaxAge {
		return nil
	}
	m.loading["projects"] = true
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		msg := tuiListMsg{resource: "projects"}
		msg.projects, msg.err = loadProjects(ctx, true)
		return msg
	}
}

// projectDispatch is the BACKLOG cell: repo's tasks as last counted, and
// who dispatches them.
func (m *tuiModel) projectDispatch(repo string) string {
	if boxrun.IsAzureDevOps(repo) {
		return "none yet (Azure DevOps)"
	}
	if d := m.disps.of(repo); d != nil {
		state, _ := d.status()
		who := "starting"
		switch state {
		case dispatchHere:
			who = "dispatching here"
		case dispatchElsewhere:
			who = "dispatching elsewhere"
		case dispatchNeedsToken:
			who = "needs a token"
		case dispatchCant:
			who = "can't dispatch"
		}
		if s := tallyText(d.tally()); s != "" {
			return s + " · " + who
		}
		return who
	}
	switch {
	case m.disps == nil:
		return "-"
	case dispatchStopped(repo):
		return "stopped (x)"
	}
	return "not active here yet"
}

// tallyText is "3 open, 1 running, 1 needs you, 1 ready"; "" before a
// count.
func tallyText(t backlog.Tally) string {
	if !t.Known {
		return ""
	}
	s := fmt.Sprintf("%d open", t.Open)
	for _, c := range []struct {
		n    int
		what string
	}{{t.Running, "running"}, {t.NeedsYou, "need you"}, {t.Ready, "ready"}} {
		if c.n > 0 {
			s += fmt.Sprintf(", %d %s", c.n, c.what)
		}
	}
	return s
}

// askProjectTask is r and b on :projects: which of the project's
// repositories, when it has several, then the task -- a run (r) with the
// project's notes on its box, or a task (b) on the project's backlog.
func (m tuiModel) askProjectTask(repo string, backlogTask bool) (tea.Model, tea.Cmd) {
	p := m.project(repo)
	if p == nil {
		return m, nil
	}
	if boxrun.IsAzureDevOps(p.Repo) {
		return m, m.fail("%s is on Azure DevOps: a (a session) works there; runs and backlog tasks don't yet", p.Name)
	}
	ask := func(m tuiModel, code string) (tea.Model, tea.Cmd) {
		var next tea.Model
		var cmd tea.Cmd
		if backlogTask {
			next, cmd = m.askText(taskForBacklog, code, 0, "what should Claude do on "+code+"? (a task on "+p.Name+"'s backlog: dispatch runs it to a pull request)")
		} else {
			next, cmd = m.askText(taskForRun, code, 0, "what should Claude do on "+code+"? (with "+p.Name+"'s notes; it opens a pull request when done)")
		}
		nm := next.(tuiModel)
		nm.taskProject = p.Repo
		return nm, cmd
	}
	var code []string
	for _, r := range p.Repos {
		if !strings.Contains(r, "://") { // GitHub only, for now
			code = append(code, r)
		}
	}
	switch {
	case len(code) == 0:
		return m, m.fail("%s has no GitHub repositories in its project.yaml", p.Name)
	case len(code) == 1:
		return ask(m, code[0])
	}
	what := "a run"
	if backlogTask {
		what = "a backlog task"
	}
	body := []string{"Which of " + p.Name + "'s repositories is " + what + " on?", ""}
	var choices []tuiChoice
	for i, c := range code {
		if i == 9 {
			body = append(body, fmt.Sprintf("(and %d more: use :repos with %s active)", len(code)-9, p.Name))
			break
		}
		c := c
		key := fmt.Sprint(i + 1)
		body = append(body, key+"  "+c)
		choices = append(choices, tuiChoice{key: key, label: repoBoxPrefix(c), do: func(m tuiModel) (tea.Model, tea.Cmd) { return ask(m, c) }})
	}
	m.choose(strings.TrimPrefix(what, "a ")+" on "+p.Name, body, choices...)
	return m, nil
}

// toggleDispatch is x on :projects: stop dispatching repo here, remembered
// (boxes already running carry on), or start again.
func (m tuiModel) toggleDispatch(repo string) (tea.Model, tea.Cmd) {
	if boxrun.IsAzureDevOps(repo) {
		return m, m.fail("an Azure DevOps project has no backlog to dispatch yet")
	}
	if m.disps == nil {
		return m, m.fail("the backlog's runs go on boxes: dispatch runs only with the tui on boxes")
	}
	if d := m.disps.of(repo); d != nil {
		if err := setDispatchStopped(repo, true); err != nil {
			return m, m.fail("stopping %s's dispatch: %v", repo, err)
		}
		delete(m.disps, strings.ToLower(repo))
		if m.disp == d {
			m.disp = nil
		}
		name := projectShortName(m.projects, repo)
		return m, func() tea.Msg {
			d.stop(io.Discard)
			return tuiFlashMsg{text: "stopped dispatching " + name + " here; runs on boxes carry on (x resumes)"}
		}
	}
	if !dispatchStopped(repo) && !madeActive(repo) {
		return m, m.fail("%s was never made active here: enter makes it active, and dispatched", projectShortName(m.projects, repo))
	}
	if err := setDispatchStopped(repo, false); err != nil {
		return m, m.fail("resuming %s's dispatch: %v", repo, err)
	}
	m.disps.start(repo)
	if strings.EqualFold(repo, m.activeProject) {
		m.disp = m.disps.of(repo)
	}
	return m, m.say("dispatching %s here again", projectShortName(m.projects, repo))
}

// gotProjects shows c.
func (m *tuiModel) gotProjects(c *projectCache) {
	m.projects, m.projectsUnconfirmed, m.projectsAt = c.Projects, c.Unconfirmed, c.FetchedAt
	m.loaded["projects"] = true
}

// project finds repo among the projects listed, nil when it isn't there.
func (m *tuiModel) project(repo string) *foundProject {
	for i := range m.projects {
		if strings.EqualFold(m.projects[i].Repo, repo) {
			return &m.projects[i]
		}
	}
	return nil
}

// setActiveProject is enter on :projects: repo becomes the active project,
// or, already the active one, none does.
func (m tuiModel) setActiveProject(repo string) (tea.Model, tea.Cmd) {
	p := m.project(repo)
	if p == nil || strings.EqualFold(repo, m.activeProject) {
		if _, err := useProject(nil); err != nil {
			return m, m.fail("%v", err)
		}
		m.activeProject = ""
		m.switchBacklog()
		return m, m.say("no project is active: :repos lists every repository, :backlog is this machine's own")
	}
	cleared, err := useProject(p)
	if err != nil {
		return m, m.fail("%v", err)
	}
	m.activeProject, m.reposAll = p.Repo, false
	m.switchBacklog()
	if cleared {
		m.activeRepo = ""
		return m, m.say("%s is the active project; the active repo wasn't one of its repositories, so none is", p.Name)
	}
	return m, m.say("%s is the active project: :repos lists its repositories", p.Name)
}

// projectLabel is the header's Project line.
func (m tuiModel) projectLabel() string {
	if m.activeProject == "" {
		return "- (enter on :projects)"
	}
	return projectShortName(m.projects, m.activeProject)
}

// activeProjectEntry is the active project as listed; nil when there is
// none, or it hasn't been listed.
func (m *tuiModel) activeProjectEntry() *foundProject {
	if m.activeProject == "" {
		return nil
	}
	return m.project(m.activeProject)
}

// tuiProjectNotesMsg is which of a project's notes are out of date.
type tuiProjectNotesMsg struct {
	repo  string // lower case
	lines []string
}

// checkProjectNotes works out, from GitHub, which of p's notes can't be
// trusted as they are: no notes, or code under them changed since they
// were checked -- what a session on the project is told.
func checkProjectNotes(p foundProject) tea.Cmd {
	return func() tea.Msg {
		msg := tuiProjectNotesMsg{repo: strings.ToLower(p.Repo)}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		src, err := projectSourceFor(ctx, p.Repo, "")
		if err == nil {
			msg.lines, err = projectNotesLines(ctx, src, p)
		}
		if err != nil {
			msg.lines = []string{"Notes: can't tell which are out of date: " + err.Error()}
		}
		return msg
	}
}

// projectNotesLines is the Notes part of :projects' d page.
func projectNotesLines(ctx context.Context, src projectSource, p foundProject) ([]string, error) {
	// The repositories on the project's own forge: one elsewhere is
	// refused when a session starts.
	var code []string
	for _, r := range p.Repos {
		if boxrun.IsAzureDevOps(r) == boxrun.IsAzureDevOps(p.Repo) && (boxrun.IsAzureDevOps(r) || !strings.Contains(r, "://")) {
			code = append(code, r)
		}
	}
	ts, err := projectTargets(ctx, src, p.Repo, code, make([]string, len(code)))
	if err != nil {
		return nil, err
	}
	lines := []string{"Notes out of date (code under them changed since they were checked, or none yet):"}
	n := 0
	for _, t := range ts {
		if t.Project == nil {
			continue
		}
		if t.NoRepoNotes {
			lines = append(lines, "  "+t.Repo+": no repos/"+t.Project.Name+"/AGENTS.md")
			n++
		}
		for _, s := range t.Stale {
			lines = append(lines, "  "+t.Repo+", module "+s.Module+": "+s.Reason)
			n++
		}
	}
	if n == 0 {
		return []string{"Notes: all up to date with their code."}, nil
	}
	return append(lines, "a session on the project is told the same, and asked to check them."), nil
}

// describeProject is :projects' d page.
func describeProject(p foundProject, unconfirmed int) []string {
	kv := func(k, v string) string { return fmt.Sprintf("%-16s%s", k+":", v) }
	lines := []string{
		kv("Project", p.Name),
		kv("Repository", p.Repo),
		kv("URL", orDash(p.HTMLURL)),
		kv("Description", orDash(p.Description)),
		kv("Modules", fmt.Sprint(p.Modules)),
	}
	if !p.PushedAt.IsZero() {
		lines = append(lines, kv("Pushed", stamp(p.PushedAt)+" ("+vmAge(p.PushedAt)+" ago)"))
	}
	lines = append(lines, "", "Repositories (project.yaml):")
	for _, r := range p.Repos {
		lines = append(lines, "  "+r)
	}
	lines = append(lines, "",
		"a starts Claude on a box with all of them cloned and the notes there (`"+strings.Join(append([]string{"onctl"}, claudeProjectArgs(p.Repo, "")...), " ")+"`),",
		"asking which: a new box, or the project's own, "+projectBox(p.Repo)+".")
	if unconfirmed > 0 {
		lines = append(lines, "", plural(unconfirmed, "repository")+" named like a project aren't one (no project.yaml, or not readable): onctl project ls lists them.")
	}
	return lines
}

// claudeProjectArgs is the command line a on :projects runs, less the
// binary: `onctl claude --project`, on the box named box, or with "" the
// project's own.
func claudeProjectArgs(repo, box string) []string {
	args := []string{"claude", "--project", repo}
	if box != "" {
		args = append(args, "--box", box)
	}
	if boxrun.IsAzureDevOps(repo) {
		// Its PAT stays on this host: sandbox-proxy adds it.
		args = append(args, "--egress", "proxy")
	}
	return tuiChildArgs(args...)
}

// askProjectBox is a on :projects: which box Claude works on the project
// in -- a new one, or the project's own -- then claudeProject on it.
func (m tuiModel) askProjectBox(repo string) (tea.Model, tea.Cmd) {
	own := projectBox(repo)
	ownState := "not made yet: it is created"
	if vm := m.vm(own); vm != nil {
		ownState = vm.Status + ", with what was done on it"
	}
	m.choose("Claude on "+projectShortName(m.projects, repo), []string{
		"Which box should Claude work on the project in?",
		"",
		"n  a new box, " + repoBoxPrefix(repo) + "-<word>-<word>-<id>: nothing of earlier work on it",
		"r  the project's own box, " + own + " (" + ownState + ")",
	},
		tuiChoice{key: "n", label: "new box", do: func(m tuiModel) (tea.Model, tea.Cmd) {
			box, err := m.repoBoxName(repo)
			if err != nil {
				return m, m.fail("naming a box for %s: %v", repo, err)
			}
			return m.claudeChild(repo, box, claudeProjectArgs(repo, box))
		}},
		tuiChoice{key: "r", label: "project's box", do: func(m tuiModel) (tea.Model, tea.Cmd) {
			return m.claudeChild(repo, "", claudeProjectArgs(repo, ""))
		}},
	)
	return m, nil
}

// claudeChild hands the terminal to `onctl <args>` (claude on what), on
// box, "" for what's own; see claudeRepo.
func (m tuiModel) claudeChild(what, box string, args []string) (tea.Model, tea.Cmd) {
	exe, err := os.Executable()
	if err != nil {
		return m, m.fail("finding onctl: %v", err)
	}
	cmd := exec.Command(exe, args...)
	tail := &tailBuffer{max: 4096}
	cmd.Stderr = io.MultiWriter(os.Stderr, tail)
	return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
		return tuiClaudeDoneMsg{repo: what, box: box, err: err, stderr: tail.String()}
	})
}

// handleProjectsKey is :projects' own keys; ok is false for the ones
// every table has.
func (m tuiModel) handleProjectsKey(key string) (next tea.Model, cmd tea.Cmd, ok bool) {
	r := m.currentRow()
	switch key {
	case "enter":
		if r == nil {
			return m, nil, true
		}
		next, cmd = m.setActiveProject(r.key)
		return next, cmd, true
	case "a":
		if r == nil {
			return m, nil, true
		}
		next, cmd = m.askProjectBox(r.key)
		return next, cmd, true
	case "x":
		if r == nil {
			return m, nil, true
		}
		next, cmd = m.toggleDispatch(r.key)
		return next, cmd, true
	case "r", "b":
		if r == nil {
			return m, nil, true
		}
		next, cmd = m.askProjectTask(r.key, key == "b")
		return next, cmd, true
	case "d":
		if r == nil {
			return m, nil, true
		}
		p := m.project(r.key)
		if p == nil {
			return m, nil, true
		}
		key, unconfirmed := strings.ToLower(p.Repo), len(m.projectsUnconfirmed)
		describe := func(m *tuiModel) []string {
			notes, ok := m.projectNotes[key]
			if !ok {
				notes = []string{"Notes: checking which are out of date on GitHub…"}
			}
			return append(describeProject(*p, unconfirmed), append([]string{""}, notes...)...)
		}
		m.push(page{kind: pageText, title: p.Name, lines: describe(&m), refresh: describe})
		return m, checkProjectNotes(*p), true
	case "y":
		if r != nil {
			if p := m.project(r.key); p != nil {
				m.push(page{kind: pageText, title: p.Name + ".json", lines: jsonLines(*p)})
			}
		}
		return m, nil, true
	case "R", "ctrl+r", "f5":
		return m, tea.Batch(m.list("vms"), m.listProjects(true), m.spinIfBusy()), true
	}
	return m, nil, false
}
