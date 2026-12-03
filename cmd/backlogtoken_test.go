package cmd

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gitHelper makes git's only credential helper one that answers with
// password (none: no answer), as gh's, the Keychain's or libsecret's do.
func gitHelper(t *testing.T, password string) {
	t.Helper()
	dir := t.TempDir()
	helper := filepath.Join(dir, "helper.sh")
	body := "#!/bin/sh\ncat >/dev/null\n"
	if password != "" {
		body += "echo username=x-access-token\necho password=" + password + "\n"
	}
	require.NoError(t, os.WriteFile(helper, []byte(body), 0o700))
	config := filepath.Join(dir, "gitconfig")
	require.NoError(t, os.WriteFile(config, []byte("[credential]\n\thelper =\n\thelper = "+helper+"\n"), 0o600))
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("ONCTL_GITHUB_TOKEN", "")
}

// The backlog's runs push with the token git already pushes to github.com
// with, wherever git keeps it -- nothing to give onctl on a new machine.
func TestBacklogTokenFromGit(t *testing.T) {
	gitHelper(t, "gho_fromgit0123456789")
	token, err := savedBacklogToken()
	require.NoError(t, err)
	assert.Equal(t, "gho_fromgit0123456789", token)

	t.Setenv("ONCTL_GITHUB_TOKEN", "github_pat_fromenv0123456789")
	token, _ = savedBacklogToken()
	assert.Equal(t, "github_pat_fromenv0123456789", token, "ONCTL_GITHUB_TOKEN still wins")
}

// With nothing in git it doesn't ask -- that would hang the tui -- it
// says there's none, and the saved token or the prompt comes next.
func TestBacklogTokenGitHasNone(t *testing.T) {
	gitHelper(t, "")
	start := time.Now()
	assert.Empty(t, gitGitHubToken())
	assert.Less(t, time.Since(start), 5*time.Second)
}
