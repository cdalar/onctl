package cmd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/cloud"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestClaudeSetupScriptInstallsOnlyWhatIsMissing: on the claude-agent
// image everything is there and apt must not run; elsewhere the missing
// tools are installed in one go.
// TestVMClaudeImage: a VM for Claude boots the provider's default image,
// except on ac, which can run the box image with everything baked in --
// the point of the ac default is that nothing gets installed on first use.
func TestVMClaudeImage(t *testing.T) {
	saved := provider
	t.Cleanup(func() { provider = saved })
	provider = &cloud.ProviderAC{}
	assert.Equal(t, acClaudeImage, vmClaudeImage())
	assert.True(t, strings.HasPrefix(acClaudeImage, "ghcr.io/"), "ac needs an OCI image reference, got %q", acClaudeImage)
	provider = &cloud.ProviderHetzner{}
	assert.Equal(t, "", vmClaudeImage(), "a cloud VM takes its provider's configured image")
	assert.False(t, onAC())
}

// TestGoImage: a project with a go.mod gets the Go image wherever the
// default is claude-agent (a box, or ac's ghcr one), so Claude can build
// and test it without installing Go on a small box first. A cloud VM's
// image ("" or one asked for) has no Go counterpart and is kept.
func TestGoImage(t *testing.T) {
	assert.Equal(t, "claude-agent-go", goImage(claudeDefaultImage))
	assert.Equal(t, "ghcr.io/boxctl-io/claude-agent-go:latest", goImage(acClaudeImage))
	assert.Equal(t, "", goImage(""))
	assert.Equal(t, "ubuntu-24.04", goImage("ubuntu-24.04"))
}

// TestProjectHasGoMod: the go.mod is looked for where the project comes
// from -- the local project, or with --repo the repository on GitHub,
// never the directory onctl happens to run in.
func TestProjectHasGoMod(t *testing.T) {
	savedProject, savedRepos, savedAsk := claudeProject, claudeRepos, repoHasGoMod
	t.Cleanup(func() { claudeProject, claudeRepos, repoHasGoMod = savedProject, savedRepos, savedAsk })
	var asked []string
	repoHasGoMod = func(_ context.Context, repo string) bool {
		asked = append(asked, repo)
		return repo == "acme/api"
	}

	goDir, plainDir := t.TempDir(), t.TempDir()
	assert.NoError(t, os.WriteFile(filepath.Join(goDir, "go.mod"), []byte("module x\n"), 0o600))
	claudeProject = goDir
	assert.True(t, projectHasGoMod(context.Background()))
	claudeProject = plainDir
	assert.False(t, projectHasGoMod(context.Background()))
	assert.Empty(t, asked, "a local project isn't looked up on GitHub")

	claudeProject = goDir // --repo wins over the local project
	claudeRepos = []string{"acme/web"}
	assert.False(t, projectHasGoMod(context.Background()))
	claudeRepos = []string{"acme/api.git"}
	assert.True(t, projectHasGoMod(context.Background()))
	assert.Equal(t, []string{"acme/web", "acme/api"}, asked)
	// Of several repositories, one with a go.mod is enough.
	claudeRepos = []string{"acme/web", "acme/api"}
	assert.True(t, projectHasGoMod(context.Background()))
}

func TestClaudeSetupScriptInstallsOnlyWhatIsMissing(t *testing.T) {
	run := func(t *testing.T, tools ...string) string {
		bin := t.TempDir()
		for _, name := range append(tools, "claude") {
			write(t, filepath.Join(bin, name), "#!/bin/sh\n")
			if err := os.Chmod(filepath.Join(bin, name), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		write(t, filepath.Join(bin, "apt-get"), "#!/bin/sh\necho \"apt-get $*\" >>\"$LOG\"\n")
		if err := os.Chmod(filepath.Join(bin, "apt-get"), 0o755); err != nil {
			t.Fatal(err)
		}
		log := filepath.Join(t.TempDir(), "log")
		c := exec.Command("sh", "-c", boxrun.Claude.SetupScript(mux))
		// Only the stubs: the machine's own git and curl must not count.
		c.Env = []string{"PATH=" + bin, "HOME=" + t.TempDir(), "LOG=" + log}
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		got, _ := os.ReadFile(log)
		return string(got)
	}
	if got := run(t, "tmux", "git", "curl", "jq"); got != "" {
		t.Errorf("apt ran with everything installed: %q", got)
	}
	if got := run(t, "tmux"); !strings.Contains(got, "install -y -qq git curl jq") {
		t.Errorf("git, curl and jq not installed: %q", got)
	}
}

// TestRequireBoxes: a command only the boxes service can serve must say
// which provider it is on and how to switch, instead of calling an API
// that isn't there.
func TestRequireBoxes(t *testing.T) {
	withProvider(t, &cloud.ProviderHetzner{})
	orig := cloudProvider
	t.Cleanup(func() { cloudProvider = orig })
	cloudProvider = "hetzner"
	client, err := requireBoxes("exec")
	assert.Nil(t, client)
	require.Error(t, err)
	assert.ErrorIs(t, err, box.ErrUnsupported)
	assert.Contains(t, err.Error(), "hetzner")
	assert.Contains(t, err.Error(), "-p boxes")

	service := &cloud.ProviderBoxes{Client: boxesapi.New("http://example.invalid", "t")}
	withProvider(t, service)
	client, err = requireBoxes("exec")
	require.NoError(t, err)
	assert.Same(t, service.Client, client)
}
