package cmd

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRootCmd_CommandProperties(t *testing.T) {
	// Test that the command has the expected properties
	assert.Equal(t, "onctl", rootCmd.Use)
	assert.Equal(t, "onctl is a tool to manage cross platform resources in cloud", rootCmd.Short)
	assert.Equal(t, "onctl is a tool to manage cross platform resources in cloud", rootCmd.Long)
	assert.Contains(t, rootCmd.Example, "onctl ls")
	assert.Contains(t, rootCmd.Example, "onctl create")
	assert.Contains(t, rootCmd.Example, "onctl ssh")
	assert.Contains(t, rootCmd.Example, "onctl destroy")
}

func TestRootCmd_HasSubCommands(t *testing.T) {
	// Test that root command has the expected subcommands
	subCommands := rootCmd.Commands()
	commandNames := make(map[string]bool)
	for _, cmd := range subCommands {
		commandNames[cmd.Name()] = true
	}

	expectedCommands := []string{"version", "ls", "create", "destroy", "ssh", "init", "templates"}
	for _, expected := range expectedCommands {
		assert.True(t, commandNames[expected], "root command should have '%s' subcommand", expected)
	}
}

func TestCheckCloudProvider_WithEnvVar(t *testing.T) {
	// Save original env var
	originalEnv := os.Getenv("ONCTL_CLOUD")
	defer func() { _ = os.Setenv("ONCTL_CLOUD", originalEnv) }()

	// Test with valid cloud provider
	_ = os.Setenv("ONCTL_CLOUD", "fc")
	result := checkCloudProvider()
	assert.Equal(t, "fc", result)

	// Test with another valid provider
	_ = os.Setenv("ONCTL_CLOUD", "ac")
	result = checkCloudProvider()
	assert.Equal(t, "ac", result)
}

func TestCloudProviderList(t *testing.T) {
	// Test that cloud provider list contains expected providers
	expectedProviders := []string{"fc", "ch", "ac", "boxes"}
	assert.Equal(t, expectedProviders, cloudProviderList)
}

func TestVariableDeclarations(t *testing.T) {
	// Test that global variables are properly declared
	assert.NotNil(t, rootCmd)
	assert.NotEmpty(t, cloudProviderList)
}

func TestExecute_Function(t *testing.T) {
	// Test that Execute function exists and is callable
	// We can't actually call it in tests as it would try to read config files
	// but we can verify it's properly declared
	assert.NotNil(t, Execute)
}

// The install scripts (docs/static/get*.sh) generate shell completion right
// after downloading the binary, before the user has ever run `onctl init`.
// So `onctl completion <shell>` must not require a .onctl directory, while
// ordinary commands still must.
func TestPersistentPreRunE_CompletionNeedsNoConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ONCTL_CLOUD", "fc")
	t.Chdir(t.TempDir())

	completion := &cobra.Command{Use: "completion"}
	zsh := &cobra.Command{Use: "zsh"}
	completion.AddCommand(zsh)
	assert.NoError(t, rootCmd.PersistentPreRunE(zsh, nil))

	other := &cobra.Command{Use: "other"}
	ls := &cobra.Command{Use: "ls"}
	other.AddCommand(ls)
	assert.Error(t, rootCmd.PersistentPreRunE(ls, nil))
}

// TestRootErrorsPrintOnce: a run-time failure is reported by main alone
// (exit 1), not also by cobra with the command's whole usage as if the
// user had mistyped; a bad flag still says where the usage is.
func TestRootErrorsPrintOnce(t *testing.T) {
	assert.True(t, rootCmd.SilenceUsage)
	assert.True(t, rootCmd.SilenceErrors)
	err := flagError(claudeCmd, errors.New("unknown flag: --kep"))
	assert.EqualError(t, err, "unknown flag: --kep\nRun 'onctl agent --help' for usage.")
}

// TestBareRootIsTUI: `onctl` alone opens the tui, so it must be runnable
// (cobra prints help for a root without RunE); off a terminal, as here,
// it still prints the help instead of failing, so scripts and pipes keep
// working and `onctl --help` stays the way to the command list.
func TestBareRootIsTUI(t *testing.T) {
	require.NotNil(t, rootCmd.RunE)
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	defer rootCmd.SetOut(nil)
	assert.NoError(t, rootCmd.RunE(rootCmd, nil))
	assert.Contains(t, out.String(), "Available Commands")
}
