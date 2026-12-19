package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
// machine's own: two projects' claims, limits and numbering never meet.
func TestBacklogLocalFor(t *testing.T) {
	dir := withProjectsDir(t)
	l := backlogLocalFor("Acme/Shop-Project")
	assert.Equal(t, filepath.Join(dir, "acme", "shop-project", "backlog.json"), l.Path)
	assert.NotEqual(t, l.Path, backlogLocalFor("acme/blog-project").Path)
	assert.Empty(t, backlogLocalFor("").Project, "no project: this machine's own backlog, as before")

	// An Azure DevOps project's is under its host, collection and project.
	ado := backlogLocalFor("https://ado.internal/DefaultCollection/Proj/_git/Web-Project")
	assert.Equal(t, filepath.Join(dir, "ado.internal", "defaultcollection", "proj", "web-project", "backlog.json"), ado.Path)

	// Nothing outside ~/.onctl/projects/.
	for _, bad := range []string{"acme/../x", "../x", "acme/..", "acme", "a/b/c",
		"https://ado.internal/../proj/_git/x", "https://ado.internal/c/../_git/x", "https://ado.internal/c/p/_git/..", "https://ado.internal/c/p/x"} {
		_, err := projectStateDir(bad)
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

// Making a project active (u on its row in :repos), and u again none. It
// enrols nothing: no state is kept for the project. The Board doesn't
// follow it: it is one file on this machine.
func TestTUIProjectBacklog(t *testing.T) {
	dir := withProjectsDir(t)
	withCloudProvider(t, "boxes")
	withProjects(t, []ghRepo{{FullName: "acme/shop-project"}}, map[string]string{"acme/shop-project:project.yaml": shopYAML("shop")})

	m := listed(t, tuiFixture(), 160, 40)
	m.push(page{kind: pageTable, view: reposView})
	m = deliver(t, m, m.list("repos"))
	require.Equal(t, "project:acme/shop-project", keys(m.rows()))

	m, _ = press(t, m, "u")
	assert.Equal(t, "acme/shop-project", m.activeProject)
	entries, _ := os.ReadDir(dir)
	assert.Empty(t, entries, "made active: nothing enrolled")

	m, _ = press(t, m, "u")
	assert.Empty(t, m.activeProject)
}

// A project's details say which notes can't be trusted: a module whose code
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

// n on a project's row in :repos asks which repository when the project
// has several, then for the task, which goes on the Board. r, the run it
// once also offered, is no key here.
func TestTUIProjectTasks(t *testing.T) {
	withProjectsDir(t)
	path := useBoard(t)
	withRuns(t)
	withProjects(t, []ghRepo{{FullName: "acme/shop-project"}}, map[string]string{"acme/shop-project:project.yaml": shopYAML("shop")})

	m := listed(t, tuiFixture(), 160, 40)
	m.push(page{kind: pageTable, view: reposView})
	m = deliver(t, m, m.list("repos"))
	require.Equal(t, "project:acme/shop-project", keys(m.rows()))

	m, _ = press(t, m, "r")
	assert.Nil(t, m.dialog)
	assert.False(t, m.tasking)

	m, _ = press(t, m, "n")
	require.NotNil(t, m.dialog)
	assert.Contains(t, m.View(), "acme/api")
	m, _ = press(t, m, "2")
	require.True(t, m.tasking)
	assert.Equal(t, taskForBoard, m.taskFor)
	assert.Equal(t, "acme/api", m.taskRepo)

	m = typeIn(t, m, "fix the login bug")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Equal(t, boardView, m.top().view)
	tasks := loadTasks(t, path)
	require.Len(t, tasks, 1)
	assert.Equal(t, "acme/api", tasks[0].Repo)
}
