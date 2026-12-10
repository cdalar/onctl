package cmd

import (
	"context"
	"errors"
	"fmt"
	"github.com/cdalar/onctl/pkg/overlay"
	"io/fs"
	"strings"
	"testing"

	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeOverlay is GitHub as --overlay reads it: files of the overlay,
// each repository's head, and the files changed since a commit.
type fakeOverlay struct {
	files   map[string]string   // "owner/name:path" -> content
	heads   map[string]string   // owner/name -> sha
	changed map[string][]string // "owner/name:base...head" -> files
	token   string
}

func (f *fakeOverlay) File(_ context.Context, repo, path string) ([]byte, error) {
	c, ok := f.files[repo+":"+path]
	if !ok {
		return nil, fmt.Errorf("%s: %w", path, fs.ErrNotExist)
	}
	return []byte(c), nil
}

func (f *fakeOverlay) Head(_ context.Context, repo string) (string, string, error) {
	sha, ok := f.heads[repo]
	if !ok {
		return "", "", errors.New("Not Found")
	}
	return "main", sha, nil
}

func (f *fakeOverlay) Changed(_ context.Context, repo, base, head string) ([]string, error) {
	files, ok := f.changed[repo+":"+base+"..."+head]
	if !ok {
		return nil, errors.New("Not Found")
	}
	return files, nil
}

const overlayProject = `version: 1
name: web
repos:
  - name: web
    url: https://github.com/acme/web
    modules:
      - {name: auth, paths: [src/auth/**]}
      - {name: ui, paths: [src/ui/**]}
`

// withOverlay is withTaskRun with GitHub's answers for --overlay faked.
func withOverlay(t *testing.T) (*taskStart, *fakeOverlay) {
	started := withTaskRun(t)
	f := &fakeOverlay{
		files: map[string]string{
			"acme/overlay-web:project.yaml":                     overlayProject,
			"acme/overlay-web:repos/web/modules/auth/AGENTS.md": "---\nverified: old\n---\n",
			"acme/overlay-web:repos/web/modules/ui/AGENTS.md":   "---\nverified: old\n---\n",
		},
		heads:   map[string]string{"acme/web": "head1", "acme/api": "head2"},
		changed: map[string][]string{"acme/web:old...head1": {"src/auth/login.ts"}},
	}
	saved := overlayGitHub
	overlayGitHub = func(token string) overlaySource { f.token = token; return f }
	t.Cleanup(func() { overlayGitHub, claudeOverlay, claudeBootstrap = saved, "", false })
	return started, f
}

// The overlay is cloned beside the task's repository on the same branch,
// so its pull request is opened like the code's; the prompt names the
// notes on the box, flags only the module whose code moved, and gives
// the commit to record.
func TestTaskWithOverlay(t *testing.T) {
	started, f := withOverlay(t)
	claudeRepos, claudeTask, claudeOverlay = []string{"acme/web"}, "fix the login bug", "acme/overlay-web"
	captureStdout(t, func() { require.NoError(t, claudeCmd.RunE(claudeCmd, nil)) })
	require.Equal(t, 1, started.count)

	o, p := started.o, started.t.Prompt
	assert.Equal(t, []string{"acme/web", "acme/overlay-web"}, o.Repos)
	assert.Equal(t, "acme/web,acme/overlay-web", o.Spec.Labels[boxrun.LabelRepo])
	assert.Regexp(t, `^web-fix-login-bug-`, o.Box, "named for the task's repository, not the notes")
	assert.Equal(t, "github_pat_test", f.token, "the overlay is read with the run's token")

	assert.Contains(t, p, "/pr-web.md")
	assert.Contains(t, p, "/pr-overlay-web.md", "the notes get a pull request of their own")
	assert.Contains(t, p, "/root/workspace/overlay-web is a clone of acme/overlay-web")
	assert.Contains(t, p, "/root/workspace/overlay-web/repos/web/modules/auth/AGENTS.md")
	assert.Contains(t, p, "acme/web, module auth: 1 file(s) changed since old")
	assert.NotContains(t, p, "module ui: ", "notes whose code didn't move aren't flagged")
	assert.Contains(t, p, "For acme/web that commit is head1.")
	// The overlay has no repos/web/AGENTS.md: the agent isn't sent to read
	// a file that isn't there (an e2e run read one that wasn't).
	assert.Contains(t, p, "acme/web (/root/workspace/web): no repository notes yet")
}

// With repos/web/AGENTS.md in the overlay, the prompt names it to read.
func TestTaskWithOverlayRepoNotes(t *testing.T) {
	started, f := withOverlay(t)
	f.files["acme/overlay-web:repos/web/AGENTS.md"] = "# web\n"
	claudeRepos, claudeTask, claudeOverlay = []string{"acme/web"}, "fix the login bug", "acme/overlay-web"
	captureStdout(t, func() { require.NoError(t, claudeCmd.RunE(claudeCmd, nil)) })
	assert.Contains(t, started.t.Prompt, "acme/web (/root/workspace/web): /root/workspace/overlay-web/repos/web/AGENTS.md\n")
}

// --overlay is refused before a box exists when it can't work: no
// project.yaml (the overlay isn't bootstrapped), a run with no new
// branch, or the overlay also being a target.
func TestOverlayRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(f *fakeOverlay)
		want string
	}{
		"no project.yaml":     {func(f *fakeOverlay) { delete(f.files, "acme/overlay-web:project.yaml") }, "has no project.yaml"},
		"bad project.yaml":    {func(f *fakeOverlay) { f.files["acme/overlay-web:project.yaml"] = "version: 9\n" }, "version 9"},
		"attended run":        {func(*fakeOverlay) { claudeTask = "" }, "works with --task or --issue"},
		"on a PR's branch":    {func(*fakeOverlay) { claudePR = 7 }, "works with --task or --issue"},
		"overlay is a repo":   {func(*fakeOverlay) { claudeOverlay = "acme/web" }, "is also a --repo"},
		"target head unknown": {func(f *fakeOverlay) { delete(f.heads, "acme/web") }, "the commit acme/web starts from"},
	} {
		t.Run(name, func(t *testing.T) {
			started, f := withOverlay(t)
			claudeRepos, claudeTask, claudeOverlay = []string{"acme/web"}, "fix the login bug", "acme/overlay-web"
			c.set(f)
			var err error
			captureStdout(t, func() { err = claudeCmd.RunE(claudeCmd, nil) })
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
			assert.Zero(t, started.count, "a refused run must not reach a box")
		})
	}
}

// A repository project.yaml doesn't list still runs, with notes for the
// listed ones only: the overlay may not cover every repository yet.
func TestOverlayWithUnlistedRepo(t *testing.T) {
	started, _ := withOverlay(t)
	claudeRepos, claudeTask, claudeOverlay = []string{"acme/web", "acme/api"}, "rename the login endpoint", "acme/overlay-web"
	captureStdout(t, func() { require.NoError(t, claudeCmd.RunE(claudeCmd, nil)) })
	p := started.t.Prompt
	assert.Contains(t, p, "acme/api has no entry in")
	assert.Contains(t, p, "For acme/web that commit is head1.")
	assert.NotContains(t, p, "head2")
}

// --bootstrap on an overlay with no project.yaml: the canned discovery
// task, with --task as guidance, the overlay cloned beside the code so
// its notes get a pull request, and each repository's starting commit
// given to record as verified.
func TestBootstrap(t *testing.T) {
	started, f := withOverlay(t)
	delete(f.files, "acme/overlay-web:project.yaml")
	f.heads["acme/overlay-web"] = "n1"
	claudeRepos, claudeOverlay, claudeBootstrap = []string{"acme/web"}, "acme/overlay-web", true
	claudeTask = "the docs folder is out of scope"
	captureStdout(t, func() { require.NoError(t, claudeCmd.RunE(claudeCmd, nil)) })
	require.Equal(t, 1, started.count)

	o, p := started.o, started.t.Prompt
	assert.Equal(t, []string{"acme/web", "acme/overlay-web"}, o.Repos)
	assert.Regexp(t, `^web-bootstrap-notes-`, o.Box)
	assert.True(t, strings.HasPrefix(p, overlay.BootstrapTask+"\n\nthe docs folder is out of scope"), p)
	assert.Contains(t, p, "/pr-overlay-web.md")
	assert.Contains(t, p, "It has no project.yaml yet")
	assert.Contains(t, p, "- acme/web, in /root/workspace/web, at commit head1")
}

// --bootstrap is refused before a box exists when it can't work: the
// overlay already has its manifest, has no commit for a pull request to
// start from, isn't named, or the run is on an issue or a PR.
func TestBootstrapRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(f *fakeOverlay)
		want string
	}{
		"already bootstrapped": {func(f *fakeOverlay) { f.files["acme/overlay-web:project.yaml"] = overlayProject }, "already has a project.yaml"},
		"empty overlay":        {func(f *fakeOverlay) { delete(f.heads, "acme/overlay-web") }, "needs a commit"},
		"no --overlay":         {func(*fakeOverlay) { claudeOverlay = "" }, "name it with --overlay"},
		"with --pr":            {func(*fakeOverlay) { claudePR = 7 }, "not with --issue or --pr"},
	} {
		t.Run(name, func(t *testing.T) {
			started, f := withOverlay(t)
			delete(f.files, "acme/overlay-web:project.yaml")
			f.heads["acme/overlay-web"] = "n1"
			claudeRepos, claudeOverlay, claudeBootstrap = []string{"acme/web"}, "acme/overlay-web", true
			c.set(f)
			var err error
			captureStdout(t, func() { err = claudeCmd.RunE(claudeCmd, nil) })
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
			assert.Zero(t, started.count, "a refused run must not reach a box")
		})
	}
}
