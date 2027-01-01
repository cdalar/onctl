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
	// TaskDoneBin is how the agent says its task is finished, which only
	// it can know: its turn ending (done, above) is not that. A harness
	// tells it when to run it (pr-merge: once merged). It writes
	// TaskDoneFile, which StatusScript reports and the Board turns into
	// the task's done. Your next prompt takes the file away again.
	TaskDoneBin  = "$HOME/.boxctl/bin/onctl-task-done"
	TaskDoneFile = "$HOME/.boxctl/task-done"
	// StatusPort is the vsock port a box with a vsock device (-p fc)
	// serves its status on, to its host: StatusScript's output now, and
	// again when the agent's status changes, each
	// ended by a StatusFrameEnd line. The Board reads it instead of asking
	// over ssh. 1024 is boxctl-status's, the other way.
	StatusPort = 1025
	// StatusSocket is where a box whose host publishes a Unix socket of
	// it (-p ac, cloud.ACStatusSocket) serves the same stream.
	StatusSocket = "/run/onctl/status.sock"
	// StatusFrameEnd ends one StatusScript output on that stream.
	StatusFrameEnd = "--onctl-status-end--"
	// agentStatusAllBin is StatusScript on the box, and agentStatusWatchBin
	// what a connection to StatusPort runs.
	agentStatusAllBin   = "$HOME/.boxctl/bin/onctl-status-all"
	agentStatusWatchBin = "$HOME/.boxctl/bin/onctl-status-watch"
	// openCodeStatusPlugin is OpenCode's global plugin directory for it,
	// which OpenCode loads by itself.
	openCodeStatusPlugin = "$HOME/.config/opencode/plugins/onctl-status"
)

// agentStatusScript is AgentStatusBin. It writes only a change, at once
// (a temporary file moved over the old), and never prints: some of
// Claude's hooks add what they print to its context.
//
// Beside the status, the file says what the agent is at this moment, in
// a word (the Board's cards show it): the ACTIVITY argument, or for
// `onctl-status tool`, run by Claude's PreToolUse hook, the name of the
// tool in the hook's JSON on stdin. A call without an activity clears it:
// each call says the whole.
const agentStatusScript = `#!/bin/sh
# onctl-status STATUS [ERROR] [ACTIVITY]: what the agent on this box is
# doing, for onctl's Board. Claude Code's hooks and OpenCode's onctl-status
# plugin call it. onctl-status tool reads a PreToolUse hook's JSON on stdin:
# working, with the tool's name as the activity; AskUserQuestion is blocked.
# onctl-status prompt is a prompt of yours: working, thinking, and the task
# is no longer said to be done (onctl-task-done).
f="$HOME/.boxctl/agent-status.json"
s=$(printf %s "$1" | tr -cd 'a-z')
e=$(printf %s "$2" | tr -d '"\\' | tr '\n\r\t' '   ' | cut -c1-300)
a=$(printf %s "$3" | tr -cd 'A-Za-z_' | cut -c1-40)
if [ "$s" = tool ]; then
  a=$(grep -o '"tool_name": *"[^"]*"' | head -1 | sed 's/.*"\([^"]*\)"$/\1/' | tr -cd 'A-Za-z_' | cut -c1-40)
  s=working
  if [ "$a" = AskUserQuestion ]; then s=blocked; a=; fi
fi
if [ "$s" = prompt ]; then rm -f "$HOME/.boxctl/task-done" 2>/dev/null; s=working; a=thinking; fi
[ -n "$s" ] || exit 0
mkdir -p "${f%/*}" 2>/dev/null
if [ -z "$e" ] && grep -q "\"status\":\"$s\",\"error\":\"\",\"activity\":\"$a\"" "$f" 2>/dev/null; then exit 0; fi
printf '{"status":"%s","error":"%s","activity":"%s","updated":"%s"}\n' "$s" "$e" "$a" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$f.tmp" 2>/dev/null && mv "$f.tmp" "$f" 2>/dev/null
exit 0
`

// taskDoneScript is TaskDoneBin. It answers in a line, so the agent sees
// that it worked.
const taskDoneScript = `#!/bin/sh
# onctl-task-done: the agent's word that its task is finished, for onctl's
# Board, which shows the task as done once the agent's turn has ended.
f="$HOME/.boxctl/task-done"
mkdir -p "${f%/*}" 2>/dev/null
date -u +%Y-%m-%dT%H:%M:%SZ >"$f.tmp" && mv "$f.tmp" "$f" || { echo "onctl-task-done: could not write $f" >&2; exit 1; }
echo "Noted: the Board shows this task as done when your turn ends."
`

// agentStatusWatchScript is agentStatusWatchBin: one connection's stream.
// It looks at the agent's status file every second -- on the box, where that
// costs nothing -- and says everything again every 15 seconds, for what
// has no file to watch (the branch, the pull request, who is attached)
// and so the host can tell a dead stream from a quiet one. It ends when
// the host hangs up: the write fails.
const agentStatusWatchScript = `#!/bin/sh
# onctl-status-watch: this box's status for onctl's Board, as a stream --
# what a connection from the host to vsock port 1025 gets.
b="$HOME/.boxctl"
last=none; n=0
while :; do
  cur=$(cat "$b/agent-status.json" 2>/dev/null)
  if [ "$cur" != "$last" ] || [ "$n" -ge 15 ]; then
    last=$cur; n=0
    sh "$b/bin/onctl-status-all" 2>/dev/null
    echo "` + StatusFrameEnd + `" || exit 0
  fi
  sleep 1; n=$((n+1))
done
`

// StatusListenScript starts the listeners of the status stream, each
// once, on a box that has socat; AgentStatusSetupScript has put what they
// run there. On StatusPort, where the box has a vsock device (the virtio
// device 0x0013, as boxctl-status checks); on StatusSocket, where its
// host made that socket's directory (-p ac), over a socket file a
// stopped box left behind. The ^ keeps pgrep from finding the shell
// running this, whose command line holds these words too.
const StatusListenScript = `if command -v socat >/dev/null 2>&1 && grep -qsx 0x0013 /sys/bus/virtio/devices/*/device; then
  if ! pgrep -f '^socat VSOCK-LISTEN:1025' >/dev/null 2>&1; then
    setsid socat VSOCK-LISTEN:1025,fork EXEC:"$HOME/.boxctl/bin/onctl-status-watch" </dev/null >/dev/null 2>&1 &
  fi
fi
if command -v socat >/dev/null 2>&1 && [ -d "` + statusSocketDir + `" ]; then
  if ! pgrep -f '^socat UNIX-LISTEN:` + StatusSocket + `' >/dev/null 2>&1; then
    setsid socat UNIX-LISTEN:` + StatusSocket + `,unlink-early,fork EXEC:"$HOME/.boxctl/bin/onctl-status-watch" </dev/null >/dev/null 2>&1 &
  fi
fi`

// statusSocketDir is StatusSocket's directory.
const statusSocketDir = "/run/onctl"

// claudeStatusHooks are the Claude Code hook events, with their matcher,
// and the status each one means. A Notification is matched to its kind:
// the one Claude sends after a minute waiting for a prompt would turn its
// done into blocked.
//
// The activity is the word for what the model is at just then: thinking
// once your prompt is in and again when a tool is done, the tool while it
// runs (PreToolUse's status is the script's "tool": the tool's name from
// the hook's stdin, and blocked for AskUserQuestion -- one hook, not two
// racing over one tool). The other events leave it empty.
var claudeStatusHooks = []struct{ event, matcher, status, activity string }{
	{"SessionStart", "", "idle", ""},
	{"UserPromptSubmit", "", "prompt", ""},                                  // working, thinking: and the task isn't done any more
	{"PostToolUse", "", "working", "thinking"},                              // a permission given, or a question answered
	{"PreToolUse", "", "tool", ""},                                          // a tool, or a question for you
	{"Notification", "permission_prompt|elicitation_dialog", "blocked", ""}, // a permission for you
	{"Stop", "", "done", ""},                                                // its turn ended: your move
	{"SessionEnd", "", "ended", ""},
}

// ClaudeStatusHooks is the "hooks" value of the settings.json a box's
// Claude gets: each event runs AgentStatusBin with its status.
func ClaudeStatusHooks() json.RawMessage {
	hooks := map[string][]any{}
	for _, h := range claudeStatusHooks {
		args := h.status
		if h.activity != "" {
			args += ` "" ` + h.activity
		}
		entry := map[string]any{"hooks": []any{map[string]any{
			"type":    "command",
			"command": fmt.Sprintf(`%s %s >/dev/null 2>&1 || true`, AgentStatusBin, args),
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
// event stream and runs AgentStatusBin as Claude's hooks do. The
// activity comes from OpenCode's tool hooks (ctx.tool.hook), the way
// Claude's PreToolUse and PostToolUse hooks give it: the tool's name
// while it runs, thinking once it is done.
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

// say runs onctl-status: the status, and the activity -- thinking when the
// model is at it, the tool's name while a tool runs, "" for none.
function say(status, activity = "") {
  if (status === "failed") execFile(bin, ["done", "the run failed"], () => {})
  else if (status === "working") execFile(bin, [status, "", activity], () => {})
  else if (status) execFile(bin, [status], () => {})
}

export default {
  id: "onctl-status",
  async setup(ctx) {
    const controller = new AbortController()
    ;(async () => {
      for await (const event of ctx.event.subscribe({ signal: controller.signal })) {
        say(statusOf(event.type), "thinking")
      }
    })().catch(() => {})
    // Tool hooks are newer than the event stream: an OpenCode without
    // them still says its status, without what it is at.
    const hooks = ctx.tool?.hook
      ? await Promise.all([
          ctx.tool.hook("execute.before", (e) => say("working", e.tool || "")),
          ctx.tool.hook("execute.after", () => say("working", "thinking")),
        ])
      : []
    return () => {
      controller.abort()
      for (const h of hooks) typeof h === "function" ? h() : h?.dispose?.()
    }
  },
}
`

// AgentStatusSetupScript puts AgentStatusBin, OpenCode's plugin and the
// status stream (StatusPort) on the box, and marks the agent idle until it says otherwise: a box kept from
// an earlier session doesn't still say what that one was doing.
func AgentStatusSetupScript() string {
	return strings.Join([]string{
		`mkdir -p "${HOME}/.boxctl/bin" "` + openCodeStatusPlugin + `"`,
		`cat >"` + AgentStatusBin + `" <<'ONCTL_STATUS_EOF'
` + agentStatusScript + `ONCTL_STATUS_EOF`,
		`chmod 0755 "` + AgentStatusBin + `"`,
		`cat >"` + openCodeStatusPlugin + `/index.js" <<'ONCTL_PLUGIN_EOF'
` + openCodeStatusPluginJS + `ONCTL_PLUGIN_EOF`,
		`cat >"` + TaskDoneBin + `" <<'ONCTL_STATUS_EOF'
` + taskDoneScript + `ONCTL_STATUS_EOF`,
		`chmod 0755 "` + TaskDoneBin + `"`,
		`rm -f "` + AgentStatusFile + `" "` + TaskDoneFile + `"`,
		`"` + AgentStatusBin + `" idle`,
		`cat >"` + agentStatusAllBin + `" <<'ONCTL_STATUS_EOF'
` + StatusScript() + `
ONCTL_STATUS_EOF`,
		`cat >"` + agentStatusWatchBin + `" <<'ONCTL_STATUS_EOF'
` + agentStatusWatchScript + `ONCTL_STATUS_EOF`,
		`chmod 0755 "` + agentStatusWatchBin + `"`,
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

// agentActivity is the activity in AgentStatusFile's content raw -- the
// word the agent's hooks wrote for what it is at (agentStatusScript) --
// "" for none.
func agentActivity(raw string) string {
	var v struct {
		Activity string `json:"activity"`
	}
	_ = json.Unmarshal([]byte(raw), &v)
	return v.Activity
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
