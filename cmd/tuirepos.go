package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	boxrun "github.com/cdalar/onctl/pkg/run"

	tea "github.com/charmbracelet/bubbletea"
)

// `:repos`: the GitHub repositories you have access to -- the ones you
// own, collaborate on or reach through an organization, as `gh api
// user/repos` lists them for the account gh is logged in as here --
// newest push first. Enter on one runs `onctl agent --repo owner/name`
// on the tui's provider as a child process, the way `s` runs `onctl
// ssh`: a box with the repository cloned on a new branch and Claude
// attached (clauderepo.go). Which box is asked first: a new one --
// named <name>-<word>-<word>-<id> like a generated box (boxname.go)
// and passed as --box, so that two pieces of work on a repository
// never share a box; kept when Claude exits, for :vms to pause or
// destroy -- or the repository's own, claude-<name>, the one `onctl
// claude --repo` alone comes back to. The list is cached in ~/.onctl/repos.json,
// since it hardly changes and a page of 100 repositories takes gh a few
// seconds: opening the view shows the cache at once, asks GitHub again
// in the background only when the cache is older than repoCacheMaxAge,
// and R always asks. It is never listed on the periodic tick.

// ghRepo is what this keeps of a repository from the GitHub API.
type ghRepo struct {
	FullName      string    `json:"full_name"`
	Description   string    `json:"description"`
	Private       bool      `json:"private"`
	Fork          bool      `json:"fork"`
	Archived      bool      `json:"archived"`
	Language      string    `json:"language"`
	DefaultBranch string    `json:"default_branch"`
	PushedAt      time.Time `json:"pushed_at"`
	HTMLURL       string    `json:"html_url"`
	Permissions   struct {
		Push bool `json:"push"`
	} `json:"permissions"`
}

const (
	repoPageSize = 100
	repoMaxPages = 5 // the 500 most recently pushed repositories at most
)

// listGitHubRepos lists the repositories gh's account has access to,
// newest push first, up to repoMaxPages pages. A variable so tests
// stand in for gh.
var listGitHubRepos = func(ctx context.Context) ([]ghRepo, error) {
	var repos []ghRepo
	for page := 1; page <= repoMaxPages; page++ {
		out, err := ghAPI(ctx, fmt.Sprintf("user/repos?sort=pushed&direction=desc&per_page=%d&page=%d", repoPageSize, page))
		if err != nil {
			return nil, err
		}
		got, err := parseRepoPage(out)
		if err != nil {
			return nil, err
		}
		repos = append(repos, got...)
		if len(got) < repoPageSize {
			break
		}
	}
	return repos, nil
}

// repoCacheMaxAge is how old the cached list may be before opening the
// view asks GitHub again (in the background, the cache shown meanwhile).
const repoCacheMaxAge = time.Hour

// repoCache is ~/.onctl/repos.json.
type repoCache struct {
	FetchedAt time.Time `json:"fetched_at"`
	Repos     []ghRepo  `json:"repos"`
}

// repoCachePath is where the list is cached. A variable for tests.
var repoCachePath = func() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".onctl", "repos.json"), nil
}

// readRepoCache is the cached list and when it was fetched; nil when
// there is none (or it can't be read -- then GitHub is asked).
func readRepoCache() *repoCache {
	p, err := repoCachePath()
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var c repoCache
	if err := json.Unmarshal(data, &c); err != nil || c.FetchedAt.IsZero() {
		return nil
	}
	return &c
}

// writeRepoCache saves the list just fetched. A failure only means the
// next open asks GitHub again, so it isn't reported.
func writeRepoCache(repos []ghRepo) {
	p, err := repoCachePath()
	if err != nil {
		return
	}
	data, err := json.Marshal(repoCache{FetchedAt: time.Now(), Repos: repos})
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	_ = os.WriteFile(p, data, 0o600)
}

// listRepos is list("repos"): the cache first, shown at once when
// there is one, then GitHub in the background if the cache is stale or
// missing -- or always, with force (the R key). What GitHub answers
// replaces the cache. On Azure DevOps (Repos from) it is the projects'
// listing, which has the collections' repositories.
func (m *tuiModel) listRepos(force bool) tea.Cmd {
	if m.forge == forgeAzure { // GitHub isn't asked: the projects' listing has Azure DevOps'
		return m.listProjects(force)
	}
	if m.loading["repos"] {
		return nil
	}
	if c := readRepoCache(); c != nil && !m.loaded["repos"] {
		m.repos = c.Repos
		m.loaded["repos"] = true
		m.reposAt = c.FetchedAt
	}
	if !force && !m.reposAt.IsZero() && time.Since(m.reposAt) < repoCacheMaxAge {
		return nil
	}
	m.loading["repos"] = true
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		msg := tuiListMsg{resource: "repos"}
		msg.repos, msg.err = listGitHubRepos(ctx)
		if msg.err == nil {
			writeRepoCache(msg.repos)
		}
		return msg
	}
}

// parseRepoPage reads one page of `gh api user/repos`.
func parseRepoPage(out []byte) ([]ghRepo, error) {
	var repos []ghRepo
	if err := json.Unmarshal(out, &repos); err != nil {
		return nil, fmt.Errorf("reading gh's answer: %w", err)
	}
	return repos, nil
}

// ghAPI runs `gh api <path>` and returns its output, with gh's own
// reason when it fails: not installed, not logged in, GitHub's error.
func ghAPI(ctx context.Context, path string) ([]byte, error) {
	var stderr strings.Builder
	c := exec.CommandContext(ctx, "gh", "api", path)
	c.Stderr = &stderr
	out, err := c.Output()
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return nil, errors.New("gh isn't installed")
	case ctx.Err() != nil:
		return nil, errors.New("GitHub didn't answer in time")
	case err != nil:
		if line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n"); line != "" {
			return nil, errors.New(line)
		}
		return nil, err
	}
	return out, nil
}

// :repos is the repositories with the projects as their groups: a
// project's row heads its repositories (→ opens it, ← closes it; only
// the active project is open at the start), and the repositories in no
// project come last, newest push first. Only those on the forge Settings'
// Repos from names: GitHub's, or the Azure DevOps collections'. The <name>-project repository
// is its heading, not a row of its own. With no projects it is a flat
// list. / looks inside closed groups too, opening the ones it matches.
var reposView = &tableView{
	name:      "repos",
	title:     "Repos",
	resource:  "repos",
	columns:   []string{"REPO", "PUSHED", "LANGUAGE", "VISIBILITY", "DESCRIPTION"},
	stateCol:  3,
	ownFilter: true,
	empty:     "No repositories: gh lists the ones its account can reach (gh auth login); for Azure DevOps', set Repos from and the collections in Settings (,).",
	hotkeys:   []hotkey{{"enter", "details"}, {"n", "new"}, {"a", "agent"}, {"u", "use"}, {"+", "add to project"}, {"y", "json"}},
	rows: func(m *tuiModel) []tableRow {
		filter := m.filter.Value()
		grouped := map[string]bool{}
		var rows []tableRow
		for _, p := range m.projects {
			if !m.onForge(p.Repo) {
				continue
			}
			grouped[strings.ToLower(p.Repo)] = true
			var repos []tableRow
			for _, r := range p.Repos {
				grouped[strings.ToLower(r)] = true
				repos = append(repos, m.repoRow(r, p.Repo))
			}
			head := m.projectRow(p)
			open := m.groupOpen(p.Repo)
			if strings.TrimSpace(filter) != "" {
				matched := filterRows(repos, filter)
				if len(matched) > 0 {
					open, repos = true, matched
				} else if len(filterRows([]tableRow{head}, filter)) == 0 {
					continue
				}
			}
			if open {
				head.cells[0] = "▾" + head.cells[0][len("▸"):]
			}
			rows = append(rows, head)
			if open {
				rows = append(rows, repos...)
			}
		}
		var loose []tableRow
		for _, r := range m.forgeRepos() {
			if !grouped[strings.ToLower(r)] {
				loose = append(loose, m.repoRow(r, ""))
			}
		}
		return append(rows, filterRows(loose, filter)...)
	},
}

// forgeRepos is the forge's repositories (Settings' Repos from): gh's,
// newest push first, or the Azure DevOps collections'.
func (m *tuiModel) forgeRepos() []string {
	if m.forge == forgeAzure {
		return m.azureRepos
	}
	var out []string
	for _, r := range m.repos {
		out = append(out, r.FullName)
	}
	return out
}

// A :repos row's key says what it is: a project's heading
// (projectRowPrefix + the project's repository), a repository in a
// project (project + "|" + repository), or one in none (the repository).
const projectRowPrefix = "project:"

// repoRowParts reads a :repos row key: the repository ("" on a heading)
// and the project it is under ("" for none).
func repoRowParts(key string) (repo, project string) {
	if p, ok := strings.CutPrefix(key, projectRowPrefix); ok {
		return "", p
	}
	if p, r, ok := strings.Cut(key, "|"); ok {
		return r, p
	}
	return key, ""
}

// projectRow is p's heading in :repos.
func (m *tuiModel) projectRow(p foundProject) tableRow {
	mark := "  "
	if strings.EqualFold(p.Repo, m.activeProject) {
		mark = "● "
	}
	what := plural(len(p.Repos), "repo")
	// What of the project is on the Board, once the Board has been listed.
	if t := m.boardTally(p.Repos); len(p.Repos) > 0 && t != "" {
		what += "; " + t
	}
	name := fmt.Sprintf("▸ %s%s (%s)", mark, projectShortName(m.projects, p.Repo), what)
	return tableRow{key: projectRowPrefix + p.Repo, state: "project",
		cells: []string{name, vmAge(p.PushedAt), "", "project", p.Description}}
}

// repoRow is repo's row in :repos, under project ("" for none). A
// repository gh doesn't list -- on Azure DevOps, or out of reach -- is
// its name alone.
func (m *tuiModel) repoRow(repo, project string) tableRow {
	indent, key := "  ", repo
	if project != "" {
		indent, key = "      ", project+"|"+repo
	}
	r := m.repo(repo)
	if r == nil {
		return tableRow{key: key, cells: []string{indent + repoLabel(repo), "", "", "", ""}}
	}
	state := repoVisibility(*r)
	if r.Archived {
		state = "archived"
	}
	return tableRow{key: key, state: state,
		cells: []string{indent + r.FullName, vmAge(r.PushedAt), orDash(r.Language), repoKind(*r), r.Description}}
}

// groupOpen reports whether project's group is open in :repos: as → or
// ← left it, else only the active project's.
func (m *tuiModel) groupOpen(project string) bool {
	if open, ok := m.groupsOpen[strings.ToLower(project)]; ok {
		return open
	}
	return strings.EqualFold(project, m.activeProject)
}

func repoVisibility(r ghRepo) string {
	if r.Private {
		return "private"
	}
	return "public"
}

// repoKind is the VISIBILITY cell: "private", "public fork",
// "archived private".
func repoKind(r ghRepo) string {
	var parts []string
	if r.Archived {
		parts = append(parts, "archived")
	}
	parts = append(parts, repoVisibility(r))
	if r.Fork {
		parts = append(parts, "fork")
	}
	return strings.Join(parts, " ")
}

// describeRepo is a repository's details page in :repos.
func describeRepo(r ghRepo) []string {
	kv := func(k, v string) string { return fmt.Sprintf("%-16s%s", k+":", v) }
	push := "no"
	if r.Permissions.Push {
		push = "yes"
	}
	lines := []string{
		kv("Repo", r.FullName),
		kv("URL", orDash(r.HTMLURL)),
		kv("Description", orDash(r.Description)),
		kv("Visibility", repoKind(r)),
		kv("Default Branch", orDash(r.DefaultBranch)),
		kv("Language", orDash(r.Language)),
		kv("Push Access", push),
	}
	if !r.PushedAt.IsZero() {
		lines = append(lines, kv("Pushed", stamp(r.PushedAt)+" ("+vmAge(r.PushedAt)+" ago)"))
	}
	lines = append(lines, "",
		"a starts the agent on a box with it cloned (`"+strings.Join(append([]string{"onctl"}, claudeRepoArgs(r.FullName, "")...), " ")+"`),",
		"asking which: a new box, "+repoBoxPrefix(r.FullName)+"-<word>-<word>-<id> (--box), or the repo's own, "+boxrun.BoxName(boxrun.RepoDir(r.FullName))+".")
	if r.Private {
		lines = append(lines, "A private repository needs a token on the box: `onctl agent --repo "+r.FullName+" --github store`.")
	}
	if !r.Permissions.Push {
		lines = append(lines, "Without push access Claude can't push its branch or open a pull request there.")
	}
	return lines
}

// repo finds name among the repositories listed, nil when it isn't there.
func (m *tuiModel) repo(name string) *ghRepo {
	for i := range m.repos {
		if m.repos[i].FullName == name {
			return &m.repos[i]
		}
	}
	return nil
}

// claudeRepoArgs is the command line a runs for repo, less the
// binary: `onctl agent --repo` on the tui's provider, with --box when
// box names one (else the repo's own box, claude-<name>).
func claudeRepoArgs(repo, box string) []string {
	args := []string{"agent", "--repo", repo}
	if box != "" {
		args = append(args, "--box", box)
	}
	return tuiChildArgs(args...)
}

// askRepoBox is a on a repository: which box Claude works on it
// in -- a new one, or the repository's own -- then claudeRepo on it.
func (m tuiModel) askRepoBox(repo string) (tea.Model, tea.Cmd) {
	own := boxrun.BoxName(boxrun.RepoDir(repo))
	ownState := "not made yet: it is created"
	if vm := m.vm(own); vm != nil {
		ownState = vm.Status + ", with what was done on it"
	}
	m.choose("Claude on "+repo, []string{
		"Which box should Claude work on it in?",
		"",
		"n  a new box, " + repoBoxPrefix(repo) + "-<word>-<word>-<id>: nothing of earlier work on it",
		"r  the repo's own box, " + own + " (" + ownState + ")",
	},
		tuiChoice{key: "n", label: "new box", do: func(m tuiModel) (tea.Model, tea.Cmd) {
			box, err := m.repoBoxName(repo)
			if err != nil {
				return m, m.fail("naming a box for %s: %v", repo, err)
			}
			return m.claudeRepo(repo, box)
		}},
		tuiChoice{key: "r", label: "repo's box", do: func(m tuiModel) (tea.Model, tea.Cmd) {
			return m.claudeRepo(repo, "")
		}},
	)
	return m, nil
}

// newOnRepo is n on the Board: ask on a repository -- one of
// the active project's, asking which when it has several, or with none
// active the one picked on :repos (enter there).
func (m tuiModel) newOnRepo(what string, ask func(m tuiModel, repo string) (tea.Model, tea.Cmd)) (tea.Model, tea.Cmd) {
	if p := m.project(m.activeProject); p != nil {
		return m.askProjectRepo(*p, what, ask)
	}
	m.push(page{kind: pageTable, view: reposView})
	m.pickRepo = ask
	return m, tea.Batch(m.list("repos"), m.spinIfBusy(), m.say("which repo is %s on? enter picks it, esc cancels", what))
}

// askBacklogTask asks for a backlog task on repo.
func (m tuiModel) askBacklogTask(repo string) (tea.Model, tea.Cmd) {
	return m.askText(taskForBacklog, repo, 0, "what should Claude do on "+repo+"? (a backlog task)")
}

// handleReposKey is :repos' own keys, the same however it was opened.
// On a project's heading they are the project's: enter its details, n a
// task on its backlog, a the agent on all of its repositories, u makes
// it the active project. On a repository: enter its details (or, when
// n on :runs or :backlog sent you here, picks it), n a task on it, a
// the agent on it, u its project active, + adds it to a project. → and ← open and close a
// group. ok is false for the keys every table has.
func (m tuiModel) handleReposKey(key string) (next tea.Model, cmd tea.Cmd, ok bool) {
	r := m.currentRow()
	if r == nil {
		switch key {
		case "enter", "a", "n", "u", "+", "y", "right", "left", "l", "h":
			return m, nil, true
		}
		return m, nil, false
	}
	repo, project := repoRowParts(r.key)
	if repoInPage != nil && repo != "" && (key == "enter" || key == "a") {
		next, cmd = repoInPage(m, repo)
		return next, cmd, true
	}
	switch key {
	case "right", "l", "left", "h":
		if project == "" {
			return m, nil, true
		}
		open := key == "right" || key == "l"
		m.groupsOpen[strings.ToLower(project)] = open
		if !open {
			m.top().selected = projectRowPrefix + project
		}
		return m, nil, true
	case "u":
		if project == "" {
			return m, m.fail("u makes a project active; %s is in none", repo), true
		}
		next, cmd = m.setActiveProject(project)
		return next, cmd, true
	}
	if repo == "" {
		if key == "+" {
			return m, m.fail("+ adds a repository to a project: press it on a repository's row"), true
		}
		next, cmd, ok = m.handleProjectKey(key, project)
		return next, cmd, ok
	}
	switch key {
	case "enter":
		if pick := m.pickRepo; pick != nil {
			if boxrun.IsAzureDevOps(repo) {
				return m, m.fail("%s is on Azure DevOps: a (a session) works there; backlog tasks don't yet", repo), true
			}
			m.pickRepo = nil
			next, cmd = pick(m, repo)
			return next, cmd, true
		}
		return m, m.describeRepoRow(repo), true
	case "a":
		next, cmd = m.askRepoBox(repo)
		return next, cmd, true
	case "+":
		next, cmd = m.askAddToProject(repo)
		return next, cmd, true
	case "n":
		if strings.Contains(repo, "://") {
			return m, m.fail("%s is on Azure DevOps: a (a session) works there; backlog tasks don't yet", repo), true
		}
		next, cmd = m.askBacklogTask(repo)
		if project != "" {
			nm := next.(tuiModel)
			nm.taskProject = project
			next = nm
		}
		return next, cmd, true
	case "y":
		if gr := m.repo(repo); gr != nil {
			m.push(page{kind: pageText, title: gr.FullName + ".json", lines: jsonLines(*gr)})
		}
		return m, nil, true
	}
	return m, nil, false
}

// describeRepoRow pushes repo's details page, when gh listed it.
func (m *tuiModel) describeRepoRow(repo string) tea.Cmd {
	if gr := m.repo(repo); gr != nil {
		m.push(page{kind: pageText, title: gr.FullName, lines: describeRepo(*gr)})
		return nil
	}
	if boxrun.IsAzureDevOps(repo) {
		m.push(page{kind: pageText, title: repo, lines: []string{"Repo:           " + repo, "",
			"a starts the agent on a box with it cloned (`" + strings.Join(append([]string{"onctl"}, claudeRepoArgs(repo, "")...), " ") + "`),",
			"asking which: a new box, " + repoBoxPrefix(repo) + "-<word>-<word>-<id> (--box), or the repo's own, " + boxrun.BoxName(boxrun.RepoDir(repo)) + ".",
			"It needs no project. Backlog tasks don't work on Azure DevOps yet."}})
		return nil
	}
	m.push(page{kind: pageText, title: repo, lines: []string{"Repo:           " + repo, "", "Not in gh's list: on another forge, or out of this account's reach."}})
	return nil
}

// repoInPage, when set, is enter and a on a repository in :repos
// instead: the browser build (browserrepos_js.go), which can't run
// `onctl agent`, starts a local LLM session there.
var repoInPage func(m tuiModel, repo string) (tea.Model, tea.Cmd)

// repoLabel is how Repos and the Board name repo: owner/name on GitHub,
// project/name on Azure DevOps -- its URL, the server and collection
// included, is the row's key and in the commands, not on the screen.
func repoLabel(repo string) string {
	if !boxrun.IsAzureDevOps(repo) {
		return repo
	}
	base, name, ok := strings.Cut(repo, "/_git/")
	if !ok {
		return repo
	}
	project := base[strings.LastIndex(base, "/")+1:]
	label := project + "/" + name
	if l, err := url.PathUnescape(label); err == nil {
		label = l
	}
	return label
}

// repoBoxPrefix is the first part of a box name for repo: its name,
// as a name part.
func repoBoxPrefix(repo string) string {
	// owner/name, or an Azure DevOps repository's URL, ending in /_git/name.
	return nameSlug(repo[strings.LastIndex(repo, "/")+1:])
}

// repoBoxName is a name for a new box for repo, none of the VMs the
// tui lists: <name>-<word>-<word>-<id>, as generateName makes them.
func (m *tuiModel) repoBoxName(repo string) (string, error) {
	taken := make(map[string]bool, len(m.vms))
	for _, vm := range m.vms {
		taken[vm.Name] = true
	}
	n, err := generateName(repoBoxPrefix(repo), "", func(s string) bool { return taken[s] })
	if err != nil {
		return "", err
	}
	return n.box(), nil
}

// claudeRepo hands the terminal to `onctl agent --repo <repo>`, on
// the box named box or, with "", the repo's own (a child process, as
// ssh is: its output -- the progress lines, then Claude itself over
// ssh -- goes to the terminal the alternate screen gives back). The
// end of its stderr is kept too, to say why it failed, since the tui's
// redraw hides what it printed.
func (m tuiModel) claudeRepo(repo, box string) (tea.Model, tea.Cmd) {
	return m.claudeChild(repo, box, claudeRepoArgs(repo, box))
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// claudeFailure is why `onctl agent` failed, from its stderr: the
// "Error: ..." line cobra wrote (the last one; usage and main's log
// line follow it), else the last line there is, else err itself.
func claudeFailure(stderr string, err error) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); strings.HasPrefix(l, "Error: ") {
			return strings.TrimPrefix(l, "Error: ")
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return err.Error()
}
