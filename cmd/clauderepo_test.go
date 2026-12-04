package cmd

import (
	"strings"
	"testing"

	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --repo is a project of its own on the box, so the flags about a
// project here are refused up front rather than half-applied.
func TestRepoConflicts(t *testing.T) {
	defer func() { claudeWorkspace, claudeOwnBox, claudeHandoff, claudeProject = "", false, "", "" }()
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
	if got := repoAttachHint([]string{"cdalar/onctl"}, ""); got != "onctl -p hetzner claude --repo cdalar/onctl" {
		t.Errorf("hint = %q", got)
	}
	if got := repoAttachHint([]string{"cdalar/onctl"}, "onctl-quiet-otter-1a2b"); got != "onctl -p hetzner claude --repo cdalar/onctl --box onctl-quiet-otter-1a2b" {
		t.Errorf("hint = %q", got)
	}
	if got := repoAttachHint([]string{"acme/web", "acme/api"}, ""); got != "onctl -p hetzner claude --repo acme/web,acme/api" {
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

// --repo alone is the run it was before --task, --issue and --pr: the
// repository's own box (claude-<name>, by leaving the name out), a new
// branch, GitHub lent while attached, the default labels, and nothing
// started unattended.
func TestRepoAloneIsTheAttendedRun(t *testing.T) {
	started := withTaskRun(t)
	claudeRepos = []string{"acme/web.git"}
	o, task, err := repoRun(claudeCmd, []string{"--model", "opus"})
	require.NoError(t, err)
	assert.Nil(t, task)
	assert.Zero(t, started.count)
	assert.Equal(t, []string{"acme/web"}, o.Repos)
	assert.Equal(t, "", o.Box)
	assert.Regexp(t, `^onctl/[0-9a-f]{6}$`, o.Branch)
	assert.False(t, o.BranchExists)
	assert.False(t, o.DirSet)
	assert.False(t, o.Detach)
	assert.False(t, o.Ephemeral)
	assert.Equal(t, boxrun.GitHubForward, o.GitHub)
	assert.False(t, o.GitHubSet)
	assert.Nil(t, o.Spec.Labels)
	assert.Equal(t, "onctl claude --repo acme/web", o.AttachHint)
	assert.Equal(t, []string{"--model", "opus"}, o.Args)

	// Several are the same run, side by side on one box.
	claudeRepos = []string{"acme/web", "acme/api"}
	o, task, err = repoRun(claudeCmd, nil)
	require.NoError(t, err)
	assert.Nil(t, task)
	assert.Equal(t, []string{"acme/web", "acme/api"}, o.Repos)
	assert.Equal(t, "onctl claude --repo acme/web,acme/api", o.AttachHint)
}
