package cmd

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/cloud"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/cdalar/onctl/pkg/run/vm"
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
	provider = &cloud.ProviderFC{}
	assert.Equal(t, "", vmClaudeImage(), "a microVM takes its provider's configured image")
	assert.False(t, onAC())
}

// TestGoImage: a project with a go.mod gets the Go image wherever the
// default is claude-agent (a box, or ac's ghcr one), so Claude can build
// and test it without installing Go on a small box first. A cloud VM's
// image ("" or one asked for) has no Go counterpart and is kept.
func TestGoImage(t *testing.T) {
	assert.Equal(t, "claude-agent-go", goImage(claudeDefaultImage))
	assert.Equal(t, "ghcr.io/cdalar/claude-agent-go:latest", goImage(acClaudeImage))
	assert.Equal(t, "", goImage(""))
	assert.Equal(t, "ubuntu-24.04", goImage("ubuntu-24.04"))
}

// TestProjectHasGoMod: the go.mod is looked for where the project comes
// from -- the local project, or with --repo the repository on GitHub,
// never the directory onctl happens to run in.
func TestProjectHasGoMod(t *testing.T) {
	savedProject, savedRepos, savedAsk := claudeDir, claudeRepos, repoHasGoMod
	t.Cleanup(func() { claudeDir, claudeRepos, repoHasGoMod = savedProject, savedRepos, savedAsk })
	var asked []string
	repoHasGoMod = func(_ context.Context, repo string) bool {
		asked = append(asked, repo)
		return repo == "acme/api"
	}

	goDir, plainDir := t.TempDir(), t.TempDir()
	assert.NoError(t, os.WriteFile(filepath.Join(goDir, "go.mod"), []byte("module x\n"), 0o600))
	claudeDir = goDir
	assert.True(t, projectHasGoMod(context.Background()))
	claudeDir = plainDir
	assert.False(t, projectHasGoMod(context.Background()))
	assert.Empty(t, asked, "a local project isn't looked up on GitHub")

	claudeDir = goDir // --repo wins over the local project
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
	// bash: a Debian box has it; an Alpine one gets it, from apk.
	if got := run(t, "tmux", "git", "curl", "jq", "bash"); got != "" {
		t.Errorf("apt ran with everything installed: %q", got)
	}
	if got := run(t, "tmux", "bash"); !strings.Contains(got, "install -y -qq git curl jq") {
		t.Errorf("git, curl and jq not installed: %q", got)
	}
}

// TestRequireBoxes: a command only the boxes service can serve must say
// which provider it is on and how to switch, instead of calling an API
// that isn't there.
func TestRequireBoxes(t *testing.T) {
	withProvider(t, &cloud.ProviderFC{})
	orig := cloudProvider
	t.Cleanup(func() { cloudProvider = orig })
	cloudProvider = "fc"
	client, err := requireBoxes("exec")
	assert.Nil(t, client)
	require.Error(t, err)
	assert.ErrorIs(t, err, box.ErrUnsupported)
	assert.Contains(t, err.Error(), "fc")
	assert.Contains(t, err.Error(), "-p boxes")

	service := &cloud.ProviderBoxes{Client: boxesapi.New("http://example.invalid", "t")}
	withProvider(t, service)
	client, err = requireBoxes("exec")
	require.NoError(t, err)
	assert.Same(t, service.Client, client)
}

// The image Settings names for a provider is what a new agent's box there
// is made from, as it is: it's the user's own image, so it isn't swapped
// for the Go one, and it doesn't follow them to another provider, whose
// images are other ones. --image still beats it.
func TestBoxImageFromSettings(t *testing.T) {
	withAgentConfig(t)
	withProvider(t, &cloud.ProviderAC{})
	withCloudProvider(t, "ac")
	goMod := func() bool { return true }
	noGoMod := func() bool { return false }

	assert.Equal(t, acClaudeImage, boxImage(claudeDefaultImage, false, noGoMod))
	assert.Equal(t, acClaudeGoImage, boxImage(claudeDefaultImage, false, goMod))

	require.NoError(t, saveAgentSetting(agentImageKey("ac"), "ghcr.io/me/agent:1"))
	assert.Equal(t, "ghcr.io/me/agent:1", boxImage(claudeDefaultImage, false, goMod))
	assert.Equal(t, "other", boxImage("other", true, goMod), "--image wins")

	withProvider(t, nil)
	withCloudProvider(t, "boxes")
	assert.Empty(t, boxImage(claudeDefaultImage, false, noGoMod), "ac's image isn't boxes'")
}

// Settings' Agent image row writes the image for the provider in use,
// and empty goes back to the default.
func TestTUISettingsAgentImage(t *testing.T) {
	withAgentConfig(t)
	withProvider(t, &cloud.ProviderAC{})
	withCloudProvider(t, "ac")
	m := listed(t, tuiFixture(), 160, 40)
	v, from := imageRow.value(&m)
	assert.Contains(t, v, acClaudeImage)
	assert.Equal(t, "default", from)

	next, _ := m.saveSetting(imageSetting, " ghcr.io/me/agent:1 ")
	assert.Equal(t, "ghcr.io/me/agent:1", agentFileSettings()["acImage"])
	nm := next.(tuiModel)
	v, from = imageRow.value(&nm)
	assert.Equal(t, "ghcr.io/me/agent:1", v)
	assert.Equal(t, "onctl.yaml", from)

	_, _ = nm.saveSetting(imageSetting, "")
	assert.Empty(t, agentFileSettings()["acImage"], "empty is the default")
}

// The size Settings names for a provider is what a new agent's box there
// is made in, and it doesn't follow them to another provider, whose sizes
// are named another way. With none a box is medium, a microVM on fc, ch
// or ac 2 vCPUs and 8 GiB -- the 1 vCPU and 2 GiB `onctl create` makes
// is too small for a coding agent -- and a cloud VM the provider's own
// type. --size beats all of it.
func TestBoxSizeFromSettings(t *testing.T) {
	withAgentConfig(t)
	withProvider(t, nil)
	withCloudProvider(t, "fc")
	assert.Equal(t, "2vcpu-8192mb", boxSize("", false), "fc's default")

	require.NoError(t, saveAgentSetting(agentSizeKey("fc"), "4vcpu-16384mb"))
	assert.Equal(t, "4vcpu-16384mb", boxSize("", false))
	assert.Equal(t, "1vcpu-1024mb", boxSize("1vcpu-1024mb", true), "--size wins")

	withCloudProvider(t, "boxes")
	assert.Empty(t, boxSize("", false), "fc's size isn't boxes', whose default is its own type")

	withProvider(t, &cloud.ProviderBoxes{})
	withCloudProvider(t, "boxes")
	assert.Equal(t, claudeDefaultSize, boxSize("", false), "a box's default")
}

// Settings' Default size row writes the size for the provider in use;
// empty goes back to the default. On fc the size has to be vCPUs and
// memory, since fc would silently make its default of anything else.
func TestTUISettingsAgentSize(t *testing.T) {
	withAgentConfig(t)
	withProvider(t, nil)
	withCloudProvider(t, "fc")
	m := listed(t, tuiFixture(), 160, 40)
	v, from := agentSizeRow.value(&m)
	assert.Contains(t, v, "2vcpu-8192mb")
	assert.Equal(t, "default", from)

	next, _ := m.saveSetting(sizeSetting, " 4vcpu-16384mb ")
	assert.Equal(t, "4vcpu-16384mb", agentFileSettings()["fcSize"])
	nm := next.(tuiModel)
	v, from = agentSizeRow.value(&nm)
	assert.Equal(t, "4vcpu-16384mb", v)
	assert.Equal(t, "onctl.yaml", from)

	next, _ = nm.saveSetting(sizeSetting, "large")
	assert.True(t, next.(tuiModel).flashErr, next.(tuiModel).flash)
	assert.Equal(t, "4vcpu-16384mb", agentFileSettings()["fcSize"], "a size fc can't parse isn't saved")

	_, _ = nm.saveSetting(sizeSetting, "")
	assert.Empty(t, agentFileSettings()["fcSize"], "empty is the default")

	withCloudProvider(t, "boxes")
	_, _ = nm.saveSetting(sizeSetting, "cpx31")
	assert.Equal(t, "cpx31", agentFileSettings()["boxesSize"], "a cloud's type is taken as it is")
}

// enter on Settings' Agent image opens a pick of the provider's images,
// so the name needn't be known or typed: enter on one saves it and goes
// back to Settings. The pick also has the default, and a name typed in for
// an image the provider doesn't list.
func TestTUISettingsImagePick(t *testing.T) {
	withAgentConfig(t)
	withCloudProvider(t, "boxes") // the fixture's: it lists images
	m := listed(t, tuiFixture(), 160, 40)
	_ = m.openView(settingsView)
	m.top().selected = imageSetting
	m, cmd := press(t, m, "enter")
	require.Equal(t, imagePickView, m.top().view)
	m = deliver(t, m, cmd)
	assert.Equal(t, imagePickDefault+" "+imagePickOther+" debian-12 ubuntu-24.04", keys(m.rows()))
	assert.Equal(t, "*", m.rows()[0].cells[2], "nothing set: the default is the one in use")

	m.top().selected = "ubuntu-24.04"
	m, _ = press(t, m, "enter")
	assert.Equal(t, "ubuntu-24.04", agentFileSettings()["boxesImage"])
	assert.Equal(t, settingsView, m.top().view, "picked: back on Settings")

	m.top().selected = imageSetting
	m, _ = press(t, m, "enter")
	assert.Equal(t, "*", m.rows()[3].cells[2], "the one in use is marked")
	m.top().selected = imagePickOther
	m, _ = press(t, m, "enter")
	require.True(t, m.tasking, "other: its name is typed")
	for range "ubuntu-24.04" {
		m, _ = press(t, m, "backspace")
	}
	m = typeIn(t, m, "my-snapshot")
	m, _ = press(t, m, "enter")
	assert.Equal(t, "my-snapshot", agentFileSettings()["boxesImage"])
	assert.Equal(t, settingsView, m.top().view)

	m.top().selected = imageSetting
	m, _ = press(t, m, "enter")
	assert.Equal(t, []string{"other…", "my-snapshot", "*"}, m.rows()[1].cells, "one the list doesn't have is on the other row")
	m.top().selected = imagePickDefault
	m, _ = press(t, m, "enter")
	assert.Empty(t, agentFileSettings()["boxesImage"])

	// A provider that can't list its images: the name is typed at once.
	withCloudProvider(t, "ch")
	m.top().selected = imageSetting
	m, _ = press(t, m, "enter")
	assert.True(t, m.tasking)
	assert.Equal(t, settingsView, m.top().view)
}

// A box the tui opens in the background (its Board and runs poll them)
// says nothing on the terminal: "Waiting for ssh on ..." would be drawn
// across the screen. Off the tui, the same lines are the user's to see.
func TestClaudeBoxesSayNothingUnderTheTUI(t *testing.T) {
	said := func() (progress, stderr io.Writer) {
		boxes, err := claudeBoxes()
		require.NoError(t, err)
		v, ok := boxes.(*vm.Boxes)
		require.True(t, ok)
		return v.Progress, v.Stderr
	}
	saved := cloudProvider
	cloudProvider = "boxes"
	t.Cleanup(func() { cloudProvider = saved })

	progress, stderr := said()
	assert.NotNil(t, progress)
	assert.NotNil(t, stderr)

	tuiOnScreen.Store(true)
	t.Cleanup(func() { tuiOnScreen.Store(false) })
	progress, stderr = said()
	assert.Nil(t, progress)
	assert.Nil(t, stderr)
}
