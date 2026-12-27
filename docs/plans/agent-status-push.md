# Agent status: the box says it, onctl listens

Status: step 1 and 1b built, 2026-12-17; the vsock stream for `-p fc`
(below) built 2026-12-25; steps 2 and 3 to come for the other providers.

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
`~/.claude/settings.json`, which onctl writes there anyway (your own
settings, less what points at this machine: your hooks never go). Not in
managed settings: those are the harness's file, and a box without a
harness has none.

| Hook | Status |
|---|---|
| `SessionStart` | `idle` |
| `UserPromptSubmit`, `PostToolUse` (a permission given, a question answered) | `working` |
| `PreToolUse` on `AskUserQuestion`, `Notification` on `permission_prompt` or `elicitation_dialog` | `blocked` |
| `Stop` (Claude finished its turn) | `done` |
| `SessionEnd` | `ended` (the Board shows `stopped`) |

A `Notification` is matched to its kind: the one Claude sends after a
minute waiting for a prompt would otherwise turn `done` into `blocked`.

Each hook runs one small script, `~/.boxctl/bin/onctl-status <status>`,
which writes `~/.boxctl/agent-status.json` (`{"status","error","updated"}`)
atomically and only when the status changed. It is the agent's own file,
not an unattended run's `status.json`, whose status still has the last
word for such a run. Setting a session up writes `idle`, so a kept box
doesn't still say what an earlier session did.

`run.StatusScript` reads the file, and it beats herdr's or tmux's view
while the session is there. tmux sessions show `blocked` and `done` too.

Not yet: running `boxctl-status` from the script, to push every change
to the hosted server. Its `run_status` words are an unattended run's
(`running`, `done`, `failed`), and the server takes the branch and PR
from the same report, so that needs its own change on both sides.

The writer is one script, called by every agent: one file and one
format, whichever agent runs.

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
# prints agent-status.json now, then again each time it changes
f=$HOME/.boxctl/agent-status.json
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
call, and asks over ssh only a running box that reported nothing: an
attended session, which now reads the agent's file there. Once the
script also runs `boxctl-status` (step 1's "not yet"), attended sessions
report too and the server path stops asking any box over ssh. That
closes the open item in [control-plane-interface.md](control-plane-interface.md):
"It goes once attended runs report herdr's status too".

### Built first: the stream over vsock, on `-p fc`

A Firecracker box has a vsock device, so its stream needs no ssh. The
box listens on vsock port 1025 (`socat`, started when the session is set
up) and runs `onctl-status-watch` for each connection: `StatusScript`'s
output now, again within a second of the agent's or an unattended run's
status changing, and every 15 seconds for what has no file to watch.

The connection still goes out from onctl: it connects to the box's
vsock socket on the host and asks for the port (`ProviderFC.DialGuest`),
so nothing on the host has to be listening while no Board is open, and a
Board that has just started gets the status at once.
`controlplane.Streams` keeps one stream per box; `Polled` uses what a
box said last and asks over ssh only the boxes without a stream (made
before this, rebooted since, or on another provider). The tui refreshes
when a box says something new instead of waiting for its tick.

### Not now

- The same for `-p ch`: Cloud Hypervisor has the same vsock device and
  host socket (`--vsock cid=3,socket=...`), but onctl's ch provider
  doesn't attach one yet.
- The same for `-p ac`, checked 2026-12-27 against apple/container
  and apple/containerization: an Apple container's VM has the vsock
  device (vminitd itself listens on port 1024 of it), and the
  claude-agent image ships socat, so the box side would listen on 1025
  as on fc. But the host side has no way in: the `container` CLI has no
  command that dials a guest's vsock port. The API server does have one,
  the `containerDial` XPC route (`ContainerClient.dial(id:port:)`),
  which only `container build` uses, to reach buildkit -- so a stream
  would take a small Swift helper, or a `container` plugin, speaking XPC
  to `com.apple.container.apiserver`. Until then `statusStreams()` is nil
  on ac and the Board asks over ssh (`TestStatusStreamsOnlyOnFirecracker`).
  The full check: [research/2026-12-27-agent-status-vsock-on-ac.md](../research/2026-12-27-agent-status-vsock-on-ac.md).

## Steps

1. Status hooks and the writer script on the box: the box's
   settings.json, `agent-status.json`, read by `StatusScript`. Tests: the
   settings the box gets, and the script's output for each hook. Done:
   checked on a Hetzner box with tmux (done, blocked on a question, done).
1b. The OpenCode plugin, calling the same script. Tests: the file the box
   gets, and the event-to-status mapping, run under node with fake events.
   Done: on a real box, OpenCode 2.5.1 loads the plugin with no
   `@opencode/plugin` installed, and its event stream reaches it. A full
   session on a local fc box with the host's LLM went done, working,
   blocked on a question, working, done.
2. `run.WatchScript` and `controlplane.Streamed`: one stream per box,
   reconnect with backoff, the Board reading from it. Tests: a fake box
   whose status changes reaches the Board without a tick; a dropped
   stream shows the box unreachable, then recovers.
3. `StatusScript` polling goes. The Board's sessions come from streams
   (local) or the server (`boxes`). herdr stays as the default
   multiplexer for attaching, no longer as the status source.
