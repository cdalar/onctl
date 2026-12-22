package run

import (
	"encoding/json"
	"fmt"
	"strings"
)

// The agent on a box says what it is doing itself: Claude Code's hooks and
// OpenCode's plugin call one script, AgentStatusBin, which keeps it in
// AgentStatusFile. Its words are herdr's, which the Board already reads:
// working, blocked (a question or a permission for you), done (its turn
// ended: your move), idle, ended. It comes from the agent, not the
// multiplexer, so a session in tmux says it too. See
// docs/plans/agent-status-push.md.

const (
	// AgentStatusFile is the agent's status on the box:
	// {"status","error","updated"}.
	AgentStatusFile = "$HOME/.boxctl/agent-status.json"
	// AgentStatusBin writes AgentStatusFile: onctl-status STATUS [ERROR].
	AgentStatusBin = "$HOME/.boxctl/bin/onctl-status"
	// openCodeStatusPlugin is OpenCode's global plugin directory for it,
	// which OpenCode loads by itself.
	openCodeStatusPlugin = "$HOME/.config/opencode/plugins/onctl-status"
)

// agentStatusScript is AgentStatusBin. It writes only a change, at once
// (a temporary file moved over the old), and never prints: some of
// Claude's hooks add what they print to its context.
const agentStatusScript = `#!/bin/sh
# onctl-status STATUS [ERROR]: what the agent on this box is doing, for
# onctl's Board. Claude Code's hooks and OpenCode's onctl-status plugin
# call it.
f="$HOME/.boxctl/agent-status.json"
s=$(printf %s "$1" | tr -cd 'a-z')
e=$(printf %s "$2" | tr -d '"\\' | tr '\n\r\t' '   ' | cut -c1-300)
[ -n "$s" ] || exit 0
mkdir -p "${f%/*}" 2>/dev/null
if [ -z "$e" ] && grep -q "\"status\":\"$s\"" "$f" 2>/dev/null; then exit 0; fi
printf '{"status":"%s","error":"%s","updated":"%s"}\n' "$s" "$e" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$f.tmp" 2>/dev/null && mv "$f.tmp" "$f" 2>/dev/null
exit 0
`

// claudeStatusHooks are the Claude Code hook events, with their matcher,
// and the status each one means. A Notification is matched to its kind:
// the one Claude sends after a minute waiting for a prompt would turn its
// done into blocked.
var claudeStatusHooks = []struct{ event, matcher, status string }{
	{"SessionStart", "", "idle"},
	{"UserPromptSubmit", "", "working"},
	{"PostToolUse", "", "working"},                                      // a permission given, or a question answered
	{"PreToolUse", "AskUserQuestion", "blocked"},                        // a question for you
	{"Notification", "permission_prompt|elicitation_dialog", "blocked"}, // a permission for you
	{"Stop", "", "done"},                                                // its turn ended: your move
	{"SessionEnd", "", "ended"},
}

// ClaudeStatusHooks is the "hooks" value of the settings.json a box's
// Claude gets: each event runs AgentStatusBin with its status.
func ClaudeStatusHooks() json.RawMessage {
	hooks := map[string][]any{}
	for _, h := range claudeStatusHooks {
		entry := map[string]any{"hooks": []any{map[string]any{
			"type":    "command",
			"command": fmt.Sprintf(`%s %s >/dev/null 2>&1 || true`, AgentStatusBin, h.status),
		}}}
		if h.matcher != "" {
			entry["matcher"] = h.matcher
		}
		hooks[h.event] = append(hooks[h.event], entry)
	}
	raw, err := json.Marshal(hooks)
	if err != nil {
		panic(err) // a fixed map of strings
	}
	return raw
}

// openCodeStatusPluginJS is the OpenCode plugin: it follows OpenCode's
// event stream and runs AgentStatusBin as Claude's hooks do.
const openCodeStatusPluginJS = `// onctl-status: what OpenCode is doing on this box, for onctl's Board.
// It runs ~/.boxctl/bin/onctl-status, as Claude Code's hooks do.
import { execFile } from "node:child_process"
import { homedir } from "node:os"

const bin = homedir() + "/.boxctl/bin/onctl-status"

// statusOf is the status an OpenCode event means, "" for none.
export function statusOf(type) {
  switch (type) {
    case "session.execution.started":
    case "permission.replied":
    case "form.replied":
    case "form.cancelled":
      return "working"
    case "permission.asked":
    case "form.created":
      return "blocked"
    case "session.idle":
    case "session.execution.succeeded":
      return "done"
    case "session.execution.failed":
      return "failed"
  }
  return ""
}

export default {
  id: "onctl-status",
  async setup(ctx) {
    const controller = new AbortController()
    ;(async () => {
      for await (const event of ctx.event.subscribe({ signal: controller.signal })) {
        const status = statusOf(event.type)
        if (status === "failed") execFile(bin, ["done", "the run failed"], () => {})
        else if (status) execFile(bin, [status], () => {})
      }
    })().catch(() => {})
    return () => controller.abort()
  },
}
`

// AgentStatusSetupScript puts AgentStatusBin and OpenCode's plugin on the
// box, and marks the agent idle until it says otherwise: a box kept from
// an earlier session doesn't still say what that one was doing.
func AgentStatusSetupScript() string {
	return strings.Join([]string{
		`mkdir -p "${HOME}/.boxctl/bin" "` + openCodeStatusPlugin + `"`,
		`cat >"` + AgentStatusBin + `" <<'ONCTL_STATUS_EOF'
` + agentStatusScript + `ONCTL_STATUS_EOF`,
		`chmod 0755 "` + AgentStatusBin + `"`,
		`cat >"` + openCodeStatusPlugin + `/index.js" <<'ONCTL_PLUGIN_EOF'
` + openCodeStatusPluginJS + `ONCTL_PLUGIN_EOF`,
		`rm -f "` + AgentStatusFile + `"`,
		`"` + AgentStatusBin + `" idle`,
	}, "\n") + "\n"
}

// agentSaid is when AgentStatusFile's content raw was written, "" for
// none.
func agentSaid(raw string) string {
	var v struct {
		Updated string `json:"updated"`
	}
	_ = json.Unmarshal([]byte(raw), &v)
	return v.Updated
}

// agentStatus is the status in AgentStatusFile's content raw, "" for none:
// a session that ended is stopped, as herdr says of one.
func agentStatus(raw string) string {
	var v struct {
		Status string `json:"status"`
	}
	if json.Unmarshal([]byte(raw), &v) != nil {
		return ""
	}
	if v.Status == "ended" {
		return Stopped
	}
	return v.Status
}
