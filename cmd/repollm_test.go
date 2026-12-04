package cmd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The page has no gh: its repo list is GitHub's API, asked with the
// token from the page, every page of it.
func TestListGitHubReposWith_PagesWithTheToken(t *testing.T) {
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		assert.Equal(t, "/user/repos", r.URL.Path)
		page := r.URL.Query().Get("page")
		pages = append(pages, page)
		n := repoPageSize
		if page == "2" {
			n = 1 // a short page is the last
		}
		repos := make([]map[string]any, n)
		for i := range repos {
			repos[i] = map[string]any{"full_name": fmt.Sprintf("o/r%s-%d", page, i)}
		}
		_ = json.NewEncoder(w).Encode(repos)
	}))
	defer srv.Close()
	old := githubAPI
	githubAPI = srv.URL
	t.Cleanup(func() { githubAPI = old })

	repos, err := listGitHubReposWith(context.Background(), srv.Client(), "tok")
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "2"}, pages)
	assert.Len(t, repos, repoPageSize+1)
}

// Without a token there is nothing to list with: say where to add one,
// rather than asking GitHub and showing its 401.
func TestListGitHubReposWith_NoTokenSaysWhereToAddOne(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()
	old := githubAPI
	githubAPI = srv.URL
	t.Cleanup(func() { githubAPI = old })

	_, err := listGitHubReposWith(context.Background(), srv.Client(), "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Tokens")
	assert.False(t, called)
}

func TestListGitHubReposWith_GitHubsRefusal(t *testing.T) {
	for status, want := range map[int]string{
		http.StatusUnauthorized: "refused the token",
		http.StatusForbidden:    "API rate limit exceeded",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"message":"API rate limit exceeded"}`))
		}))
		old := githubAPI
		githubAPI = srv.URL
		_, err := listGitHubReposWith(context.Background(), srv.Client(), "tok")
		githubAPI = old
		srv.Close()
		require.Error(t, err)
		assert.Contains(t, err.Error(), want)
	}
}

// fakeLLMHost puts ip and curl on PATH as a box on aimax sees them: the
// gateway at 10.9.0.1, and llama-server there answering models and props
// (or, with down, not at all).
func fakeLLMHost(t *testing.T, down bool) (env []string, home string) {
	t.Helper()
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s isn't installed", tool)
		}
	}
	bin, home := t.TempDir(), t.TempDir()
	write := func(name, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755))
	}
	write("ip", "echo 'default via 10.9.0.1 dev eth0'\necho '10.9.0.0/24 dev eth0 proto kernel scope link src 10.9.0.5'\n")
	curl := `for a; do url=$a; done
case $url in
  http://10.9.0.1:8080/v1/models) echo '{"data":[{"id":"gemma-x"}]}' ;;
  http://10.9.0.1:8080/props) echo '{"total_slots":4,"default_generation_settings":{"n_ctx":262144}}' ;;
  *) exit 22 ;;
esac
`
	if down {
		curl = "exit 7\n"
	}
	write("curl", curl)
	return append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "HOME="+home), home
}

// Claude Code on the box talks to aimax's model, not Anthropic's API --
// every alias, so /model can't switch back to it -- and compacts within
// the context one llama-server slot has: told the 1M it assumes for a
// model it doesn't know, it would send requests llama-server refuses.
// The image's own ~/.claude.json is kept, and the clone is trusted, so
// the session opens at the prompt rather than at first-run questions.
func TestLLMClaudeSetup_PointsClaudeAtTheHostsModel(t *testing.T) {
	env, home := fakeLLMHost(t, false)
	require.NoError(t, os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"installMethod":"native"}`), 0o644))

	c := exec.Command("bash", "-c", "set -e\n"+llmDetect+llmClaudeSetup("/root/hello")+`echo "$model"`)
	c.Env = env
	out, err := c.CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Equal(t, "gemma-x\n", string(out))

	var settings struct{ Env map[string]string }
	b, err := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &settings))
	assert.Equal(t, "http://10.9.0.1:8080", settings.Env["ANTHROPIC_BASE_URL"])
	assert.NotEmpty(t, settings.Env["ANTHROPIC_AUTH_TOKEN"])
	for _, k := range []string{"ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_SMALL_FAST_MODEL"} {
		assert.Equal(t, "gemma-x", settings.Env[k], k)
	}
	assert.Equal(t, "65536", settings.Env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"], "262144 over 4 slots")

	var state map[string]any
	b, err = os.ReadFile(filepath.Join(home, ".claude.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &state))
	assert.Equal(t, "native", state["installMethod"])
	assert.Equal(t, true, state["hasCompletedOnboarding"])
	assert.Equal(t, map[string]any{"/root/hello": map[string]any{"hasTrustDialogAccepted": true}}, state["projects"])
}

// A box that can't reach the model says so and stops, before cloning
// anything or setting Claude up to talk to nothing.
func TestLLMSessionScript_StopsWhenTheModelDoesntAnswer(t *testing.T) {
	env, home := fakeLLMHost(t, true)
	c := exec.Command("bash", "-c", llmSessionScript("o/hello", "onctl/abc", ""))
	c.Env = env
	out, err := c.CombinedOutput()
	var ee *exec.ExitError
	require.ErrorAs(t, err, &ee)
	assert.Equal(t, 3, ee.ExitCode())
	assert.Contains(t, string(out), "local LLM didn't answer at http://10.9.0.1:8080")
	assert.NoFileExists(t, filepath.Join(home, ".claude", "settings.json"))
}

// A private repository's token reaches git as a header for the clone
// only: not in the URL, which git keeps as the clone's origin, and not
// exported to what runs after it.
func TestLLMSessionScript_TokenIsOnlyAHeaderForTheClone(t *testing.T) {
	s := llmSessionScript("o/secret", "onctl/abc", "ghp_tok")
	assert.NotContains(t, s, "ghp_tok", "only its base64, in the header")
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:ghp_tok"))
	assert.Contains(t, s, "GIT_CONFIG_VALUE_0='Authorization: Basic "+basic+"'")
	assert.Contains(t, s, "'https://github.com/o/secret.git'")
	clone := strings.Index(s, "git clone")
	unset := strings.Index(s, "unset GIT_CONFIG_COUNT")
	assert.Greater(t, unset, clone, "unset after the clone")
	assert.Less(t, unset, strings.Index(s, "~/.claude"), "and before anything else")

	assert.NotContains(t, llmSessionScript("o/public", "onctl/abc", ""), "export GIT_CONFIG")
}

func TestLLMSessionImage(t *testing.T) {
	assert.Equal(t, "claude-agent-go", llmSessionImage("Go"))
	assert.Equal(t, "claude-agent", llmSessionImage("TypeScript"))
	assert.Equal(t, "claude-agent", llmSessionImage(""))
}

// In the page, enter on :repos is a local LLM session, not "make
// active": there is no ~/.onctl to keep an active repo in.
func TestReposEnterInPageStartsASession(t *testing.T) {
	var got string
	old := repoInPage
	repoInPage = func(m tuiModel, repo string) (tea.Model, tea.Cmd) {
		got = repo
		return m, nil
	}
	t.Cleanup(func() { repoInPage = old })

	m := listed(t, tuiFixture(), 140, 40)
	m.repos = []ghRepo{{FullName: "o/one"}, {FullName: "o/two"}}
	m.push(page{kind: pageTable, view: reposView, sortCol: -1})
	for _, key := range []string{"enter", "a"} {
		got = ""
		_, _ = press(t, m, key)
		assert.Equal(t, "o/one", got, key)
	}
}
