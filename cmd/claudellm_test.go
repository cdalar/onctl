package cmd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withLLM sets the --agent and --llm flags and resolves them.
func withLLM(t *testing.T, agent, url, model string) error {
	t.Helper()
	t.Cleanup(func() {
		claudeAgentArg, claudeLLMBaseURL, claudeLLMModel, claudeAgentBin = agentClaude, "", "", ""
		claudeAgent, claudeLLM = boxrun.Claude, nil
	})
	claudeAgentArg, claudeLLMBaseURL, claudeLLMModel = agent, url, model
	return resolveAgent(claudeCmd)
}

func TestParseLLMServer(t *testing.T) {
	for raw, want := range map[string]llmServer{
		"http://172.16.0.1:8080":         {Base: "http://172.16.0.1:8080", Host: "172.16.0.1", Port: 8080},
		"http://172.16.0.1:8080/v1/":     {Base: "http://172.16.0.1:8080", Host: "172.16.0.1", Port: 8080},
		"https://llm.internal":           {Base: "https://llm.internal", Host: "llm.internal", Port: 443, TLS: true},
		"https://gw.internal/openai/v1":  {Base: "https://gw.internal/openai", Host: "gw.internal", Port: 443, TLS: true},
		"http://vllm.internal/my-models": {Base: "http://vllm.internal/my-models", Host: "vllm.internal", Port: 80},
	} {
		s, err := parseLLMServer(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, want, *s, raw)
	}
	for raw, want := range map[string]string{
		"172.16.0.1:8080": "http://host:port", "ftp://x": "http://host:port", "http://": "http://host:port",
		"http://localhost:8080": "the box itself", "http://127.0.0.1:8080": "the box itself", "http://[::1]:8080": "the box itself",
		"http://u:p@host": envLLMAPIKey, "http://host/v1?x=1": "leave out", "http://host:99999": "bad port",
	} {
		_, err := parseLLMServer(raw)
		require.ErrorContains(t, err, want, raw)
	}
}

func TestResolveAgentRefuses(t *testing.T) {
	require.ErrorContains(t, withLLM(t, "codex", "", ""), "--agent must be")
	require.ErrorContains(t, withLLM(t, agentOpenCode, "", ""), "needs --llm-base-url")
	require.ErrorContains(t, withLLM(t, agentClaude, "", "gemma"), "--llm-base-url")

	claudeHandoff = "abc"
	t.Cleanup(func() { claudeHandoff = "" })
	require.ErrorContains(t, withLLM(t, agentOpenCode, "http://h:1", ""), "--handoff")
	claudeHandoff = ""

	f := claudeCmd.Flags().Lookup("model")
	f.Changed = true
	t.Cleanup(func() { f.Changed = false })
	require.ErrorContains(t, withLLM(t, agentClaude, "http://h:1", ""), "--llm-model")
}

// The on-prem run: OpenCode on an LLM and an Azure DevOps repository of
// your own. The box reaches the LLM's port and the repository, nothing at
// Anthropic -- and no Claude login is needed, or looked at.
func TestSessionWithOpenCodeAndLLM(t *testing.T) {
	withRepoRun(t)
	withEgress(t, egressProxy, claudeAuthAuto)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	t.Setenv("ONCTL_GITHUB_TOKEN", "")
	t.Setenv("ONCTL_ADO_PAT", "ado-pat-real")
	t.Setenv(envLLMAPIKey, "")
	claudeRepos = []string{"https://ado.internal/DefaultCollection/proj/_git/web"}
	require.NoError(t, withLLM(t, agentOpenCode, "http://172.16.0.1:8080/v1", "gemma"))

	o, err := repoRun(claudeCmd, nil)
	require.NoError(t, err)
	assert.Same(t, boxrun.OpenCode, o.Agent)
	assert.NotNil(t, o.Provide, "the box can't download it")
	assert.Equal(t, "export ONCTL_LLM_API_KEY=local\n", strings.ReplaceAll(o.Env, "'", ""))
	assert.Empty(t, o.Args, "--append-system-prompt is Claude's")
	assert.Equal(t, "gemma", o.ExtraLabels[boxrun.LabelModel])

	require.Len(t, o.Spec.EgressAllow, 2)
	assert.Equal(t, map[string]any{"host": "172.16.0.1", "ports": []int{8080}}, o.Spec.EgressAllow[0])
	assert.Equal(t, "ado.internal", o.Spec.EgressAllow[1]["host"])
	assert.Equal(t, map[string]string{"azuredevops": "ado-pat-real"}, o.Spec.EgressSecrets)
}

// The LLM's key stays here under --egress proxy, which can add it to
// https requests only; without, the agent has it in its environment.
func TestLLMKey(t *testing.T) {
	t.Setenv(envLLMAPIKey, "llm-real")
	withEgress(t, egressProxy, claudeAuthAuto)

	require.NoError(t, withLLM(t, agentClaude, "https://llm.internal/v1", ""))
	var o boxrun.Options
	require.NoError(t, applyEgress(&o, nil, ""))
	assert.Equal(t, "export ANTHROPIC_AUTH_TOKEN=local\n", strings.ReplaceAll(o.Env, "'", ""))
	assert.Equal(t, map[string]string{"llm": "llm-real"}, o.Spec.EgressSecrets)
	require.Len(t, o.Spec.EgressAllow, 1)
	assert.Equal(t, map[string]any{"header": "Authorization", "prefix": "Bearer ", "from_secret": "llm"}, o.Spec.EgressAllow[0]["inject"])
	assert.Empty(t, claudeLLM.boxKey())

	require.NoError(t, withLLM(t, agentClaude, "http://llm.internal", ""))
	require.ErrorContains(t, applyEgress(&boxrun.Options{}, nil, ""), "over https only")

	claudeEgress = ""
	env, apiKey, err := claudeRunEnv()
	require.NoError(t, err)
	assert.Contains(t, env, "llm-real")
	assert.Empty(t, apiKey)
}

// sandbox-proxy has one rule per host, so the LLM's would replace the
// repository's.
func TestLLMOnTheRepositorysHost(t *testing.T) {
	withEgress(t, egressProxy, claudeAuthAuto)
	t.Setenv("ONCTL_ADO_PAT", "ado-pat-real")
	t.Setenv(envLLMAPIKey, "")
	require.NoError(t, withLLM(t, agentOpenCode, "http://ado.internal:8080", ""))
	err := applyEgress(&boxrun.Options{}, []string{"https://ado.internal/c/p/_git/r"}, "")
	require.ErrorContains(t, err, "ado.internal")
}

// runLLMSetup runs llmSetupScript as a box would, against a server that
// answers models with models, and returns its stdout -- all a box's run
// keeps of it, so a failure's why must be there -- and home directory.
func runLLMSetup(t *testing.T, a *boxrun.Agent, model, key, models string, files map[string]string) (string, string, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key != "" {
			assert.Equal(t, "Bearer "+key, r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(models))
		case "/props":
			_, _ = w.Write([]byte(`{"default_generation_settings":{"n_ctx":262144},"total_slots":4}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	home := t.TempDir()
	for name, text := range files {
		p := filepath.Join(home, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(text), 0o644))
	}
	c := exec.Command("bash", "-c", llmSetupScript(llmServer{Base: srv.URL, Model: model}, a))
	c.Env = append(os.Environ(), "HOME="+home, "http_proxy=", "HTTP_PROXY=")
	c.Stdin = strings.NewReader(key)
	var stderr strings.Builder
	c.Stderr = &stderr
	out, err := c.Output()
	if stderr.Len() > 0 {
		t.Logf("stderr: %s", stderr.String())
	}
	return string(out), home, err
}

func TestLLMSetupOpenCode(t *testing.T) {
	out, home, err := runLLMSetup(t, boxrun.OpenCode, "", "llm-real", `{"data":[{"id":"org/gemma-x"}]}`, map[string]string{
		".claude/CLAUDE.md": "@AGENTS.md\nmine: be brief", ".claude/AGENTS.md": "imported rule",
	})
	require.NoError(t, err, out)
	// llama-server's /props n_ctx is one slot's context already: divided
	// by its four slots, the agent compacted at a quarter of what it had.
	assert.Equal(t, "org/gemma-x (262144 tokens of context)\n", out)

	b, err := os.ReadFile(filepath.Join(home, ".config/opencode/opencode.jsonc"))
	require.NoError(t, err)
	assert.NotContains(t, string(b), "llm-real", "the key is OpenCode's environment's")
	var cfg struct {
		Update, Share, Model string
		Permissions          []map[string]string
		EnabledProviders     []string `json:"enabled_providers"`
		Providers            map[string]struct {
			Env      []string
			Settings struct{ BaseURL string }
			Models   map[string]struct{ Limit struct{ Context, Output int } }
		}
	}
	require.NoError(t, json.Unmarshal(b, &cfg))
	assert.Equal(t, "disable", cfg.Update)
	assert.Equal(t, "disabled", cfg.Share)
	assert.Equal(t, "local/org/gemma-x", cfg.Model)
	assert.Equal(t, []string{"local"}, cfg.EnabledProviders, "none of OpenCode's hosted models, which an attached run picks over Model")
	assert.Equal(t, []map[string]string{{"action": "*", "resource": "*", "effect": "allow"}}, cfg.Permissions)
	p := cfg.Providers["local"]
	assert.Equal(t, []string{envLLMAPIKey}, p.Env)
	assert.True(t, strings.HasSuffix(p.Settings.BaseURL, "/v1"), p.Settings.BaseURL)
	assert.Equal(t, 262144, p.Models["org/gemma-x"].Limit.Context)
	assert.Equal(t, 8192, p.Models["org/gemma-x"].Limit.Output)

	rules, err := os.ReadFile(filepath.Join(home, ".config/opencode/AGENTS.md"))
	require.NoError(t, err)
	assert.Contains(t, string(rules), "imported rule\nmine: be brief")
}

// Your settings stay, less the model: it would be asked of the LLM.
func TestLLMSetupClaude(t *testing.T) {
	out, home, err := runLLMSetup(t, boxrun.Claude, "b", "llm-real", `{"data":[{"id":"a"},{"id":"b","max_model_len":40960}]}`, map[string]string{
		".claude/settings.json": `{"model":"opus","theme":"dark","env":{"X":"1"}}`,
	})
	require.NoError(t, err, out)
	assert.Equal(t, "b (40960 tokens of context)\n", out)
	b, err := os.ReadFile(filepath.Join(home, ".claude/settings.json"))
	require.NoError(t, err)
	var s struct {
		Model, Theme string
		Env          map[string]string
	}
	require.NoError(t, json.Unmarshal(b, &s))
	assert.Empty(t, s.Model)
	assert.Equal(t, "dark", s.Theme)
	assert.Equal(t, "1", s.Env["X"])
	assert.Equal(t, "b", s.Env["ANTHROPIC_DEFAULT_HAIKU_MODEL"])
	assert.Equal(t, "40960", s.Env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"])
	assert.Equal(t, "1", s.Env["DISABLE_AUTOUPDATER"])
	assert.NotContains(t, string(b), "llm-real")
}

func TestLLMSetupNeedsAModel(t *testing.T) {
	two := `{"data":[{"id":"a"},{"id":"b"}]}`
	for model, want := range map[string]string{"": "pick one with --llm-model: a, b", "c": "doesn't serve c, only: a, b"} {
		out, home, err := runLLMSetup(t, boxrun.OpenCode, model, "", two, nil)
		var ee *exec.ExitError
		require.ErrorAs(t, err, &ee)
		assert.Equal(t, 3, ee.ExitCode())
		assert.Contains(t, out, want)
		assert.NoDirExists(t, filepath.Join(home, ".config"))
	}
}

// The binary is downloaded once, and used only if it's the pinned one.
func TestOpenCodeBinary(t *testing.T) {
	var tgz bytes.Buffer
	zw := gzip.NewWriter(&tgz)
	tw := tar.NewWriter(zw)
	for name, text := range map[string]string{"package/package.json": "{}", "package/bin/opencode": "the binary"} {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(text))}))
		_, err := tw.Write([]byte(text))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, zw.Close())
	sum := sha512.Sum512(tgz.Bytes())
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write(tgz.Bytes())
	}))
	defer srv.Close()
	saved := openCodePackage
	t.Cleanup(func() { openCodePackage = saved })

	dir := filepath.Join(t.TempDir(), "cache")
	openCodePackage = func(string) (string, string, bool) { return srv.URL, "beef", true }
	_, err := openCodeBinary(context.Background(), dir, "x86_64", nil)
	require.ErrorContains(t, err, "wrong checksum")
	left, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, left)

	openCodePackage = func(string) (string, string, bool) { return srv.URL, hex.EncodeToString(sum[:]), true }
	for range 2 {
		path, err := openCodeBinary(context.Background(), dir, "x86_64", nil)
		require.NoError(t, err)
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, "the binary", string(b))
	}
	assert.Equal(t, 2, hits, "the second run uses the first's")

	openCodePackage = saved
	_, err = openCodeBinary(context.Background(), dir, "riscv64", nil)
	require.ErrorContains(t, err, "no OpenCode for a riscv64")
}

// The way back to a run names its agent and LLM server when the command
// line did: without them it starts Claude Code on OpenCode's box. What
// comes from onctl.yaml isn't repeated, as it applies again by itself.
func TestAttachArgs(t *testing.T) {
	var agent, url, model string
	cmd := &cobra.Command{}
	cmd.Flags().StringVar(&agent, "agent", agentClaude, "")
	cmd.Flags().StringVar(&url, "llm-base-url", "", "")
	cmd.Flags().StringVar(&model, "llm-model", "", "")
	assert.Empty(t, attachArgs(cmd))

	url = "http://from-the-file:1" // as applyAgentSettings sets it
	require.NoError(t, cmd.Flags().Set("agent", agentOpenCode))
	assert.Equal(t, []string{"--agent", "opencode"}, attachArgs(cmd))
	require.NoError(t, cmd.Flags().Set("llm-base-url", "http://llm:8080"))
	assert.Equal(t, []string{"--agent", "opencode", "--llm-base-url", "http://llm:8080"}, attachArgs(cmd))
}
