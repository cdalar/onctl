package cmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/cloud"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --repo is a project of its own on the box, so the flags about a
// project here are refused up front rather than half-applied.
func TestRepoConflicts(t *testing.T) {
	defer func() { claudeWorkspace, claudeOwnBox, claudeHandoff, claudeDir = "", false, "", "" }()
	if got := repoConflicts(); len(got) != 0 {
		t.Errorf("nothing set: %v", got)
	}
	claudeWorkspace, claudeHandoff = "auth", "abc"
	if got := strings.Join(repoConflicts(), " "); got != "--workspace --handoff" {
		t.Errorf("conflicts = %q", got)
	}
}

// The way back to a --repo box is the same --repo (a --box from a
// directory here would be another project), on the same provider --
// and the same --box when one was named, since --repo alone goes to
// claude-<name>.
func TestRepoAttachHint(t *testing.T) {
	withCloudProvider(t, "hetzner")
	if got := repoAttachHint([]string{"cdalar/onctl"}, ""); got != "onctl -p hetzner agent --repo cdalar/onctl" {
		t.Errorf("hint = %q", got)
	}
	if got := repoAttachHint([]string{"cdalar/onctl"}, "onctl-quiet-otter-1a2b"); got != "onctl -p hetzner agent --repo cdalar/onctl --box onctl-quiet-otter-1a2b" {
		t.Errorf("hint = %q", got)
	}
	if got := repoAttachHint([]string{"acme/web", "acme/api"}, ""); got != "onctl -p hetzner agent --repo acme/web,acme/api" {
		t.Errorf("hint for several = %q", got)
	}
}

// --repo takes several repositories, repeated or comma-separated, and
// one given once is one repository as before.
func TestRepoFlagTakesSeveral(t *testing.T) {
	t.Cleanup(func() {
		claudeRepos = nil
		claudeCmd.Flags().Lookup("repo").Changed = false
	})
	for name, values := range map[string][]string{
		"repeated":        {"a/b", "c/d"},
		"comma-separated": {"a/b,c/d"},
	} {
		claudeRepos = nil
		for _, v := range values {
			require.NoError(t, claudeCmd.Flags().Set("repo", v))
		}
		assert.Equal(t, []string{"a/b", "c/d"}, claudeRepos, name)
	}
	claudeRepos = nil
	require.NoError(t, claudeCmd.Flags().Set("repo", "a/b"))
	assert.Equal(t, []string{"a/b"}, claudeRepos)
}

// Repositories are cloned to directories named after them, so two of
// the same name can't share a box; a repeat is one repository.
func TestParseRepos(t *testing.T) {
	got, err := parseRepos([]string{"a/x", "b/y.git", "a/x"})
	if err != nil || strings.Join(got, ",") != "a/x,b/y" {
		t.Errorf("parseRepos = %v, %v", got, err)
	}
	if _, err := parseRepos([]string{"a/x", "b/x"}); err == nil || !strings.Contains(err.Error(), "both be cloned") {
		t.Errorf("same name, different owners: %v", err)
	}
	if _, err := parseRepos([]string{"a/x", "nope"}); err == nil {
		t.Error("a bad repo was accepted")
	}
}

// --repo alone is a session on the repository's own box (claude-<name>,
// by leaving the name out), on a new branch, with this machine's GitHub
// token in the agent's environment, the default labels, and attached.
func TestRepoAloneIsTheAttendedRun(t *testing.T) {
	withRepoRun(t)
	claudeRepos = []string{"acme/web.git"}
	o, err := repoRun(claudeCmd, []string{"--model", "opus"})
	require.NoError(t, err)
	assert.Equal(t, []string{"acme/web"}, o.Repos)
	assert.Equal(t, "", o.Box)
	assert.Regexp(t, `^onctl/[0-9a-f]{6}$`, o.Branch)
	assert.False(t, o.BranchExists)
	assert.False(t, o.DirSet)
	assert.False(t, o.Detach)
	assert.False(t, o.Ephemeral)
	assert.Equal(t, boxrun.GitHubEnv, o.GitHub)
	assert.False(t, o.GitHubSet)
	assert.Nil(t, o.Spec.Labels)
	assert.Equal(t, "onctl -p boxes agent --repo acme/web", o.AttachHint)
	assert.Equal(t, []string{"--model", "opus"}, o.Args)

	// Several are the same run, side by side on one box.
	claudeRepos = []string{"acme/web", "acme/api"}
	o, err = repoRun(claudeCmd, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"acme/web", "acme/api"}, o.Repos)
	assert.Equal(t, "onctl -p boxes agent --repo acme/web,acme/api", o.AttachHint)
}

// withRepoRun sets up onctl agent for a --repo, --project or --pr session
// without a service or a box: the boxes provider with no boxes on it, a
// Claude token and a GitHub token in the environment. The agent's flags
// are put back afterwards.
func withRepoRun(t *testing.T) {
	t.Helper()
	withHarnessRepo(t) // a home directory of the test's own, and GitHub's harness repository
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-test-xxxxxxxxxxxx")
	t.Setenv("ONCTL_GITHUB_TOKEN", "github_pat_test")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/vms" {
			t.Errorf("the service was asked for %s %s: only the box names are read before a start", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(srv.Close)
	withProvider(t, &cloud.ProviderBoxes{Client: boxesapi.New(srv.URL, "tok")})
	withCloudProvider(t, "boxes") // the hints name it: onctl agent has no default provider

	savedGoMod, savedMux, savedMuxSet := repoHasGoMod, mux, muxExplicit
	savedBox, savedImage, savedSize, savedGitHub, savedAuth := claudeBox, claudeImage, claudeSize, claudeGitHub, claudeAuth
	t.Cleanup(func() {
		repoHasGoMod, mux, muxExplicit = savedGoMod, savedMux, savedMuxSet
		claudeBox, claudeImage, claudeSize, claudeGitHub, claudeAuth = savedBox, savedImage, savedSize, savedGitHub, savedAuth
		claudeRepos, claudePR, claudePrompt = nil, 0, ""
		claudeWorkspace, claudeOwnBox, claudeHandoff, claudeDir = "", false, "", ""
		claudeCmd.Flags().Lookup("github").Changed = false
	})
	repoHasGoMod = func(context.Context, string) bool { return false }
	claudeCmd.SetContext(context.Background())
}

// repoSession is the session onctl agent would open for the flags set,
// with args after the separator: runClaude's, up to the box.
func repoSession(t *testing.T, args ...string) (boxrun.Options, error) {
	t.Helper()
	if claudeProject != "" {
		if err := resolveProject(t.Context()); err != nil {
			return boxrun.Options{}, err
		}
	}
	return repoRun(claudeCmd, args)
}

// fakeBoxSSH makes "the box" this machine: the ssh on PATH runs the
// box's command with sh, the box's /root/.boxctl being <root>/boxctl.
func fakeBoxSSH(t *testing.T) (root string) {
	t.Helper()
	root = t.TempDir()
	bin := filepath.Join(root, "bin")
	write(t, filepath.Join(bin, "ssh"), `#!/bin/sh
for a; do last=$a; done
exec sh -c "$(printf '%s' "$last" | sed "s#/root/.boxctl#$FAKE_ROOT/boxctl#g")"
`)
	require.NoError(t, os.Chmod(filepath.Join(bin, "ssh"), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_ROOT", root)
	t.Setenv("HOME", root)
	return root
}

func testBox() *boxSSH { return boxrun.NewSSH("goal-web", "root@goal-web") }
