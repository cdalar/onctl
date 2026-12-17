package cmd

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Without --egress there is no proxy to keep a token off the box, so the
// box gets this terminal's: ONCTL_GITHUB_TOKEN, else gh's own login --
// not a token you have to make and paste first. With neither, and no
// terminal to ask on (a session the tui starts without you), it fails
// saying how to log in.
func TestGitHubTokenIsThisTerminals(t *testing.T) {
	prev := ghAuthToken
	t.Cleanup(func() { ghAuthToken = prev })
	gh := ""
	ghAuthToken = func() (string, error) {
		if gh == "" {
			return "", errors.New("not logged in")
		}
		return gh, nil
	}

	t.Setenv("ONCTL_GITHUB_TOKEN", "github_pat_env")
	gh = "gho_gh"
	got, err := githubToken("box", "o/r")
	require.NoError(t, err)
	assert.Equal(t, "github_pat_env", got, "ONCTL_GITHUB_TOKEN first")

	t.Setenv("ONCTL_GITHUB_TOKEN", "")
	got, err = githubToken("box", "o/r")
	require.NoError(t, err)
	assert.Equal(t, "gho_gh", got, "else gh's")

	gh = ""
	_, err = githubToken("box", "o/r") // go test's stdin is no terminal
	assert.ErrorContains(t, err, "gh auth login")
}
