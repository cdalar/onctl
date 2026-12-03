package box_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A program embedding pkg/box (boxctl's server) gets the providers onctl.yaml
// configures, not their defaults: the .onctl in its working directory first,
// as the CLI picks it.
func TestLoadConfigReadsTheWorkingDirectorysOnctlYaml(t *testing.T) {
	t.Cleanup(viper.Reset)
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, ".onctl"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".onctl", "onctl.yaml"), []byte("fc:\n  stateDir: /srv/fc\n"), 0o644))
	t.Chdir(dir)

	got, err := box.LoadConfig("")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, ".onctl"), got)
	assert.Equal(t, "/srv/fc", viper.GetString("fc.stateDir"))
}

func TestLoadConfigReadsAnExplicitFile(t *testing.T) {
	t.Cleanup(viper.Reset)
	file := filepath.Join(t.TempDir(), "other.yaml")
	require.NoError(t, os.WriteFile(file, []byte("fc:\n  stateDir: /data/fc\n"), 0o644))

	got, err := box.LoadConfig(file)
	require.NoError(t, err)
	assert.Equal(t, filepath.Dir(file), got)
	assert.Equal(t, "/data/fc", viper.GetString("fc.stateDir"))
}

func TestLoadConfigFailsWithoutAFile(t *testing.T) {
	_, err := box.LoadConfig(filepath.Join(t.TempDir(), "missing.yaml"))
	assert.Error(t, err)
}
