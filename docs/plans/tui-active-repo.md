# The tui's active repo

## Problem

Every repo action starts with picking the repo again. `n` on `:runs` or
`:backlog` opens `:repos` to pick one, and nothing remembers it. Most of
the time you work on one repo for a while, so the tui should hold an
**active repo**, as it holds an active provider.

## The model: like the provider

| | provider | active repo |
|---|---|---|
| shown | header, `Provider:` | header, `Repo:` (always, both sides) |
| changed | `:providers`, enter | `:repos`, enter |
| saved | `~/.onctl/tui-provider` | `~/.onctl/tui-repo` |
| read at start | `loadTUIProvider` | `loadTUIRepo` |

`~/.onctl/tui-repo` holds one `owner/name`. If it's missing or empty there's
no active repo: the header shows `Repo: - (enter on :repos)`.

## What each screen does with it

**`:repos`** (the only place to change it)

| key | action |
|---|---|
| `enter` | **make the row the active repo** (saved); marked `●` in the list |
| `a` | Claude on a box, on the row's repo |
| `r` | run, on the row's repo |
| `b` | backlog task, on the row's repo |

`enter` moves from "Claude on a box" (#1474) to "select". Selecting is
what enter does on `:providers`, and with an active repo the actions are
mostly started from the other screens. `a`/`r`/`b` still act on the row,
so you can fire something at another repo without switching.

**`:runs`**: `n` asks for the task on the **active repo** straight away
(no `:repos` detour). The dialog title names the repo: "New run on o/r".
With no active repo, `n` opens `:repos` with "pick a repo: enter makes
it active".

**`:backlog`**, linked to the active repo:
- `n` asks for a task on the active repo, as `:runs` does.
- The list shows **the active repo's items**. The title says so:
  `Backlog(o/r, dispatching here)`. `0` toggles all repos and back,
  like `:vms`' `0` (all).
- Dispatch is unchanged: it runs every repo's items. Only the view
  is filtered.

**Header**: a sixth line, `Repo: owner/name`, under `Provider:` on every
page, both sides. `tuiHeaderHeight` 5 → 6.

## Changes

- `cmd/tui.go`: `tuiRepoPath`, `loadTUIRepo`, `saveTUIRepo` (copies of
  the provider trio), and `activeRepo string` on `tuiModel`, set from
  `loadTUIRepo` in `newTUI`.
- `cmd/tuirender.go`: the `Repo:` header line; `tuiHeaderHeight = 6`.
- `cmd/tuiactions.go`: enter on `:repos` → set and save the active repo, then flash.
- `cmd/tuirepos.go`: the `●` marker on the active row; hotkeys
  `enter` select, `a`, `r`, `b`, `d`, `y`, `R`.
- `cmd/tuiruns.go`, `cmd/tuibacklog.go`: `n` → the task dialog on
  `activeRepo`, or `:repos` when there is none; `:backlog` rows
  filtered by `activeRepo` unless toggled to all; the title note.
- `?` help for `:repos`, `:runs`, `:backlog`.
- Tests: the repo survives a restart (save/load); `n` on `:runs` and
  `:backlog` asks with no picking; `:backlog` hides other repos' items
  and `0` shows them; enter on `:repos` changes the header.

## boxctl-cli

The same change, mirrored by hand in boxctl-cli (`~/.boxctl/tui-repo`)
until `pkg/tui` exists (`shared-tui.md`). The active repo belongs in
`pkg/tui` when `:repos` moves there, at step 4.
