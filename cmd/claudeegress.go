package cmd

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/cdalar/onctl/pkg/cloud"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"golang.org/x/term"
)

// --egress proxy: Claude on an fc microVM that reaches only sandbox-proxy
// on the host (see FCEgressProxy). The credentials stay here: Claude and
// gh on the VM get placeholders, and the proxy puts the real ones on
// their requests -- Claude's for api.anthropic.com, the GitHub token for
// the run's repositories only.

const egressProxy = "proxy"

var claudeEgress string

// Placeholders the VM gets for its credentials, shaped like the real ones
// in case a client checks; the proxy replaces them on the way out.
const (
	egressTokenPlaceholder  = "sk-ant-oat01-proxy-injected"
	egressAPIKeyPlaceholder = "sk-ant-api03-proxy-injected"
	egressGHPlaceholder     = "proxy-injected"
)

// egressGitHubNote is appended to Claude's system prompt on a VM that
// reaches GitHub: sandbox-proxy refuses GitHub's GraphQL API (a request
// there names its repository in the body, where the proxy can't check
// it), so gh pr and gh issue fail, and Claude is pointed at the REST API,
// which the proxy scopes to the run's repositories.
const egressGitHubNote = "GitHub is reached here through a proxy that refuses GitHub's GraphQL API, so gh commands that use it (gh pr, gh issue, gh repo view and others) fail with a 403. " +
	"Use the REST API through gh api instead, also where you are told to run one of those commands: " +
	"gh api repos/OWNER/REPO/pulls/N to read a pull request, " +
	"gh api repos/OWNER/REPO/issues/N/comments -f body='...' to comment on a pull request or an issue, " +
	"gh api repos/OWNER/REPO/pulls -f title='...' -f head=BRANCH -f base=BASE -F body=@FILE to open a pull request."

func init() {
	claudeCmd.Flags().StringVar(&claudeEgress, "egress", "", "proxy: on -p fc, the VM reaches only the host's sandbox-proxy, which adds Claude's and GitHub's credentials -- they never reach the VM")
}

// applyEgress makes o's run --egress proxy's: a new fc VM confined to the
// proxy, with rules that give Claude its login and the repositories in
// repos (owner/name) the GitHub token, and placeholders for both in the
// VM's environment. token is the GitHub token, asked for if "". Without
// --egress it does nothing.
func applyEgress(o *boxrun.Options, repos []string, token string) error {
	if claudeEgress == "" {
		return nil
	}
	if claudeEgress != egressProxy {
		return fmt.Errorf("--egress must be %s", egressProxy)
	}
	if _, ok := provider.(*cloud.ProviderFC); !ok {
		return fmt.Errorf("--egress proxy needs -p fc (%s has no egress proxy)", cloudProvider)
	}
	if o.GitHubSet && o.GitHub != boxrun.GitHubOff {
		return fmt.Errorf("--egress proxy keeps the GitHub token here, for the proxy: leave out --github %s", o.GitHub)
	}
	rules, secrets := []map[string]any{}, map[string]string{}
	var name, value string
	var err error
	if claudeLLM == nil {
		if name, value, err = claudeCredential(claudeAuth); err != nil {
			return err
		}
	} else {
		rule, err := claudeLLM.egressRule()
		if err != nil {
			return err
		}
		rules = append(rules, rule)
		if claudeLLM.Key != "" {
			secrets["llm"] = claudeLLM.Key
		}
		o.Env, o.APIKey = claudeLLM.env(""), ""
	}
	switch {
	case claudeLLM != nil:
	case name == claudeTokenVar:
		rules = append(rules, map[string]any{"host": "api.anthropic.com",
			"inject": map[string]any{"header": "Authorization", "prefix": "Bearer ", "from_secret": "anthropic"}})
		o.Env, o.APIKey = "export "+claudeTokenVar+"="+egressTokenPlaceholder+"\n", ""
	case name == claudeAPIKeyVar:
		rules = append(rules, map[string]any{"host": "api.anthropic.com",
			"inject": map[string]any{"header": "x-api-key", "from_secret": "anthropic"}})
		o.Env, o.APIKey = "export "+claudeAPIKeyVar+"="+egressAPIKeyPlaceholder+"\n", egressAPIKeyPlaceholder
	default:
		return errors.New("--egress proxy needs Claude's login here, not /login on the box: run onctl claude login once, or use --claude-auth api-key")
	}
	if claudeLLM == nil {
		secrets["anthropic"] = value
	}

	box := o.Box
	if box == "" {
		box = "The box"
	}
	if gh := githubRepos(repos); len(gh) > 0 {
		if token == "" {
			if token, err = githubToken(box, strings.Join(gh, ", ")); err != nil {
				return err
			}
		}
		secrets["github"] = token
		rules = append(rules,
			map[string]any{"host": "api.github.com", "github_repos": gh,
				"inject": map[string]any{"header": "Authorization", "prefix": "Bearer ", "from_secret": "github"}},
			map[string]any{"host": "github.com", "github_repos": gh,
				"inject": map[string]any{"basic_user": "x-access-token", "from_secret": "github"}})
		o.Env += "export GH_TOKEN=" + egressGHPlaceholder + "\n"
		instruct(o, egressGitHubNote)
	}
	if ado := azureDevOpsRepos(repos); len(ado) > 0 {
		pat, err := azureDevOpsPAT(box, strings.Join(ado, ", "))
		if err != nil {
			return err
		}
		secrets["azuredevops"] = pat
		// One rule per host, naming its repositories.
		var hosts []string
		byHost := map[string][]string{}
		for _, r := range ado {
			host, p := boxrun.AzureDevOpsRule(r)
			if _, ok := byHost[host]; !ok {
				hosts = append(hosts, host)
			}
			byHost[host] = append(byHost[host], p)
		}
		for _, h := range hosts {
			rules = append(rules, map[string]any{"host": h, "azure_devops_repos": byHost[h],
				"inject": map[string]any{"basic_user": "pat", "from_secret": "azuredevops"}})
		}
		instruct(o, azureDevOpsNote(ado))
	}
	// sandbox-proxy keeps one rule per host: a second would replace the
	// first, credentials and all.
	for i, r := range rules {
		for _, other := range rules[:i] {
			if strings.EqualFold(fmt.Sprint(r["host"]), fmt.Sprint(other["host"])) {
				return fmt.Errorf("--egress proxy can't tell the LLM server and the repositories apart when both are on %s: give one of them another host name", r["host"])
			}
		}
	}
	o.GitHub = boxrun.GitHubOff
	o.Spec.EgressProxy, o.Spec.EgressAllow, o.Spec.EgressSecrets = true, rules, secrets
	if o.Progress != nil {
		where := "no repository"
		if len(repos) > 0 {
			where = strings.Join(repos, ", ") + " only"
		}
		llm := "adds Claude's login"
		if claudeLLM != nil {
			llm = "reaches the LLM at " + claudeLLM.Base
		}
		_, _ = fmt.Fprintf(o.Progress, "Egress proxy: the VM reaches only sandbox-proxy, which %s and reaches %s; the credentials stay on this host.\n", llm, where)
	}
	return nil
}

// egressRepos is the repository a project run's VM may reach: the
// project's origin on GitHub or Azure DevOps, if it has one.
func egressRepos(dir string) []string {
	if repo := boxrun.ProjectRepo(dir); repo != "" {
		return []string{repo}
	}
	return nil
}

// claudeRunEnv is claudeEnv for the run, or nothing with --egress, whose
// Claude gets a placeholder instead (applyEgress).
func claudeRunEnv() (env, apiKey string, err error) {
	if claudeLLM != nil {
		return claudeLLM.env(claudeLLM.boxKey()), "", nil
	}
	if claudeEgress != "" {
		return "", "", nil
	}
	return claudeEnv(claudeAuth)
}

// azureDevOpsRepos is the repositories of repos on Azure DevOps.
func azureDevOpsRepos(repos []string) []string {
	var ado []string
	for _, r := range repos {
		if boxrun.IsAzureDevOps(r) {
			ado = append(ado, r)
		}
	}
	return ado
}

// azureDevOpsPAT is the personal access token sandbox-proxy adds to the
// box's Azure DevOps requests: ONCTL_ADO_PAT, AZURE_DEVOPS_EXT_PAT (the az
// devops CLI's), or asked for. It stays on this host.
func azureDevOpsPAT(box, repos string) (string, error) {
	for _, v := range []string{"ONCTL_ADO_PAT", "AZURE_DEVOPS_EXT_PAT"} {
		if pat := strings.TrimSpace(os.Getenv(v)); pat != "" {
			return pat, nil
		}
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("%s needs an Azure DevOps personal access token: set ONCTL_ADO_PAT", box)
	}
	fmt.Fprintf(os.Stderr, "%s needs an Azure DevOps personal access token for %s. It stays on this host:\n", box, repos)
	fmt.Fprintf(os.Stderr, "sandbox-proxy adds it to the box's requests. Give it the Code (read & write) scope and an expiry.\nPAT: ")
	raw, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	pat := strings.TrimSpace(string(raw))
	if pat == "" {
		return "", errors.New("no PAT given")
	}
	return pat, nil
}

// azureDevOpsNote is appended to Claude's system prompt on a VM that
// reaches Azure DevOps repositories: gh is GitHub's, so Claude is pointed
// at Azure DevOps' REST API, with curl, through the proxy that adds the
// PAT -- and only for the repository by name, which is all the proxy
// allows.
func azureDevOpsNote(repos []string) string {
	var apis []string
	for _, r := range repos {
		apis = append(apis, r+" (API: "+azureDevOpsAPI(r)+")")
	}
	return "These repositories are on Azure DevOps, not GitHub: " + strings.Join(apis, ", ") + ". " +
		"gh doesn't work for them. Use Azure DevOps' REST API with curl; a proxy adds the credentials, so send none. " +
		"Always name the repository by name as in the API URL above, never by its ID: the proxy allows only those paths. " +
		"With API standing for the repository's API URL: " +
		"curl -s 'API/pullrequests?api-version=7.0&searchCriteria.sourceRefName=refs/heads/BRANCH' finds a pull request; " +
		"curl -s 'API/pullRequests/N?api-version=7.0' reads one and 'API/pullRequests/N/threads?api-version=7.0' its comments; " +
		"curl -s -X POST -H 'Content-Type: application/json' -d '{\"comments\":[{\"content\":\"...\"}]}' 'API/pullRequests/N/threads?api-version=7.0' comments on one; " +
		"curl -s -X POST -H 'Content-Type: application/json' -d '{\"sourceRefName\":\"refs/heads/BRANCH\",\"targetRefName\":\"refs/heads/BASE\",\"title\":\"...\",\"description\":\"...\"}' 'API/pullrequests?api-version=7.0' opens one."
}

// azureDevOpsAPI is the REST API URL of an Azure DevOps repository's URL:
// https://host/collection/project/_apis/git/repositories/repo.
func azureDevOpsAPI(repo string) string {
	base, name, _ := strings.Cut(repo, "/_git/")
	return base + "/_apis/git/repositories/" + name
}
