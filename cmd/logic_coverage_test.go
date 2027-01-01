package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cdalar/onctl/internal/files"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An embedded template must be materialised to a temp file with its exact
// content, so `onctl create -a docker.sh` runs what shipped in the binary.
func TestFindSingleFile_EmbeddedFile(t *testing.T) {
	t.Chdir(t.TempDir()) // make sure the name is not found on the filesystem

	want, err := files.EmbededFiles.ReadFile("docker.sh")
	require.NoError(t, err)

	got := findSingleFile("docker.sh")
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(got)) })

	assert.Equal(t, "docker.sh", filepath.Base(got))
	content, err := os.ReadFile(got)
	require.NoError(t, err)
	assert.Equal(t, want, content)
}

// A name present on the filesystem wins over an embedded file of the same
// name, so users can override shipped templates locally.
func TestFindSingleFile_FilesystemOverridesEmbedded(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile("docker.sh", []byte("local"), 0644))

	assert.Equal(t, "docker.sh", findSingleFile("docker.sh"))
}

func TestFindFile_ResolvesEachEntryInOrder(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.WriteFile("a.sh", nil, 0644))
	require.NoError(t, os.WriteFile("b.sh", nil, 0644))

	assert.Equal(t, []string{"a.sh", "b.sh"}, findFile([]string{"a.sh", "b.sh"}))
	assert.Nil(t, findFile(nil))
}

// An already-built provider must be left alone: completion functions call
// ensureProvider on every keystroke and must not rebuild clients each time.
func TestEnsureProvider_NoopWhenProviderAlreadySet(t *testing.T) {
	withProvider(t, &cloud.ProviderFC{})
	before := provider

	ensureProvider()

	assert.Same(t, before, provider)
}

func TestCheckCloudProvider_ReturnsSupportedEnvValue(t *testing.T) {
	orig := cloudProvider
	t.Cleanup(func() { cloudProvider = orig })

	for _, name := range cloudProviderList {
		t.Setenv("ONCTL_CLOUD", name)
		assert.Equal(t, name, checkCloudProvider())
	}
}
