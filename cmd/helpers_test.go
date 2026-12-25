package cmd

import (
	boxrun "github.com/cdalar/onctl/pkg/run"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tui's flash line refreshes every second, so anything under two
// seconds reads "just now" instead of flickering "0s ago"/"1s ago".
func TestShortAgo(t *testing.T) {
	assert.Equal(t, "just now", shortAgo(time.Second))
	assert.Equal(t, "30s ago", shortAgo(30*time.Second))
	assert.Equal(t, "1m ago", shortAgo(90*time.Second))
}

// Every provider spells "stopped" differently (deallocated, SHELVED,
// TERMINATED); the STATE column must colour all of them paused-yellow,
// and leave statuses it doesn't know unstyled.
func TestStateStyle(t *testing.T) {
	paused := k9s.state["paused"].GetForeground()
	dead := k9s.state["dead"].GetForeground()

	st, ok := stateStyle("running")
	require.True(t, ok)
	assert.Equal(t, k9s.state["running"].GetForeground(), st.GetForeground())

	// A provider's own stopped status is paused-yellow (its capabilities
	// declare it).
	for provider, s := range map[string]string{"aws": "stopped", "ovh": "SHELVED", "azure": "VM deallocated"} {
		withCloudProvider(t, provider)
		st, ok := stateStyle(s)
		require.True(t, ok, s)
		assert.Equal(t, paused, st.GetForeground(), s)
	}
	st, ok = stateStyle("error")
	require.True(t, ok)
	assert.Equal(t, dead, st.GetForeground())

	_, ok = stateStyle("provisioning-ish")
	assert.False(t, ok, "unknown statuses keep the row's default colour")
}

// The hints printed after a session must bring the user back to the same
// box, so the commands they're made from always name the provider: onctl
// agent has no default of its own, so a bare "onctl agent" could land
// on another provider's boxes -- boxes included, which used to be left
// out as the default.
func TestClaudeOptionsHintsNameTheProvider(t *testing.T) {
	orig := cloudProvider
	t.Cleanup(func() { cloudProvider = orig })

	withProvider(t, &cloud.ProviderBoxes{})
	cloudProvider = "boxes"
	o := claudeOptions(claudeCmd, "", "", nil)
	assert.Equal(t, "onctl -p boxes agent", o.Command)
	assert.Equal(t, "onctl -p boxes destroy", o.Destroy)

	withProvider(t, &cloud.ProviderStatic{})
	cloudProvider = "ac"
	o = claudeOptions(claudeCmd, "", "", nil)
	assert.Equal(t, "onctl -p ac agent", o.Command)
	assert.Equal(t, "onctl -p ac destroy", o.Destroy)
}

func TestClaudeTokenPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	p, err := boxrun.ClaudeTokenPath()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, ".onctl", "claude", boxrun.ClaudeTokenFile), p)
}

// With ONCTL_CLOUD unset, the provider is inferred from the credentials
// in the environment and exported, so later code that reads ONCTL_CLOUD
// (and child processes) sees the same answer.
func TestCheckCloudProvider_AutoDetectsAndExports(t *testing.T) {
	orig := cloudProvider
	t.Cleanup(func() { cloudProvider = orig })
	for _, k := range []string{"ONCTL_CLOUD", "AWS_ACCESS_KEY_ID", "AWS_PROFILE", "AZURE_CLIENT_ID", "GOOGLE_CREDENTIALS", "OVH_APPLICATION_KEY"} {
		t.Setenv(k, "")
	}
	t.Setenv("HCLOUD_TOKEN", "x")

	assert.Equal(t, "hetzner", checkCloudProvider())
	assert.Equal(t, "hetzner", os.Getenv("ONCTL_CLOUD"))
}
