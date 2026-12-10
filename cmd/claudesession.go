package cmd

import (
	"errors"
	"fmt"
	"os"
	"strings"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

type workspace = boxrun.Workspace

// workspaceAttachHint is the command that comes back to this workspace.
func workspaceAttachHint(s workspace, box string) string {
	hint := "onctl claude --box " + box
	if s.Name != "" {
		hint += " --workspace " + s.Name
	}
	return hint
}

// --- Claude credentials ---------------------------------------------------

// Claude auth modes, by --claude-auth.
const (
	claudeAuthAuto   = "auto"    // token if one is saved, else login
	claudeAuthToken  = "token"   // the token `onctl claude login` saved
	claudeAuthLogin  = "login"   // Claude's own /login on the box
	claudeAuthAPIKey = "api-key" // ANTHROPIC_API_KEY from here
)

// claudeEnv is what this session's Claude gets in its environment, as a
// sourceable file, plus the API key it was given (for pre-approving it),
// or nothing for login mode.
func claudeEnv(mode string) (env, apiKey string, err error) {
	name, value, err := claudeCredential(mode)
	if err != nil {
		return "", "", err
	}
	if name == "" {
		if mode == claudeAuthAuto {
			fmt.Fprintln(os.Stderr, "No saved Claude token, so log in on the box with /login. Run onctl claude login once to skip that on every box.")
		}
		return "", "", nil
	}
	env = "export " + name + "=" + shellQuote(value) + "\n"
	if name == claudeAPIKeyVar {
		return env, value, nil
	}
	return env, "", nil
}

const (
	claudeTokenVar  = "CLAUDE_CODE_OAUTH_TOKEN"
	claudeAPIKeyVar = "ANTHROPIC_API_KEY"
)

// claudeCredential is the variable Claude logs in with (claudeTokenVar or
// claudeAPIKeyVar) and its value, by --claude-auth; "" for /login.
func claudeCredential(mode string) (name, value string, err error) {
	switch mode {
	case claudeAuthAuto, claudeAuthToken:
		token, err := boxrun.LoadClaudeToken()
		if err != nil {
			return "", "", err
		}
		if token == "" {
			if mode == claudeAuthToken {
				return "", "", errors.New("no saved Claude token -- run onctl claude login first")
			}
			return "", "", nil
		}
		return claudeTokenVar, token, nil
	case claudeAuthAPIKey:
		key := strings.TrimSpace(os.Getenv(claudeAPIKeyVar))
		if key == "" {
			return "", "", errors.New("--claude-auth api-key needs ANTHROPIC_API_KEY set here")
		}
		return claudeAPIKeyVar, key, nil
	case claudeAuthLogin:
		return "", "", nil
	}
	return "", "", fmt.Errorf("--claude-auth must be %s, %s, %s or %s", claudeAuthAuto, claudeAuthToken, claudeAuthLogin, claudeAuthAPIKey)
}
