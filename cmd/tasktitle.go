package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"
)

// A task added on the Board gets a title: what its row and its issue
// show, while the agent gets the whole description. A model writes it --
// the LLM server in the agent settings when there is one, else Claude
// Code on this machine (claude -p) -- and the description's first
// sentence, cut short, stands in when neither answers.

const (
	// titleMax is the longest description that is its own title, and
	// the longest title kept.
	titleMax = 60
	// titleWait is how long each model gets to answer.
	titleWait = 20 * time.Second
	// titlePrompt goes before the description.
	titlePrompt = "Write a short title, at most 8 words, for this software task. Reply with the title only: no quotes, no punctuation at the end.\n\nThe task:\n"
)

// taskTitle is the title of a task described as desc: desc itself when
// it is one short line, else a model's, else desc's first sentence.
func taskTitle(ctx context.Context, desc string) string {
	desc = strings.TrimSpace(desc)
	if !strings.Contains(desc, "\n") && utf8.RuneCountInString(desc) <= titleMax {
		return desc
	}
	for _, ask := range titleModels() {
		c, cancel := context.WithTimeout(ctx, titleWait)
		t, err := ask(c, titlePrompt+desc)
		cancel()
		if t = cleanTitle(t); err == nil && t != "" {
			return t
		}
		log.Println("[DEBUG] a task's title from a model:", err)
	}
	return firstSentence(desc)
}

// titleModels are the models asked for a title, in turn. A variable for
// tests, which ask none.
var titleModels = func() []func(context.Context, string) (string, error) {
	var asks []func(context.Context, string) (string, error)
	file := agentFileSettings()
	if base, _ := findAgentSetting("llmBaseURL").value(file); base != "" {
		model, _ := findAgentSetting("llmModel").value(file)
		agent, _ := findAgentSetting("name").value(file)
		asks = append(asks, func(ctx context.Context, prompt string) (string, error) {
			return askLLMServer(ctx, base, model, agent == agentOpenCode, prompt)
		})
	}
	return append(asks, askClaudeCode)
}

// askClaudeCode is Claude Code's answer to prompt: claude -p on Haiku,
// with no tools, MCP servers or settings files, and nothing saved.
func askClaudeCode(ctx context.Context, prompt string) (string, error) {
	bin, err := exec.LookPath("claude")
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, bin, "-p", "--model", "haiku", "--no-session-persistence",
		"--tools", "", "--strict-mcp-config", "--setting-sources", "")
	cmd.Stdin = strings.NewReader(prompt)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("claude -p: %w", err)
	}
	return string(out), nil
}

// askLLMServer is the answer of the LLM server at base to prompt: through
// OpenAI's chat completions when the agent is OpenCode, else Anthropic's
// Messages API -- the API the agent itself talks to it in.
func askLLMServer(ctx context.Context, base, model string, openAI bool, prompt string) (string, error) {
	s, err := parseLLMServer(base)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(os.Getenv(envLLMAPIKey))
	if key == "" {
		key = llmNoKey
	}
	req := map[string]any{"max_tokens": 64, "messages": []map[string]string{{"role": "user", "content": prompt}}}
	if model != "" {
		req["model"] = model
	}
	path := "/v1/messages"
	if openAI {
		path = "/v1/chat/completions"
	} else if model == "" {
		req["model"] = "default" // required by the API; a server with one model ignores it
	}
	body, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, s.Base+path, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("x-api-key", key)
	r.Header.Set("anthropic-version", "2023-06-01")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s%s: %s", s.Base, path, resp.Status)
	}
	var out struct {
		Content []struct{ Type, Text string } `json:"content"` // Messages
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"` // chat completions
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return "", err
	}
	for _, c := range out.Content {
		if c.Type == "text" {
			return c.Text, nil
		}
	}
	if len(out.Choices) > 0 {
		return out.Choices[0].Message.Content, nil
	}
	return "", errors.New("the LLM server's answer had no text")
}

// cleanTitle is a model's answer as a title: its first line with text,
// without quotes, markdown or a full stop; "" when it has none.
func cleanTitle(s string) string {
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.Trim(strings.TrimSpace(line), "\"'`*#_ ")
		line = strings.TrimSuffix(strings.TrimPrefix(line, "Title:"), ".")
		if line = strings.TrimSpace(line); line != "" {
			return cut(line, titleMax)
		}
	}
	return ""
}

// firstSentence is desc's first sentence, or first line, cut short.
func firstSentence(desc string) string {
	s, _, _ := strings.Cut(desc, "\n")
	if i := strings.Index(s, ". "); i > 0 {
		s = s[:i]
	}
	return cut(strings.TrimSuffix(strings.TrimSpace(s), "."), titleMax)
}
