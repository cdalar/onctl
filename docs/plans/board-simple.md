# The simple Board

2026-12-19. The Board had grown into four groups worked out from three
sources (tasks, sessions, pull requests on GitHub or Azure DevOps), eleven
keys, per-project task files and a background start with its own log. It
becomes a list of the tasks in one file, and one key that takes you to a
task's agent.

## The end result

- **One file:** `~/.onctl/board.json`. The Board shows what is in it and
  nothing else: no rows for sessions with no task, no projects.
- **A task** is `id`, `repo`, `task`, `state`, `box`, `pr`, `created`.
  State is `todo` (no box yet), `working` (a box is on it) or `done`.
- **One live hint:** on a working task, what its box says: waiting for
  you, or gone. The boxes are polled as before, so the desktop
  notification still goes out.
- **enter** attaches to the task's box when it's there; otherwise it
  starts a new box with the task as the first message, writes the box
  into the file and attaches. A start that leaves no box puts the task
  back to `todo`.
- **Keys:** `enter`, `n` (new task, repo picked in `:repos`), `o` (open
  the PR), `ctrl-d` (take the task off the Board and delete its box, asked),
  plus the common `R`.
- **The PR** the agent opens is reported by its box and written into the
  task by the Board. Nothing is asked of GitHub.
- **CLI:** `onctl board` (ls), `add`, `open <id>` (the same as enter),
  `done <id>`.
- **Upgrade:** with no `board.json` yet, the open tasks of
  `~/.onctl/backlog.json` and each project's backlog are copied in once.

## Removed

| Before | Instead |
| :-- | :-- |
| NEEDS YOU / READY / WORKING / QUEUED | STATE from the file |
| PR checks, conflicts and merges looked up on GitHub and Azure DevOps | the PR page, through `o` |
| finding a PR from the branch | the box reports it, the Board writes it into the task |
| rows for sessions with no task | `:vms`, `onctl agent ls` |
| per-project task files, the Board following the active project | one file |
| `a` in the background, start log `L` | `enter` starts it in front of you |
| `m` merge, `r` redo, `P` push and open PR, `y` JSON | merge on the forge; ask the agent; the agent pushes; the file |
| per-project counts on `:repos` | the Home tile: "5 tasks, 1 waiting" |

## Steps

1. `pkg/board`, `onctl board`, the tui's Board on the file, the copy of
   the old tasks. Azure DevOps repositories take tasks too.
2. Remove what is left of the old backlog: `onctl backlog` and its
   per-project files (`cmd/backlog.go`, `cmd/projectbacklog.go`), the
   `--task` run kinds' use of `pkg/backlog`, and `pkg/backlog` itself if
   nothing else uses it (its dispatch loop isn't called by onctl), with
   the docs that describe them (`docs/docs/agent.md`).

## 2026-12-24: Repos is the Board's pick

`:repos` was a screen of its own with the Board entangled in it: `n` on
the Board went there to pick a repo, `n` there came back, and `a` there
started an agent the Board never showed. It is now only the list `n` on
the Board picks from.

- **No `:repos`, no Home tile.** The list opens from `n`, with the filter
  ready: type, `enter` picks.
- **An empty task is a session** on the repo with nothing asked of the
  agent. It is a row like any other, so every agent started from the tui
  is on the Board. This replaces `a` on a repo.
- **Removed:** the repo's details page, its JSON (`y`), and the choice
  between a new box and the repo's own (`claude-<name>`): a task always
  gets a new box. `onctl agent --repo owner/name` still comes back to the
  repo's own box.
