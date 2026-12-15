package cmd

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/backlog"
	"github.com/cdalar/onctl/pkg/forge"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withProjectsDir gives the test a ~/.onctl/projects of its own.
func withProjectsDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "projects")
	orig := projectsDir
	projectsDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { projectsDir = orig })
	return dir
}

// Each project's backlog state is apart from every other's and from this
// machine's own, and its ledger is its project repository for good: two
// projects' claims, limits and numbering never meet.
func TestBacklogLocalFor(t *testing.T) {
	dir := withProjectsDir(t)
	l := backlogLocalFor("Acme/Shop-Project")
	assert.Equal(t, filepath.Join(dir, "acme", "shop-project", "backlog.json"), l.Path)
	ledger, err := l.Ledger()
	require.NoError(t, err)
	assert.Equal(t, "Acme/Shop-Project", ledger)
	assert.NotEqual(t, l.Path, backlogLocalFor("acme/blog-project").Path)
	assert.Empty(t, backlogLocalFor("").Project, "no project: this machine's own backlog, as before")

	// Nothing outside ~/.onctl/projects/<owner>/.
	for _, bad := range []string{"acme/../x", "../x", "acme/..", "acme"} {
		_, err = projectStateDir(bad)
		assert.Error(t, err, bad)
	}
}

// The backlog commands follow --project, else the active project, else
// this machine's own backlog.
func TestResolveBacklogProject(t *testing.T) {
	withProjects(t, []ghRepo{{FullName: "acme/shop-project"}}, map[string]string{"acme/shop-project:project.yaml": shopYAML("shop")})
	t.Cleanup(func() { backlogProjectFlag, backlogProject = "", "" })

	require.NoError(t, resolveBacklogProject(t.Context()))
	assert.Empty(t, backlogProject)

	require.NoError(t, saveActiveProject("acme/shop-project"))
	require.NoError(t, resolveBacklogProject(t.Context()))
	assert.Equal(t, "acme/shop-project", backlogProject)

	backlogProjectFlag = "shop"
	require.NoError(t, saveActiveProject(""))
	require.NoError(t, resolveBacklogProject(t.Context()))
	assert.Equal(t, "acme/shop-project", backlogProject)
	assert.Equal(t, "acme/shop-project", backlogLocal().Project)

	backlogProjectFlag = "nothing"
	assert.Error(t, resolveBacklogProject(t.Context()))
}

// A run a project's dispatcher starts gets that project's notes, whatever
// this machine's own backlog is: before, every run read the one ledger
// set for the machine.
func TestBacklogRunGetsItsProjectsNotes(t *testing.T) {
	withHarnessRepo(t)
	stubBacklogHere(t, &mergeForge{})
	_, f := withProject(t)
	oldGoMod := repoHasGoMod
	repoHasGoMod = func(context.Context, string) bool { return false }
	t.Cleanup(func() { repoHasGoMod = oldGoMod })

	a := backlog.Action{Kind: backlog.Launch, Item: 3, Repo: "acme/web", Box: "web-fix-1a2b", Run: backlog.Code, Goal: "fix the login bug"}
	o, task, err := backlogRun(t.Context(), backlogLocalFor("acme/web-project"), a, "CLAUDE_CODE_OAUTH_TOKEN=x", "", "gh-tok", &bytes.Buffer{})
	require.NoError(t, err)
	assert.Equal(t, []string{"acme/web", "acme/web-project"}, o.Repos)
	assert.Equal(t, "gh-tok", f.token)
	assert.Contains(t, task.Prompt, "/root/workspace/web-project is a clone of acme/web-project")

	o, _, err = backlogRun(t.Context(), backlogLocalFor(""), a, "CLAUDE_CODE_OAUTH_TOKEN=x", "", "gh-tok", &bytes.Buffer{})
	require.NoError(t, err)
	assert.Equal(t, []string{"acme/web"}, o.Repos, "this machine's own backlog has no ledger here")
}

// withFakeDispatches makes every tui dispatcher one that never runs a
// pass (its token can't be read), recording which backlogs got one.
func withFakeDispatches(t *testing.T) *[]string {
	t.Helper()
	var started []string
	orig := newTUIDispatch
	newTUIDispatch = func(project string) *tuiDispatch {
		started = append(started, project)
		return &tuiDispatch{path: filepath.Join(t.TempDir(), "backlog.json"), every: time.Hour,
			token: func() (string, error) { return "", errors.New("no token in tests") },
			start: func(string) (*backlog.Dispatcher, error) { return nil, errors.New("unused") }}
	}
	t.Cleanup(func() { newTUIDispatch = orig })
	return &started
}

// The tui dispatches this machine's backlog and every project made active
// here -- not only the active one, so switching leaves the other moving
// -- but not one x stopped, nor one only found in the list.
func TestStartTUIDispatches(t *testing.T) {
	withProjectsDir(t)
	withCloudProvider(t, "boxes")
	started := withFakeDispatches(t)
	require.NoError(t, markMadeActive("acme/shop-project"))
	require.NoError(t, markMadeActive("acme/blog-project"))
	require.NoError(t, markMadeActive("acme/old-project"))
	require.NoError(t, setDispatchStopped("acme/old-project", true))

	ds := startTUIDispatches()
	t.Cleanup(func() { ds.stopAll(&bytes.Buffer{}) })
	sort.Strings(*started)
	assert.Equal(t, []string{"", "acme/blog-project", "acme/shop-project"}, *started)
	assert.NotNil(t, ds.of("Acme/Shop-Project"), "GitHub ignores case")
	assert.Nil(t, ds.of("acme/old-project"))
}

// Making a project active on :projects shows its backlog and dispatches
// it from then on; x stops that, remembered, and x again resumes it. The
// BACKLOG column says which.
func TestTUIProjectBacklog(t *testing.T) {
	tuiFlashFor = time.Millisecond
	withProjectsDir(t)
	withCloudProvider(t, "boxes")
	started := withFakeDispatches(t)
	withProjects(t, []ghRepo{{FullName: "acme/shop-project"}}, map[string]string{"acme/shop-project:project.yaml": shopYAML("shop")})

	m := listed(t, tuiFixture(), 160, 40)
	m.disps = startTUIDispatches()
	t.Cleanup(func() { m.disps.stopAll(&bytes.Buffer{}) })
	m.disp = m.disps.of("")
	m.push(page{kind: pageTable, view: projectsView, sortCol: -1})
	m = deliver(t, m, m.list("projects"))
	require.Equal(t, "acme/shop-project", keys(m.rows()))
	assert.Equal(t, "not active here yet", m.rows()[0].cells[4])

	m, _ = press(t, m, "enter")
	assert.Equal(t, []string{"", "acme/shop-project"}, *started)
	assert.Same(t, m.disps.of("acme/shop-project"), m.disp, ":backlog's dispatcher is the project's")
	assert.Equal(t, "acme/shop-project", m.backlogLocal().Project)
	assert.NotEqual(t, "not active here yet", m.rows()[0].cells[4])

	m, cmd := press(t, m, "x")
	runCmd(cmd)
	assert.Nil(t, m.disps.of("acme/shop-project"))
	assert.Nil(t, m.disp)
	assert.Equal(t, "stopped (x)", m.rows()[0].cells[4])
	assert.True(t, dispatchStopped("acme/shop-project"), "remembered for the next tui")

	m, _ = press(t, m, "x")
	assert.NotNil(t, m.disps.of("acme/shop-project"))
	assert.Same(t, m.disps.of("acme/shop-project"), m.disp)

	// enter again: no project, :backlog is this machine's own again, and
	// shop is still dispatched.
	m, _ = press(t, m, "enter")
	assert.Empty(t, m.backlogLocal().Project)
	assert.Same(t, m.disps.of(""), m.disp)
	assert.NotNil(t, m.disps.of("acme/shop-project"), "switching doesn't stop a project")
	assert.True(t, strings.Contains(m.View(), "Projects"))
}

// project migrate makes a ledger set before projects a project of its
// own: the repository renamed to <name>-project after asking, the project
// active, its limits kept, and this machine's own backlog a file again.
// Declined, nothing changes.
func TestProjectMigrate(t *testing.T) {
	withProjectsDir(t)
	stubBacklogHere(t, &mergeForge{})
	withProjects(t, nil, map[string]string{"acme/notes:project.yaml": shopYAML("shop")})
	// The ledger's issues: none open, and its project.yaml.
	stubbed := backlogLocalFor
	backlogLocalFor = func(project string) *backlog.Local {
		l := stubbed(project)
		l.Tasks = func(context.Context) (forge.Tasks, error) { return noIssues{shopYAML("shop")}, nil }
		return l
	}
	t.Cleanup(func() { backlogLocalFor = stubbed })
	var renamed []string
	orig := renameProjectRepo
	renameProjectRepo = func(_ context.Context, repo, name string) error {
		renamed = append(renamed, repo+" -> "+name)
		return nil
	}
	t.Cleanup(func() { renameProjectRepo = orig })

	var out bytes.Buffer
	require.NoError(t, migrateLedger(t.Context(), &out, func() bool { return true }))
	assert.Contains(t, out.String(), "nothing to move", "no ledger: nothing to do")

	machine := backlogLocalFor("")
	require.NoError(t, machine.SetLedger("acme/notes"))
	require.NoError(t, backlog.Update(machine.Path, func(q *backlog.Backlog) error {
		q.Limits = backlog.Limits{Global: 5, PerRepo: 2}
		return nil
	}))

	out.Reset()
	err := migrateLedger(t.Context(), &out, func() bool { return false })
	require.Error(t, err)
	assert.Empty(t, renamed, "declined: nothing renamed")
	ledger, _ := backlogLocalFor("").Ledger()
	assert.Equal(t, "acme/notes", ledger)

	out.Reset()
	require.NoError(t, migrateLedger(t.Context(), &out, func() bool { return true }))
	assert.Equal(t, []string{"acme/notes -> shop-project"}, renamed)
	assert.Equal(t, "acme/shop-project", loadActiveProject())
	assert.True(t, madeActive("acme/shop-project"), "dispatched by the tui from now on")
	ledger, _ = backlogLocalFor("").Ledger()
	assert.Empty(t, ledger, "this machine's own backlog is the file again")
	q, err := backlog.Load(backlogLocalFor("acme/shop-project").Path)
	require.NoError(t, err)
	assert.Equal(t, backlog.Limits{Global: 5, PerRepo: 2}, q.Limits)
}

// noIssues is a forge with no issues, whose repositories' project.yaml is
// yaml.
type noIssues struct{ yaml string }

func (noIssues) Issues(context.Context, string, string) ([]forge.Issue, error) { return nil, nil }
func (noIssues) NewIssue(context.Context, string, string, string, []string) (*forge.Issue, error) {
	return nil, errors.New("unused")
}
func (noIssues) Relabel(context.Context, string, int, []string, []string) error { return nil }
func (noIssues) Comment(context.Context, string, int, string) error             { return nil }
func (noIssues) Close(context.Context, string, int) error                       { return nil }
func (noIssues) Me(context.Context) (string, error)                             { return "me", nil }
func (f noIssues) File(context.Context, string, string) ([]byte, error)         { return []byte(f.yaml), nil }

// BACKLOG's counts lead with what needs looking at, and say nothing
// before a pass counted.
func TestTallyText(t *testing.T) {
	assert.Empty(t, tallyText(backlog.Tally{}))
	assert.Equal(t, "0 open", tallyText(backlog.Tally{Known: true}))
	assert.Equal(t, "4 open, 1 running, 2 need you, 1 ready", tallyText(backlog.Tally{Open: 4, Running: 1, NeedsYou: 2, Ready: 1, Known: true}))
}

// d on :projects says which notes can't be trusted: a module whose code
// moved since its notes were checked, and a repository with no notes of
// its own -- what a session on the project is told.
func TestProjectNotesLines(t *testing.T) {
	_, f := withProject(t)
	p := foundProject{Repo: "acme/web-project", Name: "web", Repos: []string{"acme/web"}}
	lines, err := projectNotesLines(t.Context(), f, p)
	require.NoError(t, err)
	text := strings.Join(lines, "\n")
	assert.Contains(t, text, "acme/web, module auth: 1 file(s) changed since old")
	assert.NotContains(t, text, "module ui", "notes whose code didn't move are fine")
	assert.Contains(t, text, "acme/web: no repos/web/AGENTS.md")

	f.files["acme/web-project:repos/web/AGENTS.md"] = "# web\n"
	f.changed["acme/web:old...head1"] = nil
	lines, err = projectNotesLines(t.Context(), f, p)
	require.NoError(t, err)
	assert.Equal(t, []string{"Notes: all up to date with their code."}, lines)
}

// r and b on :projects ask which repository when the project has several,
// then for the task -- for that project: a b task goes on its backlog
// even when another project is the active one, without leaving :projects.
func TestTUIProjectTasks(t *testing.T) {
	tuiFlashFor = time.Millisecond
	withProjectsDir(t)
	stubBacklogHere(t, &mergeForge{})
	withProjects(t, []ghRepo{{FullName: "acme/shop-project"}}, map[string]string{"acme/shop-project:project.yaml": shopYAML("shop")})

	m := listed(t, tuiFixture(), 160, 40)
	m.push(page{kind: pageTable, view: projectsView, sortCol: -1})
	m = deliver(t, m, m.list("projects"))
	require.Equal(t, "acme/shop-project", keys(m.rows()))

	m, _ = press(t, m, "b")
	require.NotNil(t, m.dialog)
	assert.Contains(t, m.View(), "acme/api")
	m, _ = press(t, m, "2")
	require.True(t, m.tasking)
	assert.Equal(t, taskForBacklog, m.taskFor)
	assert.Equal(t, "acme/api", m.taskRepo)
	assert.Equal(t, "acme/shop-project", m.taskProject)

	next, cmd := m.addBacklogTask("acme/api", "fix the login bug")
	m = next.(tuiModel)
	assert.Equal(t, projectsView, m.top().view, "not the active project's: :backlog doesn't show it")
	assert.NotNil(t, cmd)
	assert.Equal(t, "add", m.pending["a task"])

	m.tasking = false
	m, _ = press(t, m, "r")
	m, _ = press(t, m, "1")
	assert.Equal(t, taskForRun, m.taskFor)
	assert.Equal(t, "acme/web", m.taskRepo)
	assert.Equal(t, "acme/shop-project", m.taskProject)
}
