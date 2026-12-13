package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// `:repos`: the GitHub repositories you have access to -- the ones you
// own, collaborate on or reach through an organization, as `gh api
// user/repos` lists them for the account gh is logged in as here --
// newest push first. Enter on one runs `onctl claude --repo owner/name`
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
// replaces the cache.
func (m *tuiModel) listRepos(force bool) tea.Cmd {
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

var reposView = &tableView{
	name:     "repos",
	aliases:  []string{"repo", "repositories", "github", "gh"},
	title:    "GitHub Repos",
	resource: "repos",
	columns:  []column{{"REPO", 'R'}, {"PUSHED", 'P'}, {"LANGUAGE", 'L'}, {"VISIBILITY", 'V'}, {"DESCRIPTION", 'D'}},
	stateCol: 3,
	empty:    "No repositories: gh lists the ones its account can reach (gh auth login).",
	hotkeys:  []hotkey{{"enter", "make active"}, {"a", "claude on a box"}, {"r", "run"}, {"b", "backlog task"}, {"d", "describe"}, {"y", "json"}, {"R", "refresh"}},
	rows: func(m *tuiModel) []tableRow {
		var rows []tableRow
		for _, r := range m.repos {
			state := repoVisibility(r)
			if r.Archived {
				state = "archived"
			}
			name := "  " + r.FullName
			if r.FullName == m.activeRepo {
				name = "● " + r.FullName
			}
			rows = append(rows, tableRow{
				key:   r.FullName,
				state: state,
				cells: []string{name, vmAge(r.PushedAt), orDash(r.Language), repoKind(r), r.Description},
				// Newest push first when sorted ascending by PUSHED, like the view's own order.
				sortKeys: []string{r.FullName, newestFirstKey(r.PushedAt), "", "", ""},
			})
		}
		return rows
	},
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

// describeRepo is the repos view's `d` page.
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
		"enter starts Claude on a box with it cloned (`"+strings.Join(append([]string{"onctl"}, claudeRepoArgs(r.FullName, "")...), " ")+"`),",
		"asking which: a new box, "+repoBoxPrefix(r.FullName)+"-<word>-<word>-<id> (--box), or the repo's own, "+boxrun.BoxName(boxrun.RepoDir(r.FullName))+".")
	if r.Private {
		lines = append(lines, "A private repository needs a token on the box: `onctl claude --repo "+r.FullName+" --github store`.")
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

// claudeRepoArgs is the command line `enter` runs for repo, less the
// binary: `onctl claude --repo` on the tui's provider, with --box when
// box names one (else the repo's own box, claude-<name>).
func claudeRepoArgs(repo, box string) []string {
	if box == "" {
		return tuiChildArgs("claude", "--repo", repo)
	}
	return tuiChildArgs("claude", "--repo", repo, "--box", box)
}

// askRepoBox is enter on a repository: which box Claude works on it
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

// setActiveRepo is enter on :repos: repo becomes the active repo, saved
// for the next tui as the provider is.
func (m tuiModel) setActiveRepo(repo string) (tea.Model, tea.Cmd) {
	if err := saveTUIRepo(repo); err != nil {
		return m, m.fail("saving the active repo: %v", err)
	}
	m.activeRepo = repo
	return m, m.say("%s is the active repo: n on :runs and :backlog works on it", repo)
}

// repoLabel is the header's Repo line.
func (m tuiModel) repoLabel() string {
	if repoInPage != nil {
		return "-" // enter on :repos starts a session in the page, not an active repo
	}
	if m.activeRepo == "" {
		return "- (enter on :repos)"
	}
	return m.activeRepo
}

// newOnActiveRepo is n on :runs and :backlog: ask's dialog on the active
// repo, or :repos to pick one when there is none.
func (m tuiModel) newOnActiveRepo(ask func(m tuiModel, repo string) (tea.Model, tea.Cmd)) (tea.Model, tea.Cmd) {
	if m.activeRepo == "" {
		m.push(page{kind: pageTable, view: reposView, sortCol: -1})
		return m, tea.Batch(m.list("repos"), m.spinIfBusy(), m.say("no active repo: enter on one makes it active"))
	}
	return ask(m, m.activeRepo)
}

// askBacklogTask asks for a backlog task on repo.
func (m tuiModel) askBacklogTask(repo string) (tea.Model, tea.Cmd) {
	return m.askText(taskForBacklog, repo, 0, "what should Claude do on "+repo+"? (a backlog task: dispatch runs it to a pull request)")
}

// handleReposKey is :repos' own keys, the same however it was opened:
// a (and enter) is Claude on a box, you driving it in herdr; r a run,
// Claude alone on a new box to a pull request; b a backlog task, for
// dispatch to run. ok is false for the keys every table has.
func (m tuiModel) handleReposKey(key string) (next tea.Model, cmd tea.Cmd, ok bool) {
	r := m.currentRow()
	if repoInPage != nil && (key == "enter" || key == "a") {
		if r == nil {
			return m, nil, true
		}
		next, cmd = repoInPage(m, r.key)
		return next, cmd, true
	}
	switch key {
	case "a", "r", "b":
	default:
		return m, nil, false
	}
	if r == nil {
		return m, nil, true
	}
	switch key {
	case "a":
		next, cmd = m.askRepoBox(r.key)
	case "r":
		next, cmd = m.askTask(r.key)
	case "b":
		next, cmd = m.askBacklogTask(r.key)
	}
	return next, cmd, true
}

// repoInPage, when set, is enter and a on :repos instead: the browser
// build (browserrepos_js.go), which can't run `onctl claude` and has no
// ~/.onctl to keep an active repo in, starts a local LLM session there.
var repoInPage func(m tuiModel, repo string) (tea.Model, tea.Cmd)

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

// claudeRepo hands the terminal to `onctl claude --repo <repo>`, on
// the box named box or, with "", the repo's own (a child process, as
// ssh is: its output -- the progress lines, then Claude itself over
// ssh -- goes to the terminal the alternate screen gives back). The
// end of its stderr is kept too, to say why it failed, since the tui's
// redraw hides what it printed.
func (m tuiModel) claudeRepo(repo, box string) (tea.Model, tea.Cmd) {
	exe, err := os.Executable()
	if err != nil {
		return m, m.fail("finding onctl: %v", err)
	}
	cmd := exec.Command(exe, claudeRepoArgs(repo, box)...)
	tail := &tailBuffer{max: 4096}
	cmd.Stderr = io.MultiWriter(os.Stderr, tail)
	return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
		return tuiClaudeDoneMsg{repo: repo, box: box, err: err, stderr: tail.String()}
	})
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

// claudeFailure is why `onctl claude` failed, from its stderr: the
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
