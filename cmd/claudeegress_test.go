package cmd

import (
	"strings"
	"testing"

	"github.com/cdalar/onctl/pkg/cloud"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func withEgress(t *testing.T, egress, auth string) {
	t.Helper()
	savedEgress, savedAuth := claudeEgress, claudeAuth
	t.Cleanup(func() { claudeEgress, claudeAuth = savedEgress, savedAuth })
	claudeEgress, claudeAuth = egress, auth
	withProvider(t, &cloud.ProviderFC{})
}

// The point of --egress proxy: real credentials go to the proxy's policy
// on the host, and the VM's environment holds only placeholders.
func TestApplyEgressKeepsCredentialsOffTheVM(t *testing.T) {
	withEgress(t, egressProxy, claudeAuthAuto)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-real")
	t.Setenv("ONCTL_GITHUB_TOKEN", "github_pat_real")
	o := boxrun.Options{Env: "export CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-real\n", GitHub: boxrun.GitHubForward}

	require.NoError(t, applyEgress(&o, []string{"cdalar/onctl"}, ""))

	assert.NotContains(t, o.Env, "real")
	assert.Contains(t, o.Env, "CLAUDE_CODE_OAUTH_TOKEN="+egressTokenPlaceholder)
	assert.Contains(t, o.Env, "GH_TOKEN="+egressGHPlaceholder, "gh refuses to run without a token")
	assert.Equal(t, boxrun.GitHubOff, o.GitHub, "forwarding would hand the VM the token")

	assert.True(t, o.Spec.EgressProxy)
	assert.Equal(t, map[string]string{"anthropic": "sk-ant-oat01-real", "github": "github_pat_real"}, o.Spec.EgressSecrets)
	byHost := map[string]map[string]any{}
	for _, r := range o.Spec.EgressAllow {
		byHost[r["host"].(string)] = r
	}
	assert.Equal(t, map[string]any{"header": "Authorization", "prefix": "Bearer ", "from_secret": "anthropic"}, byHost["api.anthropic.com"]["inject"])
	for _, host := range []string{"api.github.com", "github.com"} {
		require.Contains(t, byHost, host)
		assert.Equal(t, []string{"cdalar/onctl"}, byHost[host]["github_repos"], "the token reaches the run's repositories only")
	}
	assert.Equal(t, "x-access-token", byHost["github.com"]["inject"].(map[string]any)["basic_user"])
}

func TestApplyEgressAPIKey(t *testing.T) {
	withEgress(t, egressProxy, claudeAuthAPIKey)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-api03-real")
	var o boxrun.Options

	require.NoError(t, applyEgress(&o, nil, ""))

	assert.Equal(t, "export ANTHROPIC_API_KEY="+egressAPIKeyPlaceholder+"\n", o.Env)
	assert.Equal(t, egressAPIKeyPlaceholder, o.APIKey, "Claude is pre-approved for the key it sees")
	require.Len(t, o.Spec.EgressAllow, 1, "no repository, no GitHub rule")
	assert.Equal(t, "x-api-key", o.Spec.EgressAllow[0]["inject"].(map[string]any)["header"])
	assert.Equal(t, map[string]string{"anthropic": "sk-ant-api03-real"}, o.Spec.EgressSecrets)
}

func TestApplyEgressRefuses(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-real")
	cases := []struct {
		name, auth, want string
		provider         cloud.CloudProviderInterface
		o                boxrun.Options
	}{
		{"another provider", claudeAuthAuto, "needs -p fc", &cloud.ProviderHetzner{}, boxrun.Options{}},
		{"/login on the VM", claudeAuthLogin, "onctl agent login", nil, boxrun.Options{}},
		{"--github store", claudeAuthAuto, "--github store", nil, boxrun.Options{GitHub: boxrun.GitHubStore, GitHubSet: true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withEgress(t, egressProxy, c.auth)
			if c.provider != nil {
				withProvider(t, c.provider)
			}
			o := c.o
			err := applyEgress(&o, nil, "")
			require.ErrorContains(t, err, c.want)
			assert.False(t, o.Spec.EgressProxy)
		})
	}
}

func TestApplyEgressOffChangesNothing(t *testing.T) {
	withEgress(t, "", claudeAuthAuto)
	o := boxrun.Options{Env: "export X=1\n", GitHub: boxrun.GitHubForward}
	require.NoError(t, applyEgress(&o, []string{"o/r"}, ""))
	assert.Equal(t, boxrun.Options{Env: "export X=1\n", GitHub: boxrun.GitHubForward}, o)
}

// A VM that reaches GitHub through the proxy can't use gh pr (GraphQL),
// so Claude is told to use the REST API; one that reaches no repository
// isn't told about GitHub at all.
func TestApplyEgressPointsClaudeAtREST(t *testing.T) {
	withEgress(t, egressProxy, claudeAuthAuto)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-real")
	o := boxrun.Options{Args: []string{"--model", "opus"}}
	require.NoError(t, applyEgress(&o, []string{"o/r"}, "github_pat_given"))
	assert.Equal(t, []string{"--model", "opus", "--append-system-prompt", egressGitHubNote}, o.Args)
	assert.Contains(t, egressGitHubNote, "gh api repos/OWNER/REPO/pulls")
	assert.Equal(t, "github_pat_given", o.Spec.EgressSecrets["github"], "a token given isn't asked for again")

	o = boxrun.Options{}
	require.NoError(t, applyEgress(&o, nil, ""))
	assert.Empty(t, o.Args)
}

// An unattended run with --egress keeps the GitHub token here, for the
// proxy, like an attended one: the box gets placeholders, the runner
// stages them (not the real credentials), and Claude is pointed at REST.
func TestTaskWithEgressKeepsTheTokenHere(t *testing.T) {
	withTaskRun(t)
	withEgress(t, egressProxy, claudeAuthAuto)
	claudeRepos, claudeTask = []string{"acme/web"}, "fix the login bug"

	o, task, err := repoRun(claudeCmd, nil)
	require.NoError(t, err)
	require.NotNil(t, task)

	assert.True(t, o.Spec.EgressProxy)
	assert.Equal(t, boxrun.GitHubOff, o.GitHub, "storing would hand the box the token")
	assert.Equal(t, "github_pat_test", o.Spec.EgressSecrets["github"])
	assert.NotContains(t, task.Env, "test-xxxx", "the real Claude token stays here")
	assert.Contains(t, task.Env, "CLAUDE_CODE_OAUTH_TOKEN="+egressTokenPlaceholder)
	assert.Contains(t, task.Env, "GH_TOKEN="+egressGHPlaceholder)
	assert.Equal(t, []string{"--append-system-prompt", egressGitHubNote}, task.Args)
	assert.Contains(t, task.Prompt, "pr.md", "the runner opens the pull request from the agent's file")
}

// An Azure DevOps repository gets a rule of its own: its host, the
// collection/project/repo path sandbox-proxy's azure_devops_repos names it
// by, and the PAT -- kept here, from ONCTL_ADO_PAT -- as basic auth. No
// GitHub token is asked for, and Claude is pointed at Azure DevOps' REST
// API by the repository's name.
func TestApplyEgressAzureDevOps(t *testing.T) {
	withEgress(t, egressProxy, claudeAuthAuto)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-real")
	t.Setenv("ONCTL_GITHUB_TOKEN", "")
	t.Setenv("ONCTL_ADO_PAT", "ado-pat-real")
	const repo = "https://ado.internal/DefaultCollection/proj/_git/web"
	var o boxrun.Options

	require.NoError(t, applyEgress(&o, []string{repo}, ""))

	assert.Equal(t, map[string]string{"anthropic": "sk-ant-oat01-real", "azuredevops": "ado-pat-real"}, o.Spec.EgressSecrets)
	assert.NotContains(t, o.Env, "GH_TOKEN", "no GitHub repository, no gh")
	require.Len(t, o.Spec.EgressAllow, 2)
	assert.Equal(t, map[string]any{"host": "ado.internal", "azure_devops_repos": []string{"DefaultCollection/proj/web"},
		"inject": map[string]any{"basic_user": "pat", "from_secret": "azuredevops"}}, o.Spec.EgressAllow[1])
	require.Len(t, o.Args, 2)
	assert.Contains(t, o.Args[1], "https://ado.internal/DefaultCollection/proj/_apis/git/repositories/web")

	// AZURE_DEVOPS_EXT_PAT, az devops' own, does too.
	t.Setenv("ONCTL_ADO_PAT", "")
	t.Setenv("AZURE_DEVOPS_EXT_PAT", "az-pat")
	o = boxrun.Options{}
	require.NoError(t, applyEgress(&o, []string{repo}, ""))
	assert.Equal(t, "az-pat", o.Spec.EgressSecrets["azuredevops"])
}

// An unattended run on an Azure DevOps repository: no GitHub token asked
// for, and the PAT for the proxy. Without --egress there is no proxy to
// hold it, so this terminal's login goes on the box, as GitHub's does.
func TestTaskOnAzureDevOps(t *testing.T) {
	withTaskRun(t)
	withEgress(t, egressProxy, claudeAuthAuto)
	t.Setenv("ONCTL_GITHUB_TOKEN", "")
	t.Setenv("ONCTL_ADO_PAT", "ado-pat-real")
	const repo = "https://ado.internal/DefaultCollection/proj/_git/web"
	claudeRepos, claudeTask = []string{repo}, "fix the login bug"

	o, task, err := repoRun(claudeCmd, nil)
	require.NoError(t, err)
	require.NotNil(t, task)
	assert.Equal(t, []string{repo}, o.Repos)
	assert.Contains(t, o.Box, "web")
	assert.Equal(t, "ado-pat-real", o.Spec.EgressSecrets["azuredevops"])
	assert.NotContains(t, o.Spec.EgressSecrets, "github")
	assert.NotContains(t, task.Env, "ado-pat-real")
	assert.Contains(t, task.Prompt, "a clone of "+repo)

	assert.Nil(t, o.AzureDevOps, "with --egress the PAT isn't put on the box")

	claudeEgress = ""
	o, task, err = repoRun(claudeCmd, nil)
	require.NoError(t, err)
	assert.Equal(t, &boxrun.AzureDevOpsLogin{Repos: []string{repo}, Token: "ado-pat-real"}, o.AzureDevOps)
	assert.Equal(t, boxrun.GitHubOff, o.GitHub, "no GitHub repository, no GitHub token")
	assert.NotContains(t, strings.Join(task.Args, " ")+task.Env+task.Prompt, "ado-pat-real")

	// No login anywhere: refused before a box is made.
	t.Setenv("ONCTL_ADO_PAT", "")
	t.Setenv("AZURE_DEVOPS_EXT_PAT", "")
	_, _, err = repoRun(claudeCmd, nil)
	assert.ErrorContains(t, err, "ONCTL_ADO_PAT")
	t.Setenv("ONCTL_ADO_PAT", "ado-pat-real")

	claudeEgress, claudeIssue = egressProxy, 3
	t.Cleanup(func() { claudeIssue = 0 })
	_, _, err = repoRun(claudeCmd, nil)
	assert.ErrorContains(t, err, "GitHub repositories only")
}

// A repository on each forge: the GitHub token applyEgress is given must
// not be sent to Azure DevOps as its PAT.
func TestApplyEgressKeepsTheForgesTokensApart(t *testing.T) {
	withEgress(t, egressProxy, claudeAuthAuto)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-real")
	t.Setenv("ONCTL_ADO_PAT", "ado-pat-real")
	var o boxrun.Options
	require.NoError(t, applyEgress(&o, []string{"o/r", "https://ado.internal/c/proj/_git/web"}, "github_pat_given"))
	assert.Equal(t, "github_pat_given", o.Spec.EgressSecrets["github"])
	assert.Equal(t, "ado-pat-real", o.Spec.EgressSecrets["azuredevops"])
}
