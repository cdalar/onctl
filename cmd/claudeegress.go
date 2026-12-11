package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/cdalar/onctl/pkg/cloud"
	boxrun "github.com/cdalar/onctl/pkg/run"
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
	name, value, err := claudeCredential(claudeAuth)
	if err != nil {
		return err
	}
	rules, secrets := []map[string]any{}, map[string]string{}
	switch name {
	case claudeTokenVar:
		rules = append(rules, map[string]any{"host": "api.anthropic.com",
			"inject": map[string]any{"header": "Authorization", "prefix": "Bearer ", "from_secret": "anthropic"}})
		o.Env, o.APIKey = "export "+claudeTokenVar+"="+egressTokenPlaceholder+"\n", ""
	case claudeAPIKeyVar:
		rules = append(rules, map[string]any{"host": "api.anthropic.com",
			"inject": map[string]any{"header": "x-api-key", "from_secret": "anthropic"}})
		o.Env, o.APIKey = "export "+claudeAPIKeyVar+"="+egressAPIKeyPlaceholder+"\n", egressAPIKeyPlaceholder
	default:
		return errors.New("--egress proxy needs Claude's login here, not /login on the box: run onctl claude login once, or use --claude-auth api-key")
	}
	secrets["anthropic"] = value

	if len(repos) > 0 {
		box := o.Box
		if box == "" {
			box = "The box"
		}
		if token == "" {
			if token, err = githubToken(box, strings.Join(repos, ", ")); err != nil {
				return err
			}
		}
		secrets["github"] = token
		rules = append(rules,
			map[string]any{"host": "api.github.com", "github_repos": repos,
				"inject": map[string]any{"header": "Authorization", "prefix": "Bearer ", "from_secret": "github"}},
			map[string]any{"host": "github.com", "github_repos": repos,
				"inject": map[string]any{"basic_user": "x-access-token", "from_secret": "github"}})
		o.Env += "export GH_TOKEN=" + egressGHPlaceholder + "\n"
		o.Args = append(o.Args, "--append-system-prompt", egressGitHubNote)
	}
	o.GitHub = boxrun.GitHubOff
	o.Spec.EgressProxy, o.Spec.EgressAllow, o.Spec.EgressSecrets = true, rules, secrets
	if o.Progress != nil {
		where := "no GitHub repository"
		if len(repos) > 0 {
			where = "GitHub for " + strings.Join(repos, ", ") + " only"
		}
		_, _ = fmt.Fprintf(o.Progress, "Egress proxy: the VM reaches only sandbox-proxy, which adds Claude's login and reaches %s; the credentials stay on this host.\n", where)
	}
	return nil
}

// egressRepos is the repository a project run's VM may reach GitHub for:
// the project's origin on GitHub, if it has one.
func egressRepos(dir string) []string {
	if repo := boxrun.GitHubRepo(dir); repo != "" {
		return []string{repo}
	}
	return nil
}

// claudeRunEnv is claudeEnv for the run, or nothing with --egress, whose
// Claude gets a placeholder instead (applyEgress).
func claudeRunEnv() (env, apiKey string, err error) {
	if claudeEgress != "" {
		return "", "", nil
	}
	return claudeEnv(claudeAuth)
}
