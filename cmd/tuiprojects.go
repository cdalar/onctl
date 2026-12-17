package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	boxrun "github.com/cdalar/onctl/pkg/run"

	tea "github.com/charmbracelet/bubbletea"
)

// The projects your GitHub account can reach (project.go) are :repos'
// groups (tuirepos.go). u makes one the active project (● on its row,
// Project: on the header, kept in ~/.onctl/tui-project): the Board is
// then its tasks, and n there asks which of its repositories. a is the agent on a box on the whole project, `onctl
// agent --project`, as a on a repository is on that one.

// listProjects is the projects for :repos: the cache at once, then looked
// for again in the background when it is an hour old, or always with
// force -- in gh's listing as cached, so :repos lists the repositories
// first (listRepos) and the projects follow, not each asking gh.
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
		msg.projects, msg.err = refreshProjects(ctx, false)
		return msg
	}
}

// askProjectTask is n on a project's heading: which of its
// repositories, when it has several, then the task, on its backlog.
func (m tuiModel) askProjectTask(repo string) (tea.Model, tea.Cmd) {
	p := m.project(repo)
	if p == nil {
		return m, nil
	}
	if boxrun.IsAzureDevOps(p.Repo) {
		return m, m.fail("%s is on Azure DevOps: a (a session) works there; backlog tasks don't yet", p.Name)
	}
	return m.askProjectRepo(*p, "the task", func(m tuiModel, code string) (tea.Model, tea.Cmd) {
		next, cmd := m.askText(taskForBacklog, code, 0, "what should Claude do on "+code+"? (a task on "+p.Name+"'s backlog)")
		nm := next.(tuiModel)
		nm.taskProject = p.Repo
		return nm, cmd
	})
}

// askProjectRepo asks which of p's GitHub repositories what is on, when
// it has several, then ask on it.
func (m tuiModel) askProjectRepo(p foundProject, what string, ask func(m tuiModel, repo string) (tea.Model, tea.Cmd)) (tea.Model, tea.Cmd) {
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
	body := []string{"Which of " + p.Name + "'s repositories is " + what + " on?", ""}
	var choices []tuiChoice
	for i, c := range code {
		if i == 9 {
			body = append(body, fmt.Sprintf("(and %d more: n on the repo in :repos)", len(code)-9))
			break
		}
		c := c
		key := fmt.Sprint(i + 1)
		body = append(body, key+"  "+c)
		choices = append(choices, tuiChoice{key: key, label: repoBoxPrefix(c), do: func(m tuiModel) (tea.Model, tea.Cmd) { return ask(m, c) }})
	}
	m.choose(what+" on "+p.Name, body, choices...)
	return m, nil
}

// gotProjects shows c.
func (m *tuiModel) gotProjects(c *projectCache) {
	m.projects, m.projectsUnconfirmed, m.projectsAt = c.Projects, c.Unconfirmed, c.FetchedAt
	m.azureRepos = c.AzureRepos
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

// setActiveProject is u on :repos: repo becomes the active project, its
// group opened, or, already the active one, none does.
func (m tuiModel) setActiveProject(repo string) (tea.Model, tea.Cmd) {
	p := m.project(repo)
	if p == nil || strings.EqualFold(repo, m.activeProject) {
		if err := useProject(nil); err != nil {
			return m, m.fail("%v", err)
		}
		m.activeProject = ""
		m.switchBacklog()
		return m, m.say("no project is active: :backlog is this machine's own")
	}
	if err := useProject(p); err != nil {
		return m, m.fail("%v", err)
	}
	m.activeProject = p.Repo
	m.groupsOpen[strings.ToLower(p.Repo)] = true
	m.switchBacklog()
	return m, m.say("%s is the active project", p.Name)
}

// projectLabel is the header's Project line.
func (m tuiModel) projectLabel() string {
	if m.activeProject == "" {
		return "- (u on :repos)"
	}
	return projectShortName(m.projects, m.activeProject)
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

// projectNotesLines is the Notes part of a project's details page.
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

// describeProject is a project's details page (enter on its heading).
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

// claudeProjectArgs is the command line a on a project runs, less the
// binary: `onctl agent --project`, on the box named box, or with "" the
// project's own.
func claudeProjectArgs(repo, box string) []string {
	args := []string{"agent", "--project", repo}
	if box != "" {
		args = append(args, "--box", box)
	}
	return tuiChildArgs(azureEgress(args, repo)...)
}

// azureEgress is args, with --egress proxy for an Azure DevOps repo on
// fc, where its PAT can stay on this host: sandbox-proxy adds it.
// Elsewhere this terminal's login goes on the box (azureDevOpsOnBox).
func azureEgress(args []string, repo string) []string {
	if boxrun.IsAzureDevOps(repo) && cloudProvider == "fc" {
		return append(args, "--egress", egressProxy)
	}
	return args
}

// askProjectBox is a on a project: which box Claude works on the project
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
	return m.claudeChildFor(0, what, box, args)
}

// claudeChildFor is claudeChild for a run of the Board's task item.
func (m tuiModel) claudeChildFor(item int, what, box string, args []string) (tea.Model, tea.Cmd) {
	exe, err := os.Executable()
	if err != nil {
		return m, m.fail("finding onctl: %v", err)
	}
	cmd := exec.Command(exe, args...)
	tail := &tailBuffer{max: 4096}
	cmd.Stderr = io.MultiWriter(os.Stderr, tail)
	return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
		return tuiClaudeDoneMsg{repo: what, box: box, item: item, err: err, stderr: tail.String()}
	})
}

// backgroundChild runs `onctl <args>` without the terminal: the tui stays
// on screen, and its end, reported once done is closed, says said or why
// it failed (the Board then ends the task's run, as for a). Its stdin is
// no terminal, so it can't ask for anything: what it needs is given.
func (m tuiModel) backgroundChild(done <-chan struct{}, item int, what, box string, args []string, said string, log io.Writer) tea.Cmd {
	return func() tea.Msg {
		cmd, err := backgroundOnctl(args)
		if err == nil {
			tail := &tailBuffer{max: 4096}
			out := io.MultiWriter(tail, log)
			cmd.Stdout, cmd.Stderr = out, out
			err = cmd.Run()
			if done != nil {
				<-done
			}
			return tuiClaudeDoneMsg{repo: what, box: box, item: item, err: err, stderr: tail.String(), said: said}
		}
		return tuiClaudeDoneMsg{repo: what, box: box, item: item, err: fmt.Errorf("finding onctl: %w", err)}
	}
}

// backgroundOnctl is backgroundChild's command: this onctl with args. A
// variable so tests run something else.
var backgroundOnctl = func(args []string) (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return exec.Command(exe, args...), nil
}

// handleProjectKey is :repos' keys on project's heading; ok is false
// for the ones every table has.
func (m tuiModel) handleProjectKey(key, project string) (next tea.Model, cmd tea.Cmd, ok bool) {
	p := m.project(project)
	if p == nil {
		return m, nil, false
	}
	switch key {
	case "a":
		next, cmd = m.askProjectBox(p.Repo)
		return next, cmd, true
	case "n":
		next, cmd = m.askProjectTask(p.Repo)
		return next, cmd, true
	case "enter":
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
		m.push(page{kind: pageText, title: p.Name + ".json", lines: jsonLines(*p)})
		return m, nil, true
	}
	return m, nil, false
}

// askAddToProject is + on a repository: which project to add it to (one
// on GitHub that doesn't list it yet), then addToProject.
func (m tuiModel) askAddToProject(repo string) (tea.Model, tea.Cmd) {
	if runtime.GOOS == "js" {
		return m, m.fail("adding %s to a project needs onctl on your computer", repo)
	}
	if boxrun.IsAzureDevOps(repo) {
		return m, m.fail("%s is on Azure DevOps: + adds GitHub repositories to projects", repo)
	}
	var fits []foundProject
	for _, p := range m.projects {
		if boxrun.IsAzureDevOps(p.Repo) || slices.ContainsFunc(p.Repos, func(r string) bool { return strings.EqualFold(r, repo) }) {
			continue
		}
		fits = append(fits, p)
	}
	switch {
	case len(m.projects) == 0:
		return m, m.fail("no projects yet: onctl project init <name> --repo %s starts one", repo)
	case len(fits) == 0:
		return m, m.fail("every project lists %s already", repo)
	}
	body := []string{
		"An agent reads " + repo + "'s code on a box and opens a pull request on",
		"the project's repository: its entry in project.yaml, with its modules,",
		"and its notes. Merge that, and it is in the project.",
		"",
	}
	var choices []tuiChoice
	for i, p := range fits {
		if i == 9 {
			body = append(body, "", "More: onctl agent --project <owner>/<name>-project --bootstrap --repo "+repo)
			break
		}
		key, project := strconv.Itoa(i+1), p.Repo
		body = append(body, key+"  "+p.Name+" ("+p.Repo+")")
		choices = append(choices, tuiChoice{key: key, label: p.Name, do: func(m tuiModel) (tea.Model, tea.Cmd) {
			return m.addToProject(project, repo)
		}})
	}
	m.choose("Add "+repo+" to a project", body, choices...)
	return m, nil
}

// addToProjectArgs is the command line + runs, less the binary.
func addToProjectArgs(project, repo string) []string {
	return append(tuiChildArgs("agent", "--project", project, "--bootstrap", "--repo", repo), tuiAgentArgs()...)
}

// addToProject starts `onctl agent --project project --bootstrap --repo
// repo`: a run on a box of its own that adds repo to project's
// project.yaml, with its modules and notes, in a pull request.
func (m tuiModel) addToProject(project, repo string) (tea.Model, tea.Cmd) {
	exe, err := os.Executable()
	if err != nil {
		return m, m.fail("finding onctl: %v", err)
	}
	cmd := exec.Command(exe, addToProjectArgs(project, repo)...)
	tail := &tailBuffer{max: 4096}
	cmd.Stderr = io.MultiWriter(os.Stderr, tail)
	said := fmt.Sprintf("adding %s to %s: the run opens a pull request on %s", repo, projectShortName(m.projects, project), project)
	return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
		return tuiClaudeDoneMsg{repo: repo, err: err, stderr: tail.String(), said: said}
	})
}
