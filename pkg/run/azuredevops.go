package run

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// AzureDevOpsLogin is an Azure DevOps token kept on the box for Repos,
// as GitHubStore keeps GitHub's: for a run without --egress proxy, whose
// proxy would add it instead.
type AzureDevOpsLogin struct {
	Repos []string // their URLs, as ParseRepo returns them
	Token string   // a personal access token, or git's or az's own
}

// StoreAzureDevOpsLogin sets git and curl on the box up to send l.Token
// to the hosts of l.Repos, and to no other: the runner and the agent use
// both as they are (TaskRunner.REST, FollowUpPrompt). It stays there
// until the box is destroyed.
func StoreAzureDevOpsLogin(ctx context.Context, box *SSH, l AzureDevOpsLogin) error {
	script, err := azureDevOpsLoginScript(l)
	if err != nil {
		return err
	}
	if err := box.Run(ctx, script, strings.NewReader(l.Token+"\n")); err != nil {
		return fmt.Errorf("storing the Azure DevOps login on %s: %w", box.Name, err)
	}
	return nil
}

// azureDevOpsLoginScript reads the token from stdin. git gets it as a
// header, not from .netrc: a server that also offers NTLM would have git
// try the token as a Windows password.
func azureDevOpsLoginScript(l AzureDevOpsLogin) (string, error) {
	if l.Token == "" || strings.ContainsAny(l.Token, " \t\r\n") {
		return "", errors.New("the Azure DevOps token is empty or has a space in it")
	}
	script := `set -e
umask 077
IFS= read -r t
touch ~/.netrc ~/.curlrc
grep -qx netrc-optional ~/.curlrc || echo netrc-optional >>~/.curlrc
b=$(printf 'pat:%s' "$t" | base64 | tr -d '\n')
`
	seen := map[string]bool{}
	for _, r := range l.Repos {
		u, err := url.Parse(r)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return "", fmt.Errorf("%q isn't an Azure DevOps repository's URL", r)
		}
		if seen[u.Host] {
			continue
		}
		seen[u.Host] = true
		machine := ShellQuote("machine " + u.Hostname() + " ")
		script += `{ grep -vF ` + machine + ` ~/.netrc || true; printf '%slogin pat password %s\n' ` + machine + ` "$t"; } >~/.netrc.new
mv ~/.netrc.new ~/.netrc
git config --global --replace-all ` + ShellQuote("http.https://"+u.Host+"/.extraHeader") + ` "Authorization: Basic $b"
`
	}
	return script, nil
}
