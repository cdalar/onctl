package cmd

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	boxrun "github.com/cdalar/onctl/pkg/run"
	"golang.org/x/term"
	"gopkg.in/yaml.v3"
)

// Azure DevOps' login and collections: this terminal's login, found the
// way git here finds it, and the collections projects are looked for in,
// which the tui's Settings writes.

// azurePATVars are the variables a personal access token is read from:
// onctl's, and the az devops CLI's.
var azurePATVars = []string{"ONCTL_ADO_PAT", "AZURE_DEVOPS_EXT_PAT"}

// envAzureCollections names collections on top of onctl.yaml's.
const envAzureCollections = "ONCTL_ADO_COLLECTIONS"

// tuiOnScreen is set while the tui has the terminal: nothing may ask for
// a password on it then.
var tuiOnScreen atomic.Bool

// azureDevOpsPAT is the token for the Azure DevOps repositories (or
// collection) at urls: this terminal's login (azureDevOpsLogin), or
// asked for. who needs it, for what's said.
func azureDevOpsPAT(who string, urls ...string) (string, error) {
	if pat, _ := azureDevOpsLogin(urls...); pat != "" {
		return pat, nil
	}
	if tuiOnScreen.Load() || !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("%s needs an Azure DevOps login: set ONCTL_ADO_PAT to a personal access token, or sign git in to %s", who, strings.Join(urls, ", "))
	}
	fmt.Fprintf(os.Stderr, "%s needs an Azure DevOps personal access token for %s (no login for it in this terminal).\n", who, strings.Join(urls, ", "))
	fmt.Fprintf(os.Stderr, "Give it the Code (read & write) scope and an expiry.\nPAT: ")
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

// azureDevOpsLogin is this terminal's login for urls and where it came
// from, "" without one: a PAT in the environment, else the one git has
// stored for the host, else az's. The last two are for one host only: a
// login found for one is never handed to another.
func azureDevOpsLogin(urls ...string) (pat, from string) {
	for _, v := range azurePATVars {
		if pat := strings.TrimSpace(os.Getenv(v)); pat != "" {
			return pat, v
		}
	}
	host := ""
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Host == "" || (host != "" && !strings.EqualFold(host, u.Host)) {
			return "", ""
		}
		host = u.Host
	}
	if host == "" {
		return "", ""
	}
	if pat := gitStoredPassword(urls[0]); pat != "" {
		return pat, "git's login"
	}
	if host := strings.ToLower(host); host == "dev.azure.com" || strings.HasSuffix(host, ".visualstudio.com") {
		if pat := azAccessToken(); pat != "" {
			return pat, "az login"
		}
	}
	return "", ""
}

// gitStoredPassword is what git here would send to rawURL without asking
// anyone, "" for nothing. A variable for tests, which keep away from the
// developer's keychain.
var gitStoredPassword = func(rawURL string) string {
	if strings.ContainsAny(rawURL, "\r\n") {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-c", "core.askPass=", "credential", "fill")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "GIT_ASKPASS=", "SSH_ASKPASS=")
	cmd.Stdin = strings.NewReader("url=" + rawURL + "\n\n")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if p, ok := strings.CutPrefix(line, "password="); ok {
			return strings.TrimSpace(p)
		}
	}
	return ""
}

// azAccessToken is az login's token for Azure DevOps Services (its
// resource ID there is the same for everyone), good for about an hour. A
// variable for tests.
var azAccessToken = func() string {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "az", "account", "get-access-token",
		"--resource", "499b84ac-1321-427f-aa17-267b190a5798", "--query", "accessToken", "-o", "tsv").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// azureDevOpsOnBox gives o's box the login for the Azure DevOps
// repositories among repos, as --github store does GitHub's: pat, or with
// "" this terminal's. With --egress it does nothing: the proxy has it.
func azureDevOpsOnBox(o *boxrun.Options, repos []string, pat string) error {
	ado := azureDevOpsRepos(repos)
	if claudeEgress != "" || len(ado) == 0 {
		return nil
	}
	if pat == "" {
		who := o.Box
		if who == "" {
			who = "The box"
		}
		var err error
		if pat, err = azureDevOpsPAT(who, ado...); err != nil {
			return err
		}
	}
	o.AzureDevOps = &boxrun.AzureDevOpsLogin{Repos: ado, Token: pat}
	if len(ado) == len(repos) {
		o.GitHub = boxrun.GitHubOff // nothing there is GitHub's
	}
	instruct(o, azureDevOpsNote(ado, "curl and git are logged in to it here, so send no credentials yourself"))
	return nil
}

// azureFileCollections is onctl.yaml's azureDevOps.collections; none when
// the file or the section is missing.
func azureFileCollections() []string {
	path, err := agentConfigPath()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var f struct {
		AzureDevOps struct {
			Collections []string `yaml:"collections"`
		} `yaml:"azureDevOps"`
	}
	if yaml.Unmarshal(b, &f) != nil {
		return nil
	}
	return f.AzureDevOps.Collections
}

// parseAzureCollections checks the collections typed, comma-separated.
func parseAzureCollections(s string) ([]string, error) {
	var cs []string
	for _, c := range strings.Split(s, ",") {
		if c = strings.TrimRight(strings.TrimSpace(c), "/"); c == "" {
			continue
		}
		u, err := url.Parse(c)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.Path == "" || u.User != nil || u.RawQuery != "" || strings.Contains(u.Path, "/_git") {
			return nil, fmt.Errorf("%q isn't a collection's URL: https://dev.azure.com/org, or https://server/collection", c)
		}
		cs = append(cs, c)
	}
	return cs, nil
}

// saveAzureCollections writes cs into onctl.yaml, none removing them.
func saveAzureCollections(cs []string) error {
	return editConfigSection("azureDevOps", "---- Projects on Azure DevOps (the tui's Settings) ----", len(cs) == 0, func(m *yaml.Node) {
		if len(cs) == 0 {
			setMapping(m, "collections", "")
			return
		}
		setMapping(m, "collections", "-") // its place, then the list
		list := mappingValue(m, "collections")
		*list = yaml.Node{Kind: yaml.SequenceNode}
		for _, c := range cs {
			list.Content = append(list.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: c})
		}
	})
}

// checkAzureCollections signs in to each collection and counts its
// repositories: what tells a wrong URL, login or certificate apart here,
// rather than as a project that isn't listed.
func checkAzureCollections(ctx context.Context, cs []string) (said string, ok bool) {
	ok = true
	var lines []string
	for _, c := range cs {
		repos, err := listAzureRepos(ctx, c)
		if err != nil {
			ok = false
			lines = append(lines, c+": "+err.Error())
			continue
		}
		_, from := azureDevOpsLogin(c)
		lines = append(lines, fmt.Sprintf("%s: signed in with %s, %s", c, from, plural(len(repos), "repo")))
	}
	return strings.Join(lines, "; "), ok
}
