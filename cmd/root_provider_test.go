package cmd

import (
	"github.com/cdalar/onctl/internal/tools"
	"os"
	"path/filepath"
	"testing"

	"github.com/cdalar/onctl/internal/files"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withProvider resets the package-level provider global around a test.
func withProvider(t *testing.T, p cloud.CloudProviderInterface) {
	t.Helper()
	orig := provider
	provider = p
	t.Cleanup(func() { provider = orig })
}

// withViper sets a viper key for one test, and clears it afterwards.
func withViper(t *testing.T, key string, value any) {
	t.Helper()
	viper.Set(key, value)
	// Clear the override rather than Set it back to the old value: an
	// override outranks flags, config and defaults, so "restoring" one
	// would pin the key for every later test (TestCreateFlagsBindToViper
	// then can't change fc.binPath through --fc-binary). viper has no
	// Unset, but a nil override falls through to the layers below.
	t.Cleanup(func() { viper.Set(key, nil) })
}

// ovh has no CLI to auto-resolve the service name from, so both an unset
// value and the untouched init-template placeholder must be rejected.
func TestResolveOvhServiceName(t *testing.T) {
	for _, bad := range []string{"", "<service-name>"} {
		withViper(t, "ovh.serviceName", bad)
		err := resolveOvhServiceName()
		require.Error(t, err, "value %q must be rejected", bad)
		assert.Contains(t, err.Error(), "--service-name")
	}

	withViper(t, "ovh.serviceName", "abc123")
	assert.NoError(t, resolveOvhServiceName())
}

// Shell completion calls ensureProvider on every keystroke; an already-built
// provider must be reused, never rebuilt (that would re-read config/creds).
func TestEnsureProvider_KeepsExisting(t *testing.T) {
	existing := &cloud.ProviderStatic{InventoryPath: "/nonexistent"}
	withProvider(t, existing)

	ensureProvider()
	assert.Same(t, existing, provider)
}

// Cobra parses -p before resolving completions but skips PersistentPreRunE,
// so ensureProvider must apply the flag itself: `onctl -p ac destroy <TAB>`
// used to complete ONCTL_CLOUD's VMs (or exit "No Cloud Provider Set").
func TestEnsureProvider_HonorsProviderFlag(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ONCTL_CLOUD", "static")
	t.Chdir(t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".onctl"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".onctl", "onctl.yaml"), []byte("ac:\n"), 0o644))
	withProvider(t, nil)
	origFlag, origCloud := providerFlag, cloudProvider
	t.Cleanup(func() { providerFlag, cloudProvider = origFlag, origCloud })
	providerFlag = "ac"

	ensureProvider()

	assert.Equal(t, "ac", cloudProvider)
	_, ok := provider.(*cloud.ProviderAC)
	assert.True(t, ok, "got %T, want the -p provider, not ONCTL_CLOUD's", provider)
}

// The local providers (fc, ch, static) need no credentials, so their
// construction can be checked without network access.
func TestInitProvider_LocalProviders(t *testing.T) {
	withViper(t, "fc.binPath", "/opt/bin/firecracker")
	withViper(t, "ch.binPath", "/opt/bin/cloud-hypervisor")
	withViper(t, "ac.binPath", "/opt/bin/container")

	t.Run("fc", func(t *testing.T) {
		withProvider(t, nil)
		initProvider("fc")
		fc, ok := provider.(*cloud.ProviderFC)
		require.True(t, ok, "got %T", provider)
		assert.Equal(t, "/opt/bin/firecracker", fc.Config.BinPath, "fc config must come from viper")
		assert.NotNil(t, fc.Process)
		assert.NotNil(t, fc.API)
		assert.NotNil(t, fc.Net)
		assert.NotNil(t, fc.Rootfs)
		assert.NotNil(t, fc.Cache)
	})

	t.Run("ch", func(t *testing.T) {
		withProvider(t, nil)
		initProvider("ch")
		ch, ok := provider.(*cloud.ProviderCH)
		require.True(t, ok, "got %T", provider)
		assert.Equal(t, "/opt/bin/cloud-hypervisor", ch.Config.BinPath, "ch config must come from viper")
		assert.NotNil(t, ch.Process)
		assert.NotNil(t, ch.Net)
		assert.NotNil(t, ch.Rootfs)
		assert.NotNil(t, ch.WindowsGuest)
		assert.NotNil(t, ch.DHCP)
	})

	t.Run("ac", func(t *testing.T) {
		withProvider(t, nil)
		initProvider("ac")
		ac, ok := provider.(*cloud.ProviderAC)
		require.True(t, ok, "got %T", provider)
		assert.Equal(t, "/opt/bin/container", ac.Config.BinPath, "ac config must come from viper")
		assert.NotNil(t, ac.CLI)
	})

	t.Run("static", func(t *testing.T) {
		withProvider(t, nil)
		initProvider("static")
		st, ok := provider.(*cloud.ProviderStatic)
		require.True(t, ok, "got %T", provider)
		want, err := tools.OnctlSSHConfigPath()
		require.NoError(t, err)
		assert.Equal(t, want, st.InventoryPath)
	})

	t.Run("unknown leaves provider unset", func(t *testing.T) {
		withProvider(t, nil)
		initProvider("nope")
		assert.Nil(t, provider)
	})
}

// Built-in templates (e.g. docker.sh) must work without network access: when
// the name isn't on disk, findSingleFile extracts the embedded copy.
func TestFindSingleFile_EmbeddedFallback(t *testing.T) {
	t.Chdir(t.TempDir()) // make sure no docker.sh exists on disk

	path := findSingleFile("docker.sh")
	require.NotEmpty(t, path)
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(path)) })

	assert.NotEqual(t, "docker.sh", path, "must be an extracted temp copy, not the bare name")
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	want, err := files.EmbededFiles.ReadFile("docker.sh")
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

// A provider picked in the tui must stick for the commands that follow
// (onctl ls, ssh, ...), not only the next tui: before, ls went back to
// guessing from credentials (hetzner here, from HCLOUD_TOKEN) and showed
// another cloud's VMs. -p and ONCTL_CLOUD still win.
func TestSavedProviderIsTheDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(t.TempDir())
	for _, k := range []string{"AWS_ACCESS_KEY_ID", "AWS_PROFILE", "AZURE_CLIENT_ID", "GOOGLE_CREDENTIALS", "OVH_APPLICATION_KEY"} {
		t.Setenv(k, "")
	}
	t.Setenv("HCLOUD_TOKEN", "guess-me")
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".onctl"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".onctl", "onctl.yaml"), []byte("ac:\n"), 0o644))
	saveTUIProvider("ac")
	origFlag, origCloud := providerFlag, cloudProvider
	t.Cleanup(func() { providerFlag, cloudProvider = origFlag, origCloud })

	run := func(t *testing.T, flag, env string) string {
		t.Setenv("ONCTL_CLOUD", env)
		providerFlag = flag
		withProvider(t, nil)
		require.NoError(t, rootCmd.PersistentPreRunE(listCmd, nil))
		return cloudProvider
	}
	t.Run("saved pick beats the credentials guess", func(t *testing.T) {
		assert.Equal(t, "ac", run(t, "", ""))
	})
	t.Run("ONCTL_CLOUD wins over the saved pick", func(t *testing.T) {
		assert.Equal(t, "static", run(t, "", "static"))
	})
	t.Run("-p wins over the saved pick", func(t *testing.T) {
		assert.Equal(t, "static", run(t, "static", ""))
	})
	t.Run("shell completion uses it too", func(t *testing.T) {
		t.Setenv("ONCTL_CLOUD", "")
		providerFlag = ""
		withProvider(t, nil)
		ensureProvider()
		assert.Equal(t, "ac", cloudProvider)
	})
}

// onctl agent used to reach for the boxes service (boxctl.io) whenever
// neither -p nor ONCTL_CLOUD named a provider, so a bare `onctl agent`
// made a hosted box on a machine whose owner never chose that service.
// It must pick its provider the way every other command does: -p,
// ONCTL_CLOUD, the tui's saved pick, then the credentials guess -- and
// never boxes on its own.
func TestAgentHasNoProviderOfItsOwn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(t.TempDir())
	for _, k := range []string{"AWS_ACCESS_KEY_ID", "AWS_PROFILE", "AZURE_CLIENT_ID", "GOOGLE_CREDENTIALS", "OVH_APPLICATION_KEY"} {
		t.Setenv(k, "")
	}
	t.Setenv("HCLOUD_TOKEN", "guess-me")
	t.Setenv("ONCTL_CLOUD", "")
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".onctl"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".onctl", "onctl.yaml"), []byte("ac:\n"), 0o644))
	origFlag, origCloud := providerFlag, cloudProvider
	t.Cleanup(func() { providerFlag, cloudProvider = origFlag, origCloud })

	for _, cmd := range []*cobra.Command{claudeCmd, boardOpenCmd} {
		t.Run(cmd.Name()+" takes the credentials guess, not boxes", func(t *testing.T) {
			providerFlag = ""
			withProvider(t, nil)
			require.NoError(t, rootCmd.PersistentPreRunE(cmd, nil))
			assert.Equal(t, "hetzner", cloudProvider)
		})
	}

	saveTUIProvider("ac")
	t.Run("agent takes the tui's saved pick, not boxes", func(t *testing.T) {
		// The guess above set ONCTL_CLOUD (checkCloudProvider does), so clear it.
		t.Setenv("ONCTL_CLOUD", "")
		providerFlag = ""
		withProvider(t, nil)
		require.NoError(t, rootCmd.PersistentPreRunE(claudeCmd, nil))
		assert.Equal(t, "ac", cloudProvider)
	})
}
