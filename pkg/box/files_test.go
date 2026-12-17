package box_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A host without internet keeps a copy of onctl-templates in a directory:
// ONCTL_TEMPLATES_URL names it, and `-a docker/docker.sh` reads from it,
// never from templates.onctl.com.
func TestResolveFileTemplatesDir(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "docker"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker", "docker.sh"), []byte("echo mirror"), 0o644))
	t.Setenv("ONCTL_TEMPLATES_URL", dir)

	got, err := box.ResolveFile("docker/docker.sh")
	require.NoError(t, err)
	assert.Equal(t, "docker.sh", filepath.Base(got), "keeps its name on the VM")
	content, _ := os.ReadFile(got)
	assert.Equal(t, "echo mirror", string(content))

	_, err = box.ResolveFile("nope/nope.sh")
	require.Error(t, err)
	assert.Contains(t, err.Error(), filepath.Join(dir, "nope", "nope.sh"), "says where it looked")
}

// An internal web server works the same, set in onctl.yaml; the
// environment variable wins over the file.
func TestTemplatesBase(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/index.yaml" {
			_, _ = w.Write([]byte("templates: []"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	t.Setenv("ONCTL_TEMPLATES_URL", "")
	assert.Equal(t, box.TemplatesURL, box.TemplatesBase(), "the public one by default")

	viper.Set("templates.url", srv.URL+"/")
	t.Cleanup(func() { viper.Set("templates.url", "") })
	body, from, err := box.ReadTemplate("index.yaml")
	require.NoError(t, err)
	assert.Equal(t, srv.URL+"/index.yaml", from)
	assert.Equal(t, "templates: []", string(body))

	t.Setenv("ONCTL_TEMPLATES_URL", "/srv/templates")
	assert.Equal(t, "/srv/templates", box.TemplatesBase())
}
