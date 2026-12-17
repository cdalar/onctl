package cmd

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/cdalar/onctl/pkg/forge"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func withAzureLogins(t *testing.T, git, az string) {
	t.Helper()
	for _, v := range azurePATVars {
		t.Setenv(v, "")
	}
	savedGit, savedAz := gitStoredPassword, azAccessToken
	t.Cleanup(func() { gitStoredPassword, azAccessToken = savedGit, savedAz })
	gitStoredPassword = func(string) string { return git }
	azAccessToken = func() string { return az }
}

// The login this terminal already has is used: the environment's, else
// git's, else az's -- which is Azure DevOps Services' only, so a server
// of your own never gets it, as no host gets another's.
func TestAzureDevOpsLogin(t *testing.T) {
	const cloud, server = "https://dev.azure.com/acme/p/_git/r", "https://ado.internal/c/p/_git/r"
	got := func(urls ...string) string { pat, from := azureDevOpsLogin(urls...); return pat + "|" + from }

	withAzureLogins(t, "git-pat", "az-token")
	assert.Equal(t, "git-pat|git's login", got(server))
	assert.Equal(t, "|", got(server, cloud), "one host's login isn't given to another")

	withAzureLogins(t, "", "az-token")
	assert.Equal(t, "az-token|az login", got(cloud))
	assert.Equal(t, "|", got(server), "az's token never goes to another server")
	assert.Equal(t, "|", got("https://dev.azure.com.evil.example/c/p/_git/r"))

	t.Setenv("ONCTL_ADO_PAT", "env-pat")
	assert.Equal(t, "env-pat|ONCTL_ADO_PAT", got(server, cloud))
}

// Under the tui nothing asks for a PAT on the terminal it draws on.
func TestAzureDevOpsPATNeverAsksUnderTheTUI(t *testing.T) {
	withAzureLogins(t, "", "")
	tuiOnScreen.Store(true)
	t.Cleanup(func() { tuiOnScreen.Store(false) })
	_, err := azureDevOpsPAT("listing projects", "https://ado.internal/c")
	assert.ErrorContains(t, err, "ONCTL_ADO_PAT")
}

// Settings' Azure DevOps rows: the collections typed are checked, written
// beside what onctl.yaml has, used to find projects, and the login tried
// on them; the login itself is never shown or written.
func TestTUISettingsAzureDevOps(t *testing.T) {
	path := withAgentConfig(t)
	withAzureLogins(t, "git-secret", "")
	t.Setenv(envAzureCollections, "")
	saved := listAzureRepos
	t.Cleanup(func() { listAzureRepos = saved })
	listAzureRepos = func(_ context.Context, c string) ([]forge.AzureRepo, error) {
		if c == "https://down.internal/C" {
			return nil, errors.New("connection refused")
		}
		return []forge.AzureRepo{{Name: "web"}}, nil
	}
	m := listed(t, tuiFixture(), 160, 40)
	_ = m.openView(settingsView)
	for m.currentRow().key != azureSetting {
		m, _ = press(t, m, "j")
	}
	m, _ = press(t, m, "enter")
	m = typeIn(t, m, "https://ado.internal/c/p/_git/r")
	m, _ = press(t, m, "enter")
	assert.True(t, m.flashErr, "a repository's URL isn't a collection's")
	m = ack(t, m)
	assert.Empty(t, azureFileCollections())

	m, _ = press(t, m, "enter")
	m = typeIn(t, m, "https://ado.internal/C/, https://dev.azure.com/acme")
	m, _ = press(t, m, "enter")
	want := []string{"https://ado.internal/C", "https://dev.azure.com/acme"}
	assert.Equal(t, want, azureCollections(), "what finds projects reads what Settings wrote")
	assert.Regexp(t, `Azure DevOps\s+https://ado.internal/C, https://dev.azure.com/acme\s+onctl.yaml`, m.View())
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(b), "# datacenter location", "the file's comments stay")
	assert.NotContains(t, string(b)+m.View(), "git-secret")

	assert.Equal(t, tuiFlashMsg{text: "https://ado.internal/C: signed in with git's login, 1 repo"}, checkAzureLogin(want[:1])())
	assert.Equal(t, tuiFlashMsg{text: "https://down.internal/C: connection refused", isErr: true}, checkAzureLogin([]string{"https://down.internal/C"})())

	require.NoError(t, saveAzureCollections(nil))
	assert.Empty(t, azureCollections())
}
