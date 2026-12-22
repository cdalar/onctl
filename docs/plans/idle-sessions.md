# Pause idle AI sessions on fc and ch, and continue them later

Status: part 1 built, 2026-12-22; parts 2 and 3 to come.

## Context

AI sessions keep their boxes running for days after the agent has finished. You want a session that's idle for 10 minutes to stop using resources without losing its conversation, and opening it (or its Board task) again to continue where it was.

Your decisions:

- Automatic pausing is only for `fc` and `ch`.
- A background process does it, so it works with onctl closed.
- Sessions are only paused, never deleted automatically.
- An agent waiting for your answer (`blocked`) keeps running.

What the code does today:

- **`fc` can pause well.** It snapshots memory and disk, then stops the VM. The agent's own process comes back on resume, so there's nothing to restart.
- **`ch` can't pause at all.** `ProviderCH.Pause` returns "not supported" (`pkg/cloud/ch.go`). It needs snapshot support first (part 3).
- **A paused session can't be reopened from the Board.** The Board sees only running boxes (`Polled.List`, `pkg/controlplane/runs.go`), so a paused task reads "box gone" and `enter` starts a **new** box.

**Not covered:** the 8 sessions on your Mac run on `ac`, so they won't be paused automatically. `fc` and `ch` need a Linux host, such as aimax.

## Part 1: open a paused session again (first PR)

Ships first, because pausing is only safe once this works. It isn't limited to `fc`: a box you pause with `p` on any provider reopens too.

1. **List our boxes that aren't running**, as `paused` or `dead`, without connecting to them (`Polled.List`). `Server.List` already lists paused ones on `boxes`. The Board shows `paused: enter continues`.
2. **Opening a task**: one shared decision for `openTask` (`cmd/tuiboard.go`) and `boardOpenCmd` (`cmd/board.go`):

   | Box | Action |
   |---|---|
   | running, agent there | attach (as now) |
   | paused | resume, then attach; `openBox` already resumes |
   | agent no longer running (after a host reboot, or on providers that only stop the VM) | start it with the same conversation: `onctl agent --box X --continue` |
   | `dead` (host rebooted) | restart it from its own disk (`Client.Restart`, `fc` only), then as the row above |
   | agent never started | start it with the task (as now) |
   | really gone (not in the VM list) | new box (as now) |

3. **`onctl agent --continue`** (`cmd/claude.go`): passes the agent's existing `Agent.Continue` flag (`pkg/run/agent.go`). It never sends the task's text again.
4. **Don't replace a dead session's box.** `Boxes.ensure` (`pkg/run/vm`) makes a new VM in a dead one's place, which would wipe the conversation. With `--continue` it restarts the VM where the provider can, and otherwise stops with an error.
5. **Drop stale connections.** `agentConns` (`cmd/runs.go`) keeps a box's connection, or its failure, for as long as onctl runs. Forget it when the box is seen not running.

On `:vms`, `a` already resumes a paused `fc` session and attaches to it. It gets `--continue` on AI session rows for the other cases.

## Part 2: pause idle sessions on fc (second PR)

1. **Hidden command `onctl agent idle-watch`**, one per provider on the host, held to one by a lock file in `~/.onctl`.
   - Started detached when a session opens (`openSession`) and when the tui opens, only with `-p fc`. Reuse the `Setsid` pattern of `internal/providerfc/sysproc_unix.go`.
   - Checks every minute and logs to `~/.onctl/idle-watch.log`.
   - Ends when no session it may pause is running, or when the onctl binary was updated (the next onctl starts the new one).
2. **What counts as idle:** `done`, `idle`, `stopped` or `failed`, with nobody in a terminal on the box, for 10 minutes in a row as the watcher itself saw it.
   - Never `working`, `blocked`, `not started`, an unreachable box, or a status it doesn't know.
   - With several sessions on one box, all must be idle (herdr's list, not only the status file).
   - `StatusScript` (`pkg/run/runs.go`) gets one more line: whether a terminal is open (an sshd process with a `pts`).
   - Counting from what the watcher saw means a box you just resumed always gets its full 10 minutes.
3. **Only boxes onctl made for an agent.** A VM of your own that you ran an agent on is never paused. `rememberRun` (`cmd/claude.go`) records that the session created the box (`Session.Created`) and its provider, in a new file beside `agents.json`. Sessions from before this version have no record and are left alone.
4. **Pausing:** check the status once more, then the same `Pause` call `p` uses. A failure is logged and tried again on the next check.
5. **Setting** `agent.idlePause` in `onctl.yaml`: `10m` by default, another duration, or `off`. Settings shows it as **Pause idle sessions**, an `agentRow` in `cmd/tuisettings.go`.
6. **Docs:** `docs/docs/tui.md` and `docs/docs/agent.md`.

## Part 3: ch (third PR)

Cloud Hypervisor itself has snapshot and restore, so `ch` can get the same pause and resume as `fc`: `Pause`, `Resume` and `ListPaused` in `pkg/cloud/ch.go`, the API calls in `internal/providerch`, and its row in `pkg/cloud/matrix.go`. The watcher then runs on `ch` too.

**This part is uncertain.** I haven't tried a restore with onctl's network and disk setup. It starts with a trial by hand on one test VM. If that fails I'll come back to you with what I found; parts 1 and 2 don't depend on it.

## Limits

- Network connections open at the moment of a pause are dropped. A dev server on the box survives.
- A paused session takes disk for its memory (2 GB for a 2 GB box) until you delete it with `ctrl-d`.
- If the host reboots, paused sessions stay paused. Running ones lose memory but keep their conversation, through `--continue`.

## Verification

- **Unit tests**
  - Part 1: each row of the task table; a paused box is listed without being connected to; `--continue` sends no prompt and never replaces a dead box.
  - Part 2, with a fake clock and provider: idle for 10 minutes is paused; `working`, `blocked`, an open terminal, or activity at minute 9 is not; your own VM never is; no watcher on other providers; a second watcher exits.
- **Real run on `fc` on aimax**, with a new test box and a temporary `HOME`, so no existing box is touched:
  1. Tell the agent a code word and let it finish. With the setting at `2m`, watch the box get paused.
  2. Open its Board task: same box, same agent process, and it still knows the word. Its next request to the LLM and a `git fetch` work, which also checks the clock after the resume.
  3. Repeat with a terminal attached: not paused.
  4. Kill the test VM's process to imitate a reboot, then open the task: same conversation.
  5. Delete the test box.
- **Part 3:** the same run on `ch`.
- Build, lint and the full test suite, in parallel shards. Each PR merges once its checks are green.

The approved plan is also saved as `docs/plans/idle-sessions.md`, in the first PR.
