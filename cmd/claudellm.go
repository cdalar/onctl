package cmd

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/cdalar/onctl/pkg/harness"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/cobra"
)

// onctl agent --agent and --llm-base-url: which coding agent runs on the
// box, and a model of your own for it in place of Anthropic's API -- an
// LLM server (vLLM, llama-server, ...) on your network. Claude Code talks
// to its Anthropic Messages API (/v1/messages), OpenCode to its OpenAI one
// (/v1/chat/completions). No Claude login is read, or leaves this machine.

const (
	agentClaude   = "claude-code"
	agentOpenCode = "opencode"

	// envLLMAPIKey is the LLM server's API key, if it wants one: here, and
	// in OpenCode's environment on the box.
	envLLMAPIKey = "ONCTL_LLM_API_KEY"
	// llmNoKey is what the agent sends a server that wants no key; both
	// refuse to start without any.
	llmNoKey = "local"
	// openCodeConfig is OpenCode's configuration directory on the box.
	openCodeConfig = "~/.config/opencode"
)

var (
	claudeAgentArg   string
	claudeAgentBin   string
	claudeLLMBaseURL string
	claudeLLMModel   string

	// claudeAgent is --agent's, and claudeLLM --llm-base-url's, nil without
	// (resolveAgent).
	claudeAgent = boxrun.Claude
	claudeLLM   *llmServer
)

// llmServer is the LLM server a run uses.
type llmServer struct {
	Base  string // its URL, without the /v1
	Host  string
	Port  int
	TLS   bool
	Model string // "" for the only one it serves
	Key   string // "" when it wants none
}

// The agent settings' environment variables (agentsettings.go).
const (
	envTUIAgent   = "ONCTL_AGENT"
	envTUILLM     = "ONCTL_LLM_BASE_URL"
	envTUILLMName = "ONCTL_LLM_MODEL"
	envTUIAgBin   = "ONCTL_AGENT_BIN"
	envTUIEgress  = "ONCTL_EGRESS"
)

// resolveAgent checks --agent, --agent-bin and the --llm flags -- each the
// environment's or onctl.yaml's when not given (applyAgentSettings) --
// and sets claudeAgent and claudeLLM from them.
func resolveAgent(cmd *cobra.Command) error {
	applyAgentSettings(cmd)
	claudeAgent, claudeLLM = boxrun.Claude, nil
	switch claudeAgentArg {
	case "", agentClaude:
	case agentOpenCode:
		claudeAgent = boxrun.OpenCode
	default:
		return fmt.Errorf("--agent must be %s or %s", agentClaude, agentOpenCode)
	}
	if claudeAgentBin != "" {
		if st, err := os.Stat(claudeAgentBin); err != nil {
			return fmt.Errorf("--agent-bin: %w", err)
		} else if !st.Mode().IsRegular() {
			return fmt.Errorf("--agent-bin %s isn't a file", claudeAgentBin)
		}
	}
	if claudeLLMBaseURL == "" {
		if claudeLLMModel != "" {
			return errors.New("--llm-model names a model of the server at --llm-base-url: give that too (--model picks one of Claude's)")
		}
		if claudeAgent == boxrun.OpenCode {
			return errors.New("--agent opencode needs --llm-base-url, the LLM server it uses (http://host:port)")
		}
		return nil
	}
	s, err := parseLLMServer(claudeLLMBaseURL)
	if err != nil {
		return err
	}
	if strings.ContainsFunc(claudeLLMModel, unicode.IsControl) {
		return fmt.Errorf("--llm-model %q has a control character in it", claudeLLMModel)
	}
	s.Model, s.Key = claudeLLMModel, strings.TrimSpace(os.Getenv(envLLMAPIKey))
	if strings.ContainsFunc(s.Key, unicode.IsControl) {
		return fmt.Errorf("%s has a control character in it", envLLMAPIKey)
	}
	for _, f := range []string{"model", "effort", "claude-auth"} {
		if cmd.Flags().Changed(f) {
			return fmt.Errorf("--%s is for Anthropic's API, which a run with --llm-base-url doesn't use (--llm-model picks the server's model)", f)
		}
	}
	if claudeAgent != boxrun.Claude && claudeHandoff != "" {
		return errors.New("--handoff continues a Claude Code session, so it works with --agent claude-code only")
	}
	claudeLLM = s
	return nil
}

// parseLLMServer is the server at raw: http(s)://host[:port][/path], with
// or without the /v1 its API is under.
func parseLLMServer(raw string) (*llmServer, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, fmt.Errorf("--llm-base-url %q: use the server's URL, http://host:port", raw)
	}
	if u.User != nil {
		return nil, fmt.Errorf("--llm-base-url: leave credentials out of the URL; the server's API key goes in %s", envLLMAPIKey)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("--llm-base-url %q: leave out what comes after the path", raw)
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); strings.EqualFold(host, "localhost") || (ip != nil && (ip.IsLoopback() || ip.IsUnspecified())) {
		return nil, fmt.Errorf("--llm-base-url %s is the box itself, seen from the box: use an address the box reaches, such as this host's on the box's network", raw)
	}
	s := &llmServer{Host: host, TLS: u.Scheme == "https", Port: 80}
	if s.TLS {
		s.Port = 443
	}
	if p := u.Port(); p != "" {
		if s.Port, err = strconv.Atoi(p); err != nil || s.Port < 1 || s.Port > 65535 {
			return nil, fmt.Errorf("--llm-base-url %q: bad port", raw)
		}
	}
	u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/v1")
	s.Base = u.String()
	return s, nil
}

// env is the agent's environment on the box: key, or llmNoKey, under the
// name the agent reads it by.
func (s *llmServer) env(key string) string {
	if key == "" {
		key = llmNoKey
	}
	name := "ANTHROPIC_AUTH_TOKEN"
	if claudeAgent == boxrun.OpenCode {
		name = envLLMAPIKey
	}
	return "export " + name + "=" + boxrun.ShellQuote(key) + "\n"
}

// egressRule is the proxy's rule that lets the box reach the server -- that
// port of its host only -- and adds the key, if there is one.
func (s *llmServer) egressRule() (map[string]any, error) {
	rule := map[string]any{"host": s.Host, "ports": []int{s.Port}}
	if s.Key != "" {
		if !s.TLS {
			return nil, fmt.Errorf("--egress proxy adds %s to the box's requests over https only, and %s is http: use the server's https URL, or unset %s if it needs no key", envLLMAPIKey, s.Base, envLLMAPIKey)
		}
		rule["inject"] = map[string]any{"header": "Authorization", "prefix": "Bearer ", "from_secret": "llm"}
	}
	return rule, nil
}

// useAgent has o run --agent's agent, its binary sent from here when the
// box can't (--egress proxy) or isn't to (--agent-bin) download it.
func useAgent(o *boxrun.Options) {
	o.Agent = claudeAgent
	if claudeLLM != nil {
		o.LoginHint = ""
	}
	bin, a, progress := claudeAgentBin, claudeAgent, o.Progress
	// Claude Code is in the images --egress proxy's boxes run.
	if bin == "" && (claudeEgress == "" || a != boxrun.OpenCode) {
		return
	}
	o.Provide = func(ctx context.Context, box *boxSSH) error { return provideAgent(ctx, box, a, bin, progress) }
}

// attachArgs is the flags that come back to this run's agent: --agent and
// the LLM server's, when they were given on the command line (from the
// environment or onctl.yaml they apply again by themselves). Without them
// the hint would start Claude Code on OpenCode's box.
func attachArgs(cmd *cobra.Command) []string {
	var args []string
	for _, name := range []string{"agent", "llm-base-url", "llm-model"} {
		if f := cmd.Flags().Lookup(name); f != nil && f.Changed {
			args = append(args, "--"+name, f.Value.String())
		}
	}
	return args
}

// provideAgent puts bin on the box as a's command, or without one the
// pinned OpenCode, downloaded here once, unless the box has an OpenCode.
func provideAgent(ctx context.Context, box *boxSSH, a *boxrun.Agent, bin string, progress io.Writer) error {
	target := `"$HOME/` + a.BinDir + "/" + a.Bin + `"`
	if bin == "" {
		if box.Run(ctx, "test -x "+target+" || command -v "+a.Bin+" >/dev/null", nil) == nil {
			return nil
		}
		machine, err := box.Output(ctx, "uname -m")
		if err != nil {
			return err
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		if bin, err = openCodeBinary(ctx, filepath.Join(home, boxrun.CLI.Dir, "cache"), strings.TrimSpace(string(machine)), progress); err != nil {
			return err
		}
	}
	f, err := os.Open(bin)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if progress != nil {
		_, _ = fmt.Fprintf(progress, "Copying %s to %s...\n", a.Title, box.Name)
	}
	return box.Run(ctx, `mkdir -p "$HOME/`+a.BinDir+`" && cat >`+target+`.new && chmod 755 `+target+`.new && mv -f `+target+`.new `+target, f)
}

// openCodePackage is boxrun.OpenCodePackage. A variable for tests.
var openCodePackage = boxrun.OpenCodePackage

// openCodeBinary is the pinned OpenCode for a box of machine in dir,
// downloaded there the first time and checked against its checksum.
func openCodeBinary(ctx context.Context, dir, machine string, progress io.Writer) (string, error) {
	src, sum, ok := openCodePackage(machine)
	if !ok {
		return "", fmt.Errorf("there's no OpenCode for a %s box", machine)
	}
	path := filepath.Join(dir, "opencode-"+boxrun.OpenCodeVersion+"-"+machine)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	if progress != nil {
		_, _ = fmt.Fprintf(progress, "Downloading OpenCode %s here, once (the box can't)...\n", boxrun.OpenCodeVersion)
	}
	hint := "; on a host without internet access, give its Linux binary with --agent-bin"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return "", err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("downloading OpenCode: %w%s", err, hint)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("downloading OpenCode: %s answered %s%s", src, res.Status, hint)
	}
	tgz, err := os.CreateTemp(dir, "opencode-*.tgz")
	if err != nil {
		return "", err
	}
	defer func() { _ = tgz.Close(); _ = os.Remove(tgz.Name()) }()
	h := sha512.New()
	if _, err := io.Copy(io.MultiWriter(tgz, h), res.Body); err != nil {
		return "", fmt.Errorf("downloading OpenCode: %w%s", err, hint)
	}
	// Checked whole before any of it is unpacked.
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return "", fmt.Errorf("OpenCode from %s has the wrong checksum: SHA-512 %s, not %s", src, got, sum)
	}
	if _, err := tgz.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	zr, err := gzip.NewReader(tgz)
	if err != nil {
		return "", err
	}
	for tr := tar.NewReader(zr); ; {
		hdr, err := tr.Next()
		if err != nil {
			return "", fmt.Errorf("no package/bin/opencode in %s: %w", src, err)
		}
		if hdr.Name != "package/bin/opencode" {
			continue
		}
		out, err := os.CreateTemp(dir, "opencode-*.new")
		if err != nil {
			return "", err
		}
		defer func() { _ = os.Remove(out.Name()) }()
		_, err = io.Copy(out, tr)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return "", err
		}
		return path, os.Rename(out.Name(), path)
	}
}

// useRunModel settles the run's model: the LLM server's with
// --llm-base-url, which the box is asked for and the agent pointed at
// while the box is prepared, after your configuration and the harness h
// are on it; else Claude's (useModel).
func useRunModel(o *boxrun.Options, h *harness.Harness) error {
	if claudeLLM == nil {
		return useModel(o, h, claudeModelFlags())
	}
	s, a, progress := *claudeLLM, claudeAgent, o.Progress
	o.ExtraLabels = boxrun.ModelChoice{Model: s.Model}.Labels()
	if a == boxrun.OpenCode && h != nil && slices.Contains(h.Managed, "managed-settings.json") && progress != nil {
		_, _ = fmt.Fprintf(progress, "warning: OpenCode gets the harness %s's CLAUDE.md as instructions, but doesn't enforce its managed-settings.json.\n", h.Label)
	}
	configureAfter(o, func(ctx context.Context, box *boxSSH) error {
		out, err := box.OutputWith(ctx, llmSetupScript(s, a), strings.NewReader(s.boxKey()))
		if err != nil {
			// The script says why on stdout (fail in llmPickModel); its
			// "exit status 3" alone wouldn't tell you.
			if why := strings.TrimSpace(string(out)); why != "" {
				return fmt.Errorf("setting %s up for the LLM at %s: %s", a.Title, s.Base, why)
			}
			return fmt.Errorf("setting %s up for the LLM at %s: %w", a.Title, s.Base, err)
		}
		if progress != nil {
			_, _ = fmt.Fprintf(progress, "Model: %s at %s\n", strings.TrimSpace(string(out)), s.Base)
		}
		return nil
	})
	return nil
}

// boxKey is the key the box itself uses: none under --egress proxy, whose
// proxy adds it.
func (s *llmServer) boxKey() string {
	if claudeEgress != "" {
		return ""
	}
	return s.Key
}

// configureAfter adds f to what configures o's agent on the box, after the
// rest.
func configureAfter(o *boxrun.Options, f func(context.Context, *boxSSH) error) {
	before := o.Configure
	o.Configure = func(ctx context.Context, box *boxSSH) error {
		if before != nil {
			if err := before(ctx, box); err != nil {
				return err
			}
		}
		return f(ctx, box)
	}
}

// instruct adds note to what o's agent is told besides its task: Claude's
// system prompt, or OpenCode's global AGENTS.md (after llmSetupScript has
// written it).
func instruct(o *boxrun.Options, note string) {
	if claudeAgent != boxrun.OpenCode {
		// One flag for every note: given twice, claude keeps the last.
		const flag = "--append-system-prompt"
		o.Args = slices.Clone(o.Args)
		if i := slices.Index(o.Args, flag); i >= 0 && i+1 < len(o.Args) {
			o.Args[i+1] += "\n\n" + note
			return
		}
		o.Args = append(o.Args, flag, note)
		return
	}
	configureAfter(o, func(ctx context.Context, box *boxSSH) error {
		return box.Run(ctx, "cat >>"+openCodeConfig+"/AGENTS.md", strings.NewReader("\n"+note+"\n"))
	})
}

// llmSetupScript finds the server's model from the box, with its key on
// stdin, and points the agent at it. It prints the model and its context
// window. Exits 3 when there's no model to use, with why as its output.
func llmSetupScript(s llmServer, a *boxrun.Agent) string {
	script := `set -e
llm=` + boxrun.ShellQuote(s.Base) + `
model=` + boxrun.ShellQuote(s.Model) + `
key=$(cat)
ask() { printf 'Authorization: Bearer %s\n' "${key:-` + llmNoKey + `}" | curl -fsS -m 20 -H @- "$llm$1"; }
` + llmPickModel
	if a == boxrun.OpenCode {
		script += llmOpenCodeSetup
	} else {
		script += llmClaudeSettings("")
	}
	return script + `echo "$model ($window tokens of context)"` + "\n"
}

// llmPickModel settles model -- the one the server has, when none is named
// -- and window, its context: vLLM says it with the model, llama-server in
// /props, where n_ctx is already what one slot gets: dividing it by the
// slots gave a quarter of the context. fail says why on stdout, which is all of the
// script's output a box's run keeps (useRunModel puts it in its error),
// and exits 3.
const llmPickModel = `fail() { echo "$*"; exit 3; }
if models=$(ask /v1/models); then
  if [ -z "$model" ]; then
    if [ "$(printf '%s' "$models" | jq '.data | length')" != 1 ]; then
      fail "the LLM at $llm serves these models; pick one with --llm-model: $(printf '%s' "$models" | jq -r '[.data[].id] | join(", ")')"
    fi
    model=$(printf '%s' "$models" | jq -r '.data[0].id')
  elif ! printf '%s' "$models" | jq -e --arg m "$model" 'any(.data[]; .id == $m)' >/dev/null; then
    fail "the LLM at $llm doesn't serve $model, only: $(printf '%s' "$models" | jq -r '[.data[].id] | join(", ")')"
  fi
else
  fail "the LLM didn't answer at $llm/v1/models"
fi
window=$(printf '%s' "$models" | jq -r --arg m "$model" 'first(.data[] | select(.id == $m) | .max_model_len // empty)')
[ -n "$window" ] || window=$(ask /props 2>/dev/null | jq -r '.default_generation_settings.n_ctx | floor' 2>/dev/null) || window=
case $window in ''|*[!0-9]*|0) window=32768 ;; esac
`

// llmOpenCodeSetup configures OpenCode on the box for llm's model: every
// tool allowed (the box is its sandbox), no self-update and no sharing. llm
// is the only provider on: an attached OpenCode otherwise starts with one of
// its own hosted models, and sends the project there.
// The key stays out of the file. Its AGENTS.md is your CLAUDE.md and the
// harness's, which it doesn't read otherwise; CLAUDE.md's own @file
// imports are put in, one level deep.
const llmOpenCodeSetup = `mkdir -p ` + openCodeConfig + `
jq -n --arg u "$llm/v1" --arg m "$model" --argjson w "$window" '{
  "$schema": "https://opencode.ai/config.json", update: "disable", share: "disabled",
  permissions: [{action: "*", resource: "*", effect: "allow"}],
  model: ("local/" + $m), enabled_providers: ["local"],
  providers: {local: {name: "Local LLM", env: ["` + envLLMAPIKey + `"],
    package: "@opencode/ai/providers/openai-compatible", settings: {baseURL: $u},
    models: {($m): {name: $m, limit: {context: $w, output: ([8192, ($w / 4 | floor)] | min)}}}}}}' > ` + openCodeConfig + `/opencode.jsonc
for f in ~/.claude/CLAUDE.md ` + harness.ManagedDir + `/CLAUDE.md; do
  [ -f "$f" ] || continue
  while IFS= read -r line || [ -n "$line" ]; do
    i=${line#@}; case $i in "~/"*) i=$HOME/${i#"~/"} ;; /*) ;; *) i=$(dirname "$f")/$i ;; esac
    if [ "$line" != "${line#@}" ] && [ -f "$i" ]; then cat "$i"; echo; else printf '%s\n' "$line"; fi
  done < "$f"
  echo
done > ` + openCodeConfig + `/AGENTS.md
`

// llmClaudeSettings points Claude Code at llm's model -- every model alias,
// so neither /model nor a subagent asks for one the server doesn't have --
// tells it the window to compact within (it assumes 1M tokens for a model
// it doesn't know, and the server would refuse the request long before),
// and turns off its self-update and telemetry. What else settings.json has
// is kept, less its model. token is the key to write there; "" leaves it
// to Claude's environment.
func llmClaudeSettings(token string) string {
	return `mkdir -p ~/.claude
s=~/.claude/settings.json
[ -s "$s" ] || echo '{}' > "$s"
jq --arg u "$llm" --arg m "$model" --arg w "$window" --arg k ` + boxrun.ShellQuote(token) + ` 'del(.model) | .env = ((.env // {}) + {
  ANTHROPIC_BASE_URL: $u, ANTHROPIC_MODEL: $m,
  ANTHROPIC_DEFAULT_OPUS_MODEL: $m, ANTHROPIC_DEFAULT_SONNET_MODEL: $m,
  ANTHROPIC_DEFAULT_HAIKU_MODEL: $m, ANTHROPIC_SMALL_FAST_MODEL: $m,
  CLAUDE_CODE_MAX_CONTEXT_TOKENS: $w, CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: "1", DISABLE_AUTOUPDATER: "1"}
  + (if $k == "" then {} else {ANTHROPIC_AUTH_TOKEN: $k} end))' "$s" > "$s.new"
mv "$s.new" "$s"
`
}

func init() {
	claudeCmd.Flags().StringVar(&claudeAgentArg, "agent", agentClaude, "coding agent to run on the box: "+agentClaude+", or "+agentOpenCode+" (OpenCode "+boxrun.OpenCodeVersion+", with --llm-base-url)")
	_ = claudeCmd.RegisterFlagCompletionFunc("agent", cobra.FixedCompletions([]string{agentClaude, agentOpenCode}, cobra.ShellCompDirectiveNoFileComp))
	claudeCmd.Flags().StringVar(&claudeAgentBin, "agent-bin", "", "the agent's Linux binary on this machine, to put on the box instead of one downloaded (a host without internet access)")
	claudeCmd.Flags().StringVar(&claudeLLMBaseURL, "llm-base-url", "", "use this LLM server instead of Anthropic's API, without a Claude login: its URL as the box reaches it (http://host:port). It must serve Anthropic's Messages API for claude-code, OpenAI's chat completions for opencode; its API key, if it wants one, goes in "+envLLMAPIKey)
	claudeCmd.Flags().StringVar(&claudeLLMModel, "llm-model", "", "the --llm-base-url server's model to use (default: the one it serves)")
}
