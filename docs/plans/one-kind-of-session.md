# One kind of session

Status: decided 2026-12-25; steps 1 to 3 built. Left of step 3: the unused `unattended` choice in the harness and model code, and `project.Prompt`.

## Context

`onctl agent` has two engines today that differ in about ten ways (box,
login, token, permissions, status words, how the pull request is opened,
how you follow it):

- **A session**: the agent in a multiplexer on a box (`onctl agent`,
  `--repo`, every Board task).
- **An unattended run**: `--task` / `--issue` / `--pr --task`: `claude -p`
  under a runner script (`pkg/run/task.go`) with its own status file,
  its own way of opening the pull request, and `logs` / `status`.

Since #1707/#1708 the GitHub token is in the agent's environment either
way, and since #1710 a box tells the Board its status over vsock, so
nothing is left that needs the second engine.

Decided with the user (2026-12-25):

1. **One kind of session.** No second engine.
2. **A first message comes only from a Board task.** A session started
   outside the Board gets none.
3. **Permissions are always off.** The box is the sandbox.
4. **Attaching is a separate action.** The Board starts a task without
   attaching; enter attaches later. `onctl agent` attaches at once.
5. **`--task`, `--issue` and `--prompt` are removed** from `onctl agent`.
   A task from the command line goes through the Board.

## The whole model

| You do | What happens |
|---|---|
| `onctl agent --repo o/r` | a session starts, no first message, you are attached |
| Board: enter on a todo task (or `onctl board start 3`) | a session starts with the task's text as its first message, asked for a pull request; you stay on the Board |
| Board: enter on a working task (or `onctl board open 3`) | you are attached to it |

Every session: permissions off, the host's GitHub token and Claude login
in the agent's environment, status from the agent's hooks.

## The end result, as a picture

```
 HOST (onctl)                                  BOX (Firecracker microVM)
 ────────────                                  ─────────────────────────
 onctl agent --repo o/r   (no first message) ─┐
                                              ├ ssh ▶ 1. clone the repo, new branch
 Board task "fix the flaky test"             ─┘      2. start ONE session in tmux/herdr:
   enter / onctl board start 3                          the agent, permissions off,
   (its text is the first message)                      GH_TOKEN + login in its env
                                                        (never on the box's disk)
 attach:
   onctl agent ........ at once   ◀── ssh terminal ──▶ 3. agent works
   Board .............. later, on enter                  │ hooks: working / blocked / done
                                                         ▼
                                                       agent-status.json
 Board row            ◀─┐                                │ onctl-status-watch
 onctl agent ls         ├── vsock port 1025 ◀────────── status stream
 agent status --wait  ◀─┘   (ssh if no vsock)           (now, on change, every 15 s)

                                                     4. git push, gh pr create
                            GitHub ◀──────────────────  (with GH_TOKEN)
 Board row shows the PR ◀── status stream ◀────────── gh pr view
```

`blocked` now means only "the agent has a question for you": there are
no permission prompts left to wait on.

## Steps (one pull request each)

### 1. Every session runs with permissions off

- `pkg/run/agent.go`: `Agent.NoAsk []string` (Claude:
  `--dangerously-skip-permissions`; OpenCode: the flag its `Agent.Task`
  uses today), added in `commandLine` for every new session.
- `pkg/run/session.go`: `IS_SANDBOX=1` goes into the staged env
  (`StageEnv`, beside `githubEnv`): Claude refuses the flag as root
  without it.

### 2. The Board starts without attaching

- `cmd/tuiboard.go`: `sessionArgs` adds `--detach`. Starting a todo task
  shows the setup (box, clone) and returns to the Board with the row
  `working`; enter on it attaches (`attachRun`, unchanged).
- `cmd/board.go`: new `onctl board start <id>`: starts, does not attach.
  `open <id>` attaches, starting first when there is no session yet
  (start, then `attachCommand`).
- `cmd/claude.go`: `--prompt` becomes hidden (the Board's way to hand
  the text over); `--detach` stays.

### 3. Remove `--task`, `--issue` and the runner

- `cmd/clauderepo.go` `repoRun`: the task branch goes; `--pr N` stays as
  a session on that pull request's branch.
- `cmd/claudetask.go`: `--task`, `--issue`, `runTask`, `startTask`,
  `taskStarted`, `issueTask`, `checkTaskText` go; `reposToUse` stays.
- `pkg/run/task.go`: `TaskRunner`, `Script`, `Task`, `StartTask`,
  `StartUnattended`, `TaskPrompt`, `FollowUpPrompt`, `Agent.Task` go.
- `cmd/claudelogs.go`, `cmd/claudelogfmt.go`: `agent logs` goes (attach
  to see it; `agent evidence` stays).
- `cmd/harness.go` / `cmd/claudemodel.go`: the "unattended" defaults go;
  the Board's settings give the harness and model, as today.
- `cmd/audit.go`: every run takes the attended path (`auditRunStart`,
  commands from the transcript, which `readRun` already reads); the
  `claude.log` branch goes. `Task` is the Board's first message.
- `pkg/run/labels.go`: the `code` / `change` kinds and
  `pause-when-done` go; local idle pause (#1670) covers a finished box.
- Net: about 2,000 lines out, tests included.

### 4. One status

- `pkg/run/runs.go`: drop `task=` from `StatusScript` and the
  `ParseReportedStatus` override in `ParseStatus`.
- `pkg/run/agentstatus.go`: `onctl-status-watch` watches one file.
- `cmd/claudestatus.go`: `status <box>` prints the run as `agent ls`
  has it. `--wait` reads the same vsock stream the Board uses
  (`controlplane.Streams`, `ProviderFC.DialGuest`; ssh without one) and
  returns when the agent is not `working`: exit 0 with a pull request.

### 5. Docs

- `docs/docs/agent.md`: "Unattended runs" is replaced by the model table
  above; flags and `logs` removed.
- `cmd/claude.go` help: the `--task` examples go.
- `docs/ONPREM.md`, `docs/DEMO.md`: `onctl agent --task` becomes
  `onctl board add` + `onctl board start`.
- `docs/plans/one-kind-of-session.md`: this plan, in the repo.

## What a user loses

- `onctl agent --task/--issue` one-liners: two commands through the
  Board instead.
- `--pr N --task`: a follow-up on a pull request is a Board task whose
  text says so, or an attached `--pr N` session.
- `agent logs`.
- Permission prompts: no session asks any more, attached or not.
- Azure DevOps: the runner opened the pull request with `curl`; now the
  agent is told how (`PRInstruction` gets an Azure DevOps variant).
- Hosted `boxes`: a paused box no longer carries the run's last status.

## Verification

- Unit: a new session's command line has the no-ask flag and its env
  `IS_SANDBOX`; `sessionArgs` has `--detach` and the task as `--prompt`;
  `board start` does not attach and `board open` does; `repoRun` rejects
  nothing it used to accept except the removed flags; `ParseStatus`
  without `task=`; `status --wait` exit codes.
- Live on aimax (`-p fc`, throwaway box, stand-in agent as in #1708):
  `onctl board add` + `board start` returns with the session running in
  the multiplexer, no-ask flag set, `GH_TOKEN` in its environment; the
  Board row follows the agent's status over vsock; `board open`
  attaches; `onctl agent --repo` attaches with no first message.
- Azure DevOps pull request: check against the server in
  `/opt/egress-trial` on aimax before step 3 merges.
- One real task end to end needs a Claude login, which aimax's root has
  not: on x1 after the update, add a Board task, start it, and confirm
  it ends in a pull request.
- `go test -race -shuffle=on ./...` and `golangci-lint run`.
