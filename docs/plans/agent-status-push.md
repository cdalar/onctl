# Agent status: the box says it, onctl listens

Status: proposed, 2026-12-17.

## Problem

The Board knows a session needs you ("waiting for you", NEEDS YOU) by
asking every box over ssh, every 15 seconds, to run `run.StatusScript`
and read herdr's agent status (`pkg/controlplane/runs.go`, `pollAll`).

- It's pull: N boxes are N commands per tick, whether anything changed
  or not, and a change shows up to 15 seconds late.
- Only herdr knows the agent's state. With tmux (the Multiplexer
  setting), a session never shows as waiting.
- On `boxes`, an unattended run pushes its status (`status.json` →
  `boxctl-status` → vsock → host → the server's `run_status`), but only
  when it ends, and an attended session pushes nothing, so it's asked
  over ssh too.

## Constraint

No control plane and no tokens on a VM. Someone using onctl alone, with
VMs on Hetzner or AWS, or fc/ch on their own host, has to get this too.
The boxctl.io control plane exists only for hosted `boxes`.

## Design

### 1. The box writes its own status, from Claude's hooks

onctl adds hooks to the Claude on every box it sets up, in the box's
managed settings (`/etc/claude-code/managed-settings.json`, where the
harness already goes, so a user or project setting can't drop them):

| Hook | Status |
|---|---|
| `SessionStart`, `UserPromptSubmit`, `PreToolUse` | `working` |
| `Notification` (a permission prompt, or idle waiting for input) | `blocked` |
| `Stop` (Claude finished its turn) | `done` |
| `SessionEnd` | `ended` |

Each hook runs one small script that writes `/root/.boxctl/status.json`
atomically: `{"status", "updated", "branch"}`, the same shape as an
unattended run's `status.json` (`run.ReportedStatus`), so one parser
reads both. Where `boxctl-status` is installed (a `boxes` box), the
script also runs it. That pushes every change to the server, not only
the last one, so the hosted side gets attended sessions too, with no
ssh.

This replaces herdr as the source: tmux sessions show `blocked` and
`done` too.

The writer is one shell script on the box (`/usr/local/bin/onctl-status
<status>`). Every agent calls that script, so there is one file, one
format and one push, whichever agent runs.

### 1b. OpenCode: the same script, from a plugin

OpenCode (2.5.1, which `onctl agent --agent opencode` installs) has no
shell hooks, but it has server plugins that subscribe to its event
stream (`ctx.event.subscribe`). onctl puts a small plugin in the box's
global plugin directory, `~/.config/opencode/plugins/onctl-status/index.js`,
which OpenCode loads by itself. It maps events to the same statuses and
runs the same script:

| OpenCode event | Status |
|---|---|
| `session.execution.started`, `session.status` (busy), `permission.replied` | `working` |
| `permission.asked`, `session.form.*` (a question for you) | `blocked` |
| `session.idle` | `done` |
| `session.execution.failed` | `done`, with the error |

This needs one check on a real box before it's relied on: that a plugin
with a plain `{id, setup}` default export, with no `@opencode/plugin`
installed, loads in 2.5.1. If it doesn't, the plugin comes with a
`package.json` that names the dependency.

### 2. onctl keeps one stream per box, and the box pushes over it

For every box with a session, the tui opens **one** long-lived ssh
command, `run.WatchScript`, instead of running `StatusScript` every
tick:

```sh
# prints status.json now, then again each time it changes
f=/root/.boxctl/status.json
last=
while :; do
  cur=$(cat "$f" 2>/dev/null)
  [ "$cur" != "$last" ] && { echo "$cur"; last=$cur; }
  inotifywait -qq -e close_write,moved_to "${f%/*}" 2>/dev/null || sleep 2
done
```

- The connection goes out from onctl, as ssh does today, so it works
  behind NAT, on every provider, with no token, port or agent on the box.
- The box decides when to talk. Nothing is sent while nothing changes,
  and a change reaches the Board in about a second. The 2-second sleep is
  for boxes without inotify, and it runs on the box only.
- The stream reuses the connection `agentConn` already keeps per box.
  If the stream drops (box paused, network), onctl reconnects with
  backoff and shows the box as unreachable, as today.
- The pull request no longer comes from the box (`gh pr view` there).
  The Board finds it from the branch on GitHub, from this machine (#1605).

`controlplane.Polled` becomes `controlplane.Streamed`: it lists the
boxes as before, and each box's latest status comes from its stream.
The Board's tick only redraws.

### 3. `boxes` keeps the server as its source

On `boxes`, `controlplane.Server` already reads `run_status` from one API
call. With step 1, attended sessions report too, so the server path stops
asking any box over ssh. That closes the open item in
[control-plane-interface.md](control-plane-interface.md): "It goes once
attended runs report herdr's status too".

### Not now

- A vsock listener in `onctl host-agent` for fc/ch on the same host. The
  stream covers them already, over ssh to the guest. A host-local socket
  is an optimisation for many boxes on one host, and can come later
  behind the same `Streamed` interface.

## Steps

1. Status hooks and the writer script on the box: managed settings,
   `status.json`, `boxctl-status` where present. Tests: the settings the
   box gets, and the script's output for each hook.
1b. The OpenCode plugin, calling the same script. Tests: the file the box
   gets, and the event-to-status mapping, run under node with fake events.
   Checked once by hand on a real box with OpenCode 2.5.1.
2. `run.WatchScript` and `controlplane.Streamed`: one stream per box,
   reconnect with backoff, the Board reading from it. Tests: a fake box
   whose status changes reaches the Board without a tick; a dropped
   stream shows the box unreachable, then recovers.
3. `StatusScript` polling goes. The Board's sessions come from streams
   (local) or the server (`boxes`). herdr stays as the default
   multiplexer for attaching, no longer as the status source.
