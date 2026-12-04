package cmd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// A local LLM session, what enter on :repos starts in the browser build
// (browserrepos_js.go): a new box on boxes -- which run on aimax, next
// to its llama-server -- with the repository cloned on a new branch and
// Claude Code set up to talk to that llama-server instead of Anthropic's
// API. llama-server answers Anthropic's Messages API at /v1/messages,
// and a box reaches it at its default gateway, the host.

// llmPort is the llama-server a session uses: gemma, the larger of the
// two models aimax serves (qwen is on 8081).
const llmPort = 8080

// llmSessionImage is the box's image for a repository whose GitHub
// language is language: claude-agent, with Go for a Go repository, as
// `onctl claude` picks for a project with a go.mod.
func llmSessionImage(language string) string {
	if language == "Go" {
		return claudeGoImage
	}
	return claudeDefaultImage
}

// llmSessionScript sets a new box up for a session on repo: the host's
// llama-server found (llmDetect), the repository cloned on branch at
// boxrun.RepoDir -- token, for a private one, is sent as a header and
// never written to the clone's config -- and Claude Code pointed at the
// model (llmClaudeSetup). It prints the model's name. Exits 3 when
// llama-server doesn't answer, with why on stderr.
func llmSessionScript(repo, branch, token string) string {
	dir := boxrun.RepoDir(repo)
	var auth string
	if token != "" {
		basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
		auth = "export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=http.https://github.com/.extraheader GIT_CONFIG_VALUE_0=" +
			boxrun.ShellQuote("Authorization: Basic "+basic) + "\n"
	}
	return "set -e\n" + llmDetect + auth +
		boxrun.CloneScript("https://github.com/"+repo+".git", dir, branch) +
		"\nunset GIT_CONFIG_COUNT GIT_CONFIG_KEY_0 GIT_CONFIG_VALUE_0\n" +
		llmClaudeSetup(dir) + `echo "$model"` + "\n"
}

// llmDetect finds the host's llama-server, at the box's default gateway,
// and sets llm (its URL), model (the one it serves) and window (the
// context a request gets: one slot's share of llama-server's).
var llmDetect = fmt.Sprintf(`gw=$(ip route | awk '/^default/ {print $3; exit}')
llm="http://$gw:%d"
models=$(curl -fsS -m 10 "$llm/v1/models") || { echo "aimax's local LLM didn't answer at $llm" >&2; exit 3; }
model=$(printf '%%s' "$models" | jq -r '.data[0].id')
window=$(curl -fsS -m 10 "$llm/props" | jq -r '(.default_generation_settings.n_ctx / (.total_slots // 1)) | floor' 2>/dev/null) || window=
case $window in ''|*[!0-9]*|0) window=32768 ;; esac
`, llmPort)

// llmClaudeSetup points Claude Code at llmDetect's model -- every model
// alias, so /model can't send it to Anthropic's API -- tells it the
// window to compact within (it assumes 1M tokens for a model it doesn't
// know, and llama-server would refuse the request long before), and
// answers its first-run questions and trusts dir, so the session opens
// straight at the prompt. ~/.claude.json keeps what the image put there.
func llmClaudeSetup(dir string) string {
	return `mkdir -p ~/.claude
jq -n --arg u "$llm" --arg m "$model" --arg w "$window" '{env: {
  ANTHROPIC_BASE_URL: $u, ANTHROPIC_AUTH_TOKEN: "local", ANTHROPIC_MODEL: $m,
  ANTHROPIC_DEFAULT_OPUS_MODEL: $m, ANTHROPIC_DEFAULT_SONNET_MODEL: $m,
  ANTHROPIC_DEFAULT_HAIKU_MODEL: $m, ANTHROPIC_SMALL_FAST_MODEL: $m,
  CLAUDE_CODE_MAX_CONTEXT_TOKENS: $w, CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: "1"}}' > ~/.claude/settings.json
f=~/.claude.json
[ -s "$f" ] || echo '{}' > "$f"
jq --arg d ` + boxrun.ShellQuote(dir) + ` '.hasCompletedOnboarding = true | .projects[$d].hasTrustDialogAccepted = true' "$f" > "$f.new"
mv "$f.new" "$f"
`
}

// githubAPI is GitHub's REST API. A variable for tests.
var githubAPI = "https://api.github.com"

// listGitHubReposWith is listGitHubRepos without gh: GitHub's API
// asked directly with token, as the browser build does (a page can't
// run gh; api.github.com answers cross-origin requests).
func listGitHubReposWith(ctx context.Context, hc *http.Client, token string) ([]ghRepo, error) {
	if token == "" {
		return nil, errors.New("listing your repositories needs a GitHub token: add one under Tokens, above the terminal")
	}
	var repos []ghRepo
	for page := 1; page <= repoMaxPages; page++ {
		url := fmt.Sprintf("%s/user/repos?sort=pushed&direction=desc&per_page=%d&page=%d", githubAPI, repoPageSize, page)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/vnd.github+json")
		res, err := hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("asking GitHub: %w", err)
		}
		body, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("reading GitHub's answer: %w", err)
		}
		if res.StatusCode != http.StatusOK {
			return nil, githubError(res.StatusCode, body)
		}
		got, err := parseRepoPage(body)
		if err != nil {
			return nil, err
		}
		repos = append(repos, got...)
		if len(got) < repoPageSize {
			break
		}
	}
	return repos, nil
}

// githubError is GitHub's refusal, in its own words when it gave some.
func githubError(status int, body []byte) error {
	if status == http.StatusUnauthorized {
		return errors.New("GitHub refused the token (401): check it under Tokens")
	}
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &e) == nil && e.Message != "" {
		return fmt.Errorf("GitHub answered %d: %s", status, e.Message)
	}
	return fmt.Errorf("GitHub answered %d", status)
}
