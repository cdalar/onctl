package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// onctl host-agent reads the same environment as the bash agents it
// replaces, so their systemd env files keep working: boxctl-hostd's
// MAX_CONCURRENT_JOBS and onctl-host-agent's MAX_PARALLEL_JOBS both
// count, and the defaults are theirs.
func TestHostAgentConfigFromEnv(t *testing.T) {
	env := map[string]string{
		"CONTROLLER_URL":    "https://boxctl.example/",
		"HOST_NAME":         "h1",
		"AGENT_TOKEN":       "tok",
		"MAX_PARALLEL_JOBS": "2",
		"HOST_LABELS":       "zone=dc1,gpu=a=b,bad,=x",
		"STATE_DIR":         "/srv/fc",
	}
	cfg, err := hostAgentConfig(func(k string) string { return env[k] })
	require.NoError(t, err)
	assert.Equal(t, "https://boxctl.example", cfg.ServerURL, "a trailing slash would double up in the paths")
	assert.Equal(t, 2, cfg.MaxJobs)
	assert.Equal(t, 15*time.Second, cfg.HeartbeatInterval)
	assert.Equal(t, 5*time.Second, cfg.ReportInterval)
	assert.Equal(t, map[string]string{"zone": "dc1", "gpu": "a=b"}, cfg.Labels)
	assert.Equal(t, "/srv/fc", cfg.StateDir)
	assert.Equal(t, []string{"/opt/fc/images", "/opt/win-images"}, cfg.ImageDirs)
	assert.Equal(t, []string{"fc", "ch"}, cfg.ReportProviders)

	env["VMS_REPORT_INTERVAL_SECONDS"] = "0"
	cfg, err = hostAgentConfig(func(k string) string { return env[k] })
	require.NoError(t, err)
	assert.Zero(t, cfg.ReportInterval, "0 turns the VM report off, for onctl-runners' controller")

	for _, missing := range []string{"CONTROLLER_URL", "HOST_NAME", "AGENT_TOKEN"} {
		saved := env[missing]
		delete(env, missing)
		_, err := hostAgentConfig(func(k string) string { return env[k] })
		assert.ErrorContains(t, err, missing)
		env[missing] = saved
	}
	// Run by hand with nothing set, the error says what the command is and
	// names every missing variable, not just the first.
	_, err = hostAgentConfig(func(string) string { return "" })
	assert.ErrorContains(t, err, "CONTROLLER_URL, HOST_NAME, AGENT_TOKEN not set")
	assert.ErrorContains(t, err, "control plane")
	env["MAX_CONCURRENT_JOBS"] = "0"
	_, err = hostAgentConfig(func(k string) string { return env[k] })
	assert.Error(t, err)
}

// `host-agent init` exists so nobody writes the config from scratch: the
// file it writes must read back through --env-file as-is, so filling in the
// two blanks is the whole job, and until then the agent says which are blank.
func TestHostAgentInitFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "etc", "onctl", "host-agent.env")
	require.NoError(t, writeHostAgentEnvFile(path, "box-host-1", false))

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "the file holds the agent's token")

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	file := parseEnvFile(string(data))
	assert.Equal(t, "box-host-1", file["HOST_NAME"], "HOST_NAME starts as this machine's name")
	_, err = hostAgentConfig(func(k string) string { return file[k] })
	assert.ErrorContains(t, err, "CONTROLLER_URL, AGENT_TOKEN not set")

	filled := strings.NewReplacer(
		"CONTROLLER_URL=\n", "CONTROLLER_URL=https://boxctl.example\n",
		"AGENT_TOKEN=\n", "AGENT_TOKEN=tok\n",
	).Replace(string(data))
	cfg, err := hostAgentConfig(func(k string) string { return parseEnvFile(filled)[k] })
	require.NoError(t, err)
	assert.Equal(t, "https://boxctl.example", cfg.ServerURL)
	// The commented-out optional settings are the real defaults.
	assert.Equal(t, 15*time.Second, cfg.HeartbeatInterval)
	assert.Equal(t, 4, cfg.MaxJobs)

	// Running init again must not wipe a filled-in token.
	require.NoError(t, os.WriteFile(path, []byte(filled), 0o600))
	assert.ErrorContains(t, writeHostAgentEnvFile(path, "x", false), "already exists")
	data, _ = os.ReadFile(path)
	assert.Equal(t, filled, string(data))
	require.NoError(t, writeHostAgentEnvFile(path, "x", true), "--force starts over")
}

// The env file is also a systemd EnvironmentFile, and people hand-edit it,
// so quotes, export and comments must read as a shell would.
func TestParseEnvFile(t *testing.T) {
	got := parseEnvFile(`
# comment
export CONTROLLER_URL=https://a.example
IMAGE_DIRS="/a /b"
HOST_LABELS='zone=dc1'
  AGENT_TOKEN = tok
#HOST_NAME=ignored
garbage
`)
	assert.Equal(t, map[string]string{
		"CONTROLLER_URL": "https://a.example",
		"IMAGE_DIRS":     "/a /b",
		"HOST_LABELS":    "zone=dc1",
		"AGENT_TOKEN":    "tok",
	}, got)
}

// A variable in the environment wins over the file, so a systemd drop-in or
// a one-off `HOST_NAME=x onctl host-agent -e f` can override one setting.
func TestEnvOverFile(t *testing.T) {
	t.Setenv("HOST_NAME", "from-env")
	getenv := envOverFile(map[string]string{"HOST_NAME": "from-file", "AGENT_TOKEN": "tok"})
	assert.Equal(t, "from-env", getenv("HOST_NAME"))
	assert.Equal(t, "tok", getenv("AGENT_TOKEN"))
}
