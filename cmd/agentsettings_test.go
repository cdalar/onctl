package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cdalar/onctl/internal/files"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// withAgentConfig points onctl at an onctl.yaml of the test's own, made
// from `onctl init`'s template, with no agent variable set.
func withAgentConfig(t *testing.T) string {
	t.Helper()
	tpl, err := files.EmbededFiles.ReadFile("init/onctl.yaml")
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "onctl.yaml")
	require.NoError(t, os.WriteFile(path, tpl, 0o644))
	orig := agentConfigPath
	agentConfigPath = func() (string, error) { return path, nil }
	t.Cleanup(func() { agentConfigPath = orig })
	for _, s := range agentSettings {
		if s.env != "" {
			t.Setenv(s.env, "")
		}
	}
	t.Setenv(envLLMAPIKey, "")
	return path
}

// A flag beats an environment variable beats onctl.yaml, for every agent
// setting: one written in Settings is what a later `onctl agent` and the
// tui's runs use, until the shell or the command line says otherwise.
func TestAgentSettingsPrecedence(t *testing.T) {
	withAgentConfig(t)
	for _, s := range agentSettings {
		require.NoError(t, saveAgentSetting(s.key, "file-"+s.key))
	}
	file := agentFileSettings()
	for _, s := range agentSettings {
		v, from := s.value(file)
		assert.Equal(t, "file-"+s.key, v, s.key)
		assert.Equal(t, "onctl.yaml", from, s.key)
		if s.env != "" {
			t.Setenv(s.env, "env-"+s.key)
			v, from = s.value(file)
			assert.Equal(t, "env-"+s.key, v, s.key)
			assert.Equal(t, s.env, from, s.key)
		}
	}
	args := strings.Join(tuiAgentArgs(), " ")
	assert.Contains(t, args, "--agent env-name")
	assert.Contains(t, args, "--harness file-harness", "harness has no variable: the file's")

	// onctl agent: a flag given stays; the others take the setting.
	cmd := &cobra.Command{}
	var agent, harness string
	cmd.Flags().StringVar(&agent, "agent", "", "")
	cmd.Flags().StringVar(&harness, "harness", "", "")
	require.NoError(t, cmd.Flags().Set("agent", "flag-name"))
	saved := map[string]string{}
	for _, s := range agentSettings {
		saved[s.key] = *s.arg
		*s.arg = ""
	}
	t.Cleanup(func() {
		for _, s := range agentSettings {
			*s.arg = saved[s.key]
		}
	})
	claudeAgentArg = "flag-name"
	applyAgentSettings(cmd)
	assert.Equal(t, "flag-name", claudeAgentArg)
	assert.Equal(t, "file-harness", claudeHarnessArg)
	assert.Equal(t, "env-llmBaseURL", claudeLLMBaseURL)
}

// Settings writes onctl.yaml without losing what else is in it: the
// other sections, and the comments that explain them. "" removes a
// setting, and the last one gone takes no agent: section in with it.
func TestSaveAgentSettingKeepsTheFile(t *testing.T) {
	path := withAgentConfig(t)
	require.NoError(t, saveAgentSetting("llmBaseURL", "http://10.0.0.1:8080"))
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	text := string(b)
	for _, want := range []string{"# ---- Hetzner Cloud ----", "# datacenter location", "#   harnessRepo: boxctl-io/harnesses", "agent:\n  llmBaseURL: http://10.0.0.1:8080"} {
		assert.Contains(t, text, want)
	}
	var f map[string]any
	require.NoError(t, yaml.Unmarshal(b, &f))
	assert.Equal(t, "fsn1", f["hetzner"].(map[string]any)["location"])

	require.NoError(t, saveAgentSetting("llmModel", "qwen"))
	require.NoError(t, saveAgentSetting("llmBaseURL", ""))
	assert.Equal(t, map[string]string{"llmModel": "qwen"}, agentFileSettings())
}

// The API key is the environment's only: Settings shows whether it is
// set, and nothing it does writes it to onctl.yaml.
func TestSettingsNeverWriteTheAPIKey(t *testing.T) {
	path := withAgentConfig(t)
	t.Setenv(envLLMAPIKey, "sk-secret")
	before, _ := os.ReadFile(path)
	m := listed(t, tuiFixture(), 140, 40)
	_ = m.openView(settingsView)
	for m.currentRow().key != "apiKey" {
		m, _ = press(t, m, "j")
	}
	assert.Regexp(t, `API key\s+set\s`, m.View())
	assert.NotContains(t, m.View(), "sk-secret")
	m, _ = press(t, m, "enter")
	after, _ := os.ReadFile(path)
	assert.Equal(t, string(before), string(after))
	for _, s := range agentSettings {
		assert.NotEqual(t, envLLMAPIKey, s.env, "the key is no setting")
	}
}

// :settings shows each value and where it came from; enter changes it in
// onctl.yaml, and says so when the shell's variable still wins.
func TestTUISettings(t *testing.T) {
	path := withAgentConfig(t)
	m := listed(t, tuiFixture(), 160, 40)
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "settings")
	m, _ = press(t, m, "enter")
	require.Equal(t, settingsView, m.top().view)
	assert.Equal(t, "g:BOXES provider egress boot g:AGENT name mux harness agentBin g:LLM llmBaseURL llmModel apiKey g:REPOS reposFrom azureDevOps azureLogin g:CONFIG file", keys(m.rows()))
	assert.Equal(t, "provider", m.currentRow().key, "the cursor starts past the first heading")
	assert.Contains(t, m.View(), path, "the file it writes is shown")

	// Agent: a pick of two, written to onctl.yaml.
	m.top().selected = "name"
	m, _ = press(t, m, "enter")
	require.NotNil(t, m.dialog)
	m, _ = press(t, m, "2")
	assert.Equal(t, agentOpenCode, agentFileSettings()["name"])
	assert.Regexp(t, `Agent\s+opencode\s+onctl.yaml`, m.View())

	// LLM server: typed, checked, written; empty is the default again.
	m.top().selected = "llmBaseURL"
	m, _ = press(t, m, "enter")
	require.True(t, m.tasking)
	m = typeIn(t, m, "not a url")
	m, _ = press(t, m, "enter")
	assert.True(t, m.flashErr, "a bad URL isn't saved")
	m = ack(t, m)
	assert.Empty(t, agentFileSettings()["llmBaseURL"])
	m, _ = press(t, m, "enter")
	m = typeIn(t, m, "http://10.0.0.1:8080")
	m, _ = press(t, m, "enter")
	assert.Equal(t, "http://10.0.0.1:8080", agentFileSettings()["llmBaseURL"])
	assert.Contains(t, strings.Join(tuiAgentArgs(), " "), "--llm-base-url http://10.0.0.1:8080", "the tui's runs get it")
	m, _ = press(t, m, "enter")
	for range "http://10.0.0.1:8080" {
		m, _ = press(t, m, "backspace")
	}
	m, _ = press(t, m, "enter")
	assert.Empty(t, agentFileSettings()["llmBaseURL"])

	// The shell's variable wins over the file, and the row says so.
	t.Setenv(envTUIAgent, agentClaude)
	m.top().selected = "name"
	m, _ = press(t, m, "enter")
	m, _ = press(t, m, "2")
	assert.Contains(t, m.flash, "ONCTL_AGENT in your shell still wins")
	assert.Regexp(t, `Agent\s+claude-code\s+ONCTL_AGENT`, m.View())
}

// Settings are grouped: the cursor passes over a group's heading, and the
// / filter keeps a heading over its rows that match, and only those.
func TestTUISettingsGroups(t *testing.T) {
	withAgentConfig(t)
	m := listed(t, tuiFixture(), 160, 40)
	_ = m.openView(settingsView)
	m.top().selected = "boot"
	m, _ = press(t, m, "j")
	assert.Equal(t, "name", m.currentRow().key, "j steps over the AGENT heading")
	m, _ = press(t, m, "k")
	assert.Equal(t, "boot", m.currentRow().key, "k steps back over it")

	m, _ = press(t, m, "/")
	m = typeIn(t, m, "multiplexer")
	m, _ = press(t, m, "enter")
	assert.Equal(t, "g:AGENT mux", keys(m.rows()))
}

// The provider pick greys what this host can't run, with why, and says
// where the current one came from.
func TestTUIProviderPickSaysWhy(t *testing.T) {
	withHostOS(t, "darwin")
	m := listed(t, tuiFixture(), 160, 40)
	_ = m.openView(providersView)
	rows := map[string]tableRow{}
	for _, r := range m.rows() {
		rows[r.key] = r
	}
	assert.Equal(t, "needs a Linux host", rows["fc"].cells[4])
	assert.Equal(t, "unavailable", rows["fc"].state)
	assert.Empty(t, rows["ac"].cells[4])
	m, _ = press(t, m, "/")
	m = typeIn(t, m, "fc")
	m, _ = press(t, m, "enter")
	m, _ = press(t, m, "enter")
	assert.True(t, m.flashErr, "fc refused on a Mac")
	assert.Empty(t, m.switchTo)

	withHostOS(t, "linux")
	assert.Equal(t, "needs a Mac", providerUnavailable("ac"))
}

// enter on Settings' File row opens the file it shows in your editor --
// $VISUAL, else $EDITOR, flags and all, else vi -- and what you save there
// is what the rows say once you're back.
func TestTUISettingsEditFile(t *testing.T) {
	path := withAgentConfig(t)
	m := listed(t, tuiFixture(), 160, 40)
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "settings")
	m, _ = press(t, m, "enter")
	m.top().selected = "file"
	m, cmd := press(t, m, "enter")
	require.NotNil(t, cmd, "the editor, with the terminal handed over")
	assert.False(t, m.flashErr)

	editor := filepath.Join(t.TempDir(), "editor")
	require.NoError(t, os.WriteFile(editor, []byte("#!/bin/sh\n[ \"$1\" = -w ] && shift\nprintf 'agent:\\n  name: opencode\\n' > \"$1\"\n"), 0o755))
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", editor+" -w")
	c := editorCommand(path)
	assert.Equal(t, []string{editor, "-w", path}, c.Args)
	require.NoError(t, c.Run())
	assert.Regexp(t, `Agent\s+opencode\s+onctl.yaml`, m.View())

	t.Setenv("VISUAL", "nano")
	assert.Equal(t, []string{"nano", path}, editorCommand(path).Args, "VISUAL first")
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	assert.Equal(t, []string{"vi", path}, editorCommand(path).Args, "vi with neither")
}

// enter on Settings' Provider row opens the provider pick over Settings:
// esc there comes back to Settings, where you were, not to Home.
func TestTUISettingsProviderEsc(t *testing.T) {
	withAgentConfig(t)
	m := listed(t, tuiFixture(), 160, 40)
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "settings")
	m, _ = press(t, m, "enter")
	m.top().selected = "provider"
	m, _ = press(t, m, "enter")
	require.Equal(t, providersView, m.top().view)
	m, _ = press(t, m, "esc")
	assert.Equal(t, settingsView, m.top().view)
	assert.Equal(t, "provider", m.currentRow().key, "on the row it left from")
}
