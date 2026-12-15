package cmd

import (
	"bytes"
	"context"
	"testing"

	"github.com/cdalar/onctl/pkg/backlog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// onctl backlog ledger names the project repository, says which it is,
// and "none" stops it.
func TestBacklogLedgerCommand(t *testing.T) {
	stubBacklogHere(t, &mergeForge{})
	out, err := stdout(t, func() error { return backlogLedgerCmd.RunE(backlogLedgerCmd, []string{"acme/shop"}) })
	require.NoError(t, err)
	assert.Contains(t, out, "the ledger in acme/shop's issues")
	ledger, err := backlogLocal().Ledger()
	require.NoError(t, err)
	assert.Equal(t, "acme/shop", ledger)

	_, err = stdout(t, func() error { return backlogLedgerCmd.RunE(backlogLedgerCmd, []string{"not a repo"}) })
	assert.Error(t, err)

	out, err = stdout(t, func() error { return backlogLedgerCmd.RunE(backlogLedgerCmd, []string{"none"}) })
	require.NoError(t, err)
	assert.Contains(t, out, "isn't a project's ledger")
}

// On a ledger, a backlog code run is the same run as onctl claude --task
// --project: the project's notes cloned beside the code, and the task
// told which notes to read, which are stale, and what to record.
func TestBacklogRunOnALedgerGetsTheNotes(t *testing.T) {
	withHarnessRepo(t)
	stubBacklogHere(t, &mergeForge{})
	require.NoError(t, backlogLocal().SetLedger("acme/web-project"))
	_, f := withProject(t)
	oldGoMod := repoHasGoMod
	repoHasGoMod = func(context.Context, string) bool { return false }
	t.Cleanup(func() { repoHasGoMod = oldGoMod })

	a := backlog.Action{Kind: backlog.Launch, Item: 3, Repo: "acme/web", Box: "web-fix-1a2b", Run: backlog.Code, Goal: "fix the login bug"}
	o, task, err := backlogRun(t.Context(), backlogLocal(), a, "CLAUDE_CODE_OAUTH_TOKEN=x", "", "gh-tok", &bytes.Buffer{})
	require.NoError(t, err)
	assert.Equal(t, []string{"acme/web", "acme/web-project"}, o.Repos)
	assert.Equal(t, "gh-tok", f.token)
	assert.Contains(t, task.Prompt, "/root/workspace/web-project is a clone of acme/web-project")
	assert.Contains(t, task.Prompt, "acme/web, module auth: 1 file(s) changed since old")

	// A follow-up on the code's pull request gets no notes.
	a.Run, a.PR, a.Branch = backlog.CIFix, 7, "onctl/ab12"
	o, task, err = backlogRun(t.Context(), backlogLocal(), a, "CLAUDE_CODE_OAUTH_TOKEN=x", "", "gh-tok", &bytes.Buffer{})
	require.NoError(t, err)
	assert.Equal(t, []string{"acme/web"}, o.Repos)
	assert.NotContains(t, task.Prompt, "web-project")
}
