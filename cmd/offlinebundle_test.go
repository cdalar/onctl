//go:build !js

package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The bundle has to hold the same onctl that makes it, so a Mac's release
// version is mapped to its release; a source build has none to download.
func TestOnctlRelease(t *testing.T) {
	assert.Equal(t, "v0.1.41", onctlRelease("v0.1.41-1348e0b"))
	assert.Equal(t, "edge", onctlRelease("v0.1.42-edge-1348e0b"))
	assert.Empty(t, onctlRelease("Not Set"))
	assert.Empty(t, onctlRelease("v0.1.41-dirty"))
}

// The host being set up has no provider or onctl.yaml yet, so the command
// must not ask for either.
func TestOfflineBundleNeedsNoProvider(t *testing.T) {
	t.Setenv("ONCTL_CLOUD", "")
	t.Setenv("HOME", t.TempDir())
	require.NoError(t, rootCmd.PersistentPreRunE(offlineBundleInstallCmd, nil))
	require.NoError(t, rootCmd.PersistentPreRunE(offlineBundleBuildCmd, nil))
}
