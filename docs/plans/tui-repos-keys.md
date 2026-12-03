# :repos — one screen, one key per action

## Problem

Enter on a repository does one of three things, depending on how
`:repos` was opened (`pickedFrom`, `cmd/tuiruns.go`):

| opened from        | enter does                                  |
|--------------------|---------------------------------------------|
| itself (`:repos`)  | asks which box, starts interactive Claude   |
| `:runs` → `n`      | asks for a task, starts a detached run      |
| `:backlog` → `n`   | asks for a task, queues a backlog item      |

The same key on the same screen means three things, and the screen
doesn't show which one applies. #1473 made all three ask in a dialog and
put the mode in the title, but the real fix is to remove the modes.

## The three actions

They differ in **who is driving** and **when it runs**:

| key | action           | who drives      | when                          | ends with                         |
|-----|------------------|-----------------|-------------------------------|-----------------------------------|
| `a` | Claude on a box  | you, in herdr   | now, attached in this terminal | you leave; box kept               |
| `r` | run              | Claude, alone   | now, detached on a new box    | a PR; shows in `:runs`            |
| `b` | backlog task     | dispatch        | at dispatch's next pass       | a PR; tracked in `:backlog`       |

- `a`: what enter does today when `:repos` is opened by itself. Asks
  `n` new box / `r` the repo's own box, then `onctl claude --repo`
  attaches you to Claude in herdr on the box. The same letter as
  `:vms`' `a` (claude on that VM).
- `r`: asks for the task, then `onctl claude --repo … --detach` with the
  task on a new box named after it (`startRun`), and opens `:runs`.
  Later this dialog also picks the harness (see *Later*).
- `b`: asks for the task, queues it (`addBacklogTask`) and opens
  `:backlog`. Dispatch runs it only on the boxes provider; elsewhere the
  flash says nothing is running the backlog, as it does today.
- `enter` = `a`, the default, so it does one thing everywhere.

The keys are free on `:repos`: the table keys are `c` create,
`d` describe, `y` json, `space`, `ctrl-d`, the navigation keys
(`j k g G`) and the uppercase sort keys (`R P L V D`). The `n`/`r` keys
inside the `a` dialog belong to that dialog only.

## How :runs' and :backlog's `n` change

`n` still opens `:repos`, so you can pick a repo without typing
`:repos`, but `:repos` behaves the same as when opened directly. The
flash names the key for that screen: "pick a repo; r starts a run" or
"pick a repo; b queues a task". After `r`/`b` you land on `:runs` or
`:backlog`: popped back to it if `:repos` was opened from there, opened
otherwise.

## Changes

- `cmd/tuirepos.go`: `reposView.hotkeys` → `enter/a claude on a box`,
  `r run`, `b backlog task`, `d`, `y`, `R`. A `handleReposKey` (like
  `handleRunsKey`) for `a`, `r`, `b`.
- `cmd/tuiactions.go`: enter on `:repos` → `askRepoBox` always; drop the
  `pickedForRun`/`pickedFrom` branches.
- `cmd/tuiruns.go`, `cmd/tuibacklog.go`: after starting a run or queueing
  a task, go to `:runs` or `:backlog` (pop if under, else open). `n`'s
  flash names the key. `pickedForRun` goes; `pickedFrom` stays only for
  "pop or open".
- Remove the `(mode)` title note from #1473 (`reposMode`): with no modes
  there is nothing to name. Keep the task dialogs.
- `?` help for `:repos`, `:runs` and `:backlog`: describe the keys.
- Tests: `a`/`r`/`b` do the same whether `:repos` came from `:runs`,
  `:backlog` or itself; enter always asks which box; `r` lands on
  `:runs`, `b` on `:backlog`.

## Later: harness selection

The `r` dialog will pick the harness (Claude Code, Codex, …) before the
task. Runs only launch Claude Code today (`runStartArgs` →
`onctl claude`), so this needs backend work first: a harness flag on the
run start, the image that carries it, and herdr launching it. It's a
separate plan; `r` is the key it will hang off.
