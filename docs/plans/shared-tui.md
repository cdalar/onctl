# pkg/tui: one tui for onctl and boxctl-cli

> **Status:** superseded by
> [2026-12-04-1703-feat-retire-boxctl-cli-plan.md](2026-12-04-1703-feat-retire-boxctl-cli-plan.md).
> There is no boxctl CLI any more, so there is no second tui to share
> code with. onctl's tui stays in `cmd`. That plan lists the boxctl tui
> views still to be ported to onctl's tui or dropped. The text below is
> kept as a record of the proposal.

boxctl-cli's tui began as a copy of onctl's `cmd/tui*.go` and has drifted
from it since. A change made in one is made by hand in the other or not
at all: `:repos`' keys needed two PRs (cdalar/onctl#1474,
boxctl-io/boxctl-cli#236), and before those, `a` on `:repos` meant
opposite things in the two tools. boxctl-cli already imports onctl's
`pkg/boxesapi`, `pkg/run`, `pkg/backlog` and `pkg/forge`. This plan
moves the tui the same way, as `pkg-run-orchestration.md` did for runs.

## How much is shared today

From a comparison on 2026-12-03:

| boxctl-cli file | identical lines vs onctl's (approx.) | functions with onctl's names |
|---|---|---|
| tuirender.go | ~63% | 21 / 26 |
| tuirepos.go | ~69% | 14 / 17 |
| tuihome.go | ~54% | 8 / 8 |
| tui.go | ~40% | 24 / 29 |
| tuiviews.go | ~34% | 7 / 10 |
| tuiactions.go | ~29% | 16 / 31 |
| tuibacklog.go | ~12% | 3 / 17 |
| tuiruns.go | ~9% | 1 / 7 |

The **framework** is the copied part: the page stack (`page`), `tableView`,
`hotkey`, `tuiDialog`, the header, crumbs and box rendering, the `:`
prompt, the filter, sort, help and the spinner. The **screens** have
diverged: boxctl has `:prs`, a harness picker (`tuiharness.go`) and
multi-line task dialogs (`promptText`); onctl has the in-process
dispatcher (`tuidispatch.go`) and the VM create form.

## Shape

```
pkg/tui            the framework: Model, pages, tableView, hotkeys,
                   dialogs (y/n, choice, text, multi-line), rendering,
                   :command, /filter, sort, help, spinner
pkg/tui/repos      the :repos screen: listing via gh, its keys
                   (a/enter, r, b, d, y, R) and dialogs
pkg/tui/harness    the harness picker, from boxctl's tuiharness.go
```

The two tools differ in **what an action does**, not in the screen. So
each screen takes an interface that the CLI implements:

```go
// pkg/tui/repos
type Actions interface {
    ClaudeOnBox(repo string) tea.Cmd                // a / enter
    StartRun(repo, harness, task string) tea.Cmd    // r
    QueueTask(repo, harness, task string) tea.Cmd   // b
}
```

onctl implements it with `onctl claude --repo` (its box dialog stays
inside `ClaudeOnBox`), `startRun` and `addBacklogTask`. boxctl
implements it with `boxctl claude --repo`, `claudeRepo(--task)` and
`addBacklogItem`. Views a tool registers itself stay in its own `cmd`:
onctl's `:vms`, `:images`, `:sizes`, `:providers`, and boxctl's
`:boxes`, `:prs`, `:backups`.

## Steps

Each step is one PR to onctl plus the matching boxctl-cli PR that deletes
its copy. Each is shippable alone.

1. **Framework types and rendering.** Move `page`, `tableView`,
   `hotkey`, `tuiDialog`, `dialogFrame` and the box/header/crumbs
   rendering to `pkg/tui`. They're already nearly identical, so most of
   the work is exporting names. boxctl-cli deletes `tuirender.go` and
   most of `tuiviews.go`.
2. **Dialogs.** One set of text dialogs: onctl's one-line `taskDialog`
   and boxctl's multi-line `promptText` become one, multi-line, so a
   long task wraps in both tools.
3. **Harness picker.** Move boxctl's `askHarness` to `pkg/tui/harness`.
   onctl's `r` and `b` gain the harness step, with `onctl claude
   --harness` as the backend work this needs (see
   `tui-repos-keys.md`, *Later*).
4. **`:repos`.** Move the screen behind `repos.Actions`. After this, a
   key change on `:repos` is one PR.
5. **`:runs` and `:backlog`**, once `pkg/run` and `pkg/backlog` give
   both tools the same data (they have diverged the most, ~9-12% shared).

## Open questions

- **Where `ClaudeOnBox` asks which box.** onctl asks new box or the
  repo's own; boxctl always makes a new one. Keep it per tool (inside
  `ClaudeOnBox`), or move the choice into the shared screen?
- **Landing after `r`/`b`.** onctl goes to `:runs`/`:backlog`; boxctl
  stays on `:repos` and flashes. Pick one in step 4.
- **Versioning.** boxctl-cli pins onctl (`v0.1.39`); each step needs an
  onctl tag before its boxctl-cli PR.
