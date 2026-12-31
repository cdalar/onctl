package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	boxrun "github.com/cdalar/onctl/pkg/run"

	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"
)

// The repo pick: n on the Board asks which repository the task is on,
// in a list of the ones you have access to -- on GitHub the ones you own,
// collaborate on or reach through an organization, as `gh api user/repos`
// lists them for the account gh is logged in as here, newest push first.
// Enter picks; / filters the list, and enter in the filter picks at once.
// It is not a view of its own: there is no `:repos`,
// as with the provider pick. The list is cached in ~/.onctl/repos.json,
// since it hardly changes and a page of 100 repositories takes gh a few
// seconds: opening the pick shows the cache at once, asks GitHub again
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

// reposView is the repo pick: the forge's repositories (Settings' Repos
// from), GitHub's, newest push first, or the Azure DevOps collections'.
// One flat list.
var reposView = &tableView{
	name:      "repos",
	title:     "Repos",
	resource:  "repos",
	columns:   []string{"REPO", "PUSHED", "LANGUAGE", "VISIBILITY", "DESCRIPTION"},
	stateCol:  3,
	ownFilter: true,
	empty:     "No repositories: gh lists the ones its account can reach (gh auth login); for Azure DevOps', set Repos from and the collections in Settings (,).",
	hotkeys:   []hotkey{{"enter", "pick"}},
	rows: func(m *tuiModel) []tableRow {
		var rows []tableRow
		for _, r := range m.forgeRepos() {
			rows = append(rows, m.repoRow(r))
		}
		return filterRows(rows, m.filter.Value())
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

// repoRow is repo's row in the repo pick. A repository gh doesn't list -- on
// Azure DevOps, or out of reach -- is its name alone.
func (m *tuiModel) repoRow(repo string) tableRow {
	indent, key := "  ", repo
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

// repo finds name among the repositories listed, nil when it isn't there.
func (m *tuiModel) repo(name string) *ghRepo {
	for i := range m.repos {
		if m.repos[i].FullName == name {
			return &m.repos[i]
		}
	}
	return nil
}

// handleReposKey is the repo pick's own key: enter asks for the task on
// the repository under the cursor. ok is false for the keys every table
// has.
func (m tuiModel) handleReposKey(key string) (next tea.Model, cmd tea.Cmd, ok bool) {
	if key != "enter" {
		return m, nil, false
	}
	r := m.currentRow()
	if r == nil {
		return m, nil, true
	}
	if repoInPage != nil {
		next, cmd = repoInPage(m, r.key)
		return next, cmd, true
	}
	next, cmd = m.askBoardTask(r.key)
	return next, cmd, true
}

// repoInPage, when set, is what picking a repository does instead: the
// browser build (browserrepos_js.go), which can't run `onctl agent`,
// starts a local LLM session there.
var repoInPage func(m tuiModel, repo string) (tea.Model, tea.Cmd)

// repoLabel is how the Board and the repo pick name repo: owner/name on GitHub,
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
// line follow it), else the last line there is -- main's log line, less
// its timestamp -- else err itself.
func claudeFailure(stderr string, err error) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); strings.HasPrefix(l, "Error: ") {
			return strings.TrimPrefix(l, "Error: ")
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return withoutLogTime(l)
		}
	}
	return err.Error()
}

// listProjects is the forge's listing that has the Azure DevOps
// collections' repositories (project.go's cache, which onctl project ls
// shares): the cache at once, then looked for again in the background
// when it is an hour old, or always with force.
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
	forge := m.forge
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		msg := tuiListMsg{resource: "projects"}
		msg.projects, msg.err = refreshProjects(ctx, false, forge)
		return msg
	}
}

// gotProjects keeps c's Azure DevOps repositories for the repo pick.
func (m *tuiModel) gotProjects(c *projectCache) {
	m.azureRepos, m.projectsAt = c.AzureRepos, c.FetchedAt
	m.loaded["projects"] = true
}

// claudeChildFor runs `onctl <args>`, the agent of the Board's task item
// (what names it), on box: a child process, as ssh is. One that starts the
// agent and leaves it (--detach) never needs the terminal, so it runs
// behind the screen: "starting #N" turns in the header, and each line of
// its progress -- the box made, the repo cloned -- shows on the crumbs
// line as it comes. One that attaches is handed the terminal, its output
// going to the one the alternate screen gives back. The end of its stderr
// is kept either way, to say why it failed, since the tui's redraw hides
// what it printed.
func (m tuiModel) claudeChildFor(item int, what, box string, args []string) (tea.Model, tea.Cmd) {
	exe, err := os.Executable()
	if err != nil {
		return m, m.fail("finding onctl: %v", err)
	}
	cmd := exec.Command(exe, args...)
	tail := &tailBuffer{max: 4096}
	done := func(err error) tea.Msg {
		return tuiClaudeDoneMsg{repo: what, box: box, item: item, err: err, stderr: tail.String()}
	}
	if item != 0 && slices.Contains(args, "--detach") {
		cmd.Stderr = tail
		m.pending[what] = "start" // taskStartDone's tuiActionMsg takes it off
		delete(m.progress, what)  // an earlier start's last line isn't this one's
		return m, tea.Batch(childInBackground(cmd, what, done), m.spinIfBusy(), m.say("starting %s...", what))
	}
	cmd.Stderr = io.MultiWriter(os.Stderr, tail)
	cmd.Env = childEnv(os.Environ(), term.IsTerminal(int(os.Stderr.Fd())))
	return m, tea.ExecProcess(cmd, done)
}

// withoutLogTime is line less the date and time the log package starts
// it with (main logs the command's error), when it does.
func withoutLogTime(line string) string {
	const stamp = "2006/01/02 15:04:05 "
	if len(line) > len(stamp) {
		if _, err := time.Parse(stamp, line[:len(stamp)]); err == nil {
			return line[len(stamp):]
		}
	}
	return line
}
