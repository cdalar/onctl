package backlog

import (
	"strings"
	"testing"

	"github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
)

// A code run gets a new branch and is told to write its pull request
// down; a follow-up works on the pull request's own branch, cloned as it
// is. Either way its box is new, its own, kept until the backlog deletes
// it, labelled with its kind and item, and the CLI's part is kept.
func TestStartOptions(t *testing.T) {
	cli := run.Options{Env: "export T=1\n", Args: []string{"--verbose"}, Spec: run.BoxSpec{Image: "claude-agent-go", Size: "m"}, Command: "onctl agent"}

	o, task := StartOptions(Action{Kind: Launch, Item: 3, Repo: "o/r", Box: "q3-code-1", Run: Code, Goal: "fix the bug", Model: "opus"}, cli, "")
	assert.Equal(t, []string{"o/r"}, o.Repos)
	assert.Equal(t, "q3-code-1", o.Box)
	assert.True(t, o.Create)
	assert.False(t, o.BranchExists)
	assert.True(t, strings.HasPrefix(o.Branch, run.CLI.Branch+"/"), o.Branch)
	assert.Equal(t, run.GitHubStore, o.GitHub, "the run outlives the CLI: it needs a token of its own on the box")
	assert.False(t, o.Ephemeral)
	assert.Equal(t, "claude-agent-go", o.Spec.Image)
	assert.Equal(t, "onctl agent", o.Command)
	assert.Equal(t, map[string]string{"boxctl.run": "code", "boxctl.agent": "claude", "boxctl.repo": "o/r", "boxctl.branch": o.Branch,
		"boxctl.backlog": "3", "boxctl.pause-when-done": PauseWhenDone}, o.Spec.Labels)
	assert.Equal(t, "q3-code-1", task.ID)
	assert.Equal(t, "export T=1\n", task.Env)
	assert.Equal(t, []string{"--verbose", "--model", "opus"}, task.Args)
	assert.Equal(t, []string{"--verbose"}, cli.Args, "the CLI's own arguments aren't changed")
	assert.Contains(t, task.Prompt, "fix the bug\n")
	assert.Contains(t, task.Prompt, run.TaskDir("q3-code-1")+"/pr.md")
	assert.Contains(t, task.Prompt, "git push -u origin "+o.Branch)

	o, task = StartOptions(Action{Kind: Launch, Item: 3, Repo: "o/r", Box: "q3-ci-2", Run: CIFix, PR: 7, Branch: "onctl/ab12", Goal: "make CI pass"}, cli, "")
	assert.Equal(t, "onctl/ab12", o.Branch)
	assert.True(t, o.BranchExists, "a follow-up clones the pull request's branch as it is")
	assert.Equal(t, "7", o.Spec.Labels["boxctl.pr"])
	assert.Equal(t, "ci_fix", o.Spec.Labels["boxctl.run"])
	assert.Equal(t, []string{"--verbose"}, task.Args)
	assert.Contains(t, task.Prompt, "#7")
	assert.Contains(t, task.Prompt, "don't open a new pull request")
}

// With the project's notes, a code run gets the project's notes cloned beside
// the code on the same branch, with a pull request file of their own; a
// follow-up on the code's pull request branch doesn't, since it pushes to
// that one branch only.
func TestStartOptionsWithNotes(t *testing.T) {
	o, task := StartOptions(Action{Kind: Launch, Item: 3, Repo: "acme/web", Box: "q3-code-1", Run: Code, Goal: "fix the bug"}, run.Options{}, "acme/shop")
	assert.Equal(t, []string{"acme/web", "acme/shop"}, o.Repos)
	assert.Equal(t, "acme/web,acme/shop", o.Spec.Labels["boxctl.repo"])
	assert.Contains(t, task.Prompt, "/pr-web.md")
	assert.Contains(t, task.Prompt, "/pr-shop.md")

	o, _ = StartOptions(Action{Kind: Launch, Item: 3, Repo: "acme/web", Box: "q3-ci-2", Run: CIFix, PR: 7, Branch: "onctl/ab12", Goal: "make CI pass"}, run.Options{}, "acme/shop")
	assert.Equal(t, []string{"acme/web"}, o.Repos)
}
