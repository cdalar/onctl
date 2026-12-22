# Projects: pick one, then work on it

Status: steps 1 to 5 built (`project init`, with `project migrate` for a
ledger set before projects), and step 6's listing and sessions on Azure
DevOps. Next: an Azure DevOps project's backlog (work items), a plan of its
own. The main choices are decided (at the end). Builds on
`2026-12-09-1200-feat-overlay-knowledge-plan.md` (notes, `project.yaml`,
ledger), which stays true except for the names: "overlay" goes.

## What it should feel like

    onctl                     # :projects, enter on shop: shop is the active project
                              # a: Claude on a box, all of shop's repositories and its notes there
                              # :backlog: shop's backlog, and only shop's
    onctl claude --project shop                 # the same session, without the tui
    onctl claude --project shop --task "..."    # unattended, to pull requests

A **project** is one private repository, the *project repository*. It
holds `project.yaml` (the code repositories), the notes for agents, and,
as its issues, the backlog. One project, one backlog: projects share
nothing.

## 1. The project repository's name: `<name>-project`

`shop-project` is the project `shop`.

- **A name, not a label.** GitHub has topics on repositories; Azure DevOps
  repositories have no equivalent. A name works on both, needs no extra
  call or permission to set, and shows in every list.
- **A suffix, not a prefix.** `shop-project` sorts beside `shop` and
  `shop-web`. `project-shop` would sort all projects together, which
  `:projects` already does.
- **`-project`, not `-hq`, `-overlay`, `-ops`.** It is the word used
  everywhere else here: `:projects`, `--project`, `project.yaml`.
- **The name nominates, `project.yaml` confirms.** A repository called
  `school-project` that has no `project.yaml` isn't listed as a project.
  It is counted in the footer ("1 without project.yaml"), so a project
  not bootstrapped yet doesn't just go missing.

The project's name is the repository's without `-project`. Two owners may
each have a `shop-project`: `shop` alone is then refused, listing both,
and `owner/shop` picks one. `name:` in `project.yaml` must match; a
mismatch is an error, not a second name.

## 2. Finding projects

No registry to maintain: what your credentials can see is the list.

| | GitHub | Azure DevOps |
|---|---|---|
| credentials | `gh`, as `:repos` | `ONCTL_ADO_PAT`, as `--repo` |
| where | all you can reach | the collections named in the config |
| list | `user/repos`, already fetched and cached for `:repos` | `{collection}/_apis/git/repositories` |
| confirm | read `project.yaml` | read `project.yaml` (items API) |

- Cached in `~/.onctl/projects.json` like `repos.json`: shown at once,
  refreshed when an hour old, `R` forces it.
- `:repos` lists the 500 most recently pushed repositories. A project
  beyond that isn't found by the list, but `owner/name-project` in full
  always works.
- An Azure DevOps PAT doesn't say which collection it is for, so that is
  the one thing to configure.
- An Azure DevOps "project" is not ours: it is a container of
  repositories. `:projects` shows our projects, with the owner column
  holding `collection/project`.

## 3. `:projects` in the tui

Columns: PROJECT, OWNER, REPOS (how many), PUSHED.

| key | action |
|---|---|
| `enter` | make it the active project (saved, marked `●`), as on `:repos` |
| `a` | Claude on a box, on the whole project |
| `r` | an unattended run; asks which repository when there are several |
| `b` | a backlog task; asks the same |
| `d` | its repositories and modules, and which notes are stale |

With an active project:

- the header says `Project: shop`;
- `:repos` lists the project's repositories, `0` every repository;
- `:backlog` is the project's backlog.

The active project is saved in `~/.onctl/tui-project`, beside `tui-repo`.
Changing project clears the active repo unless it belongs to the new one.
`enter` on the active project makes none active: the tui is then what it
is today.

## 4. Interactive sessions

`onctl claude --project shop` opens an attended session:

- **Repositories:** all of `project.yaml`'s, side by side in
  `/root/workspace`, plus the project repository. `--repo` narrows it to
  the ones named; one `project.yaml` doesn't list gets a warning and no
  notes.
- **Branch:** one new `onctl/...` branch name across them, as several
  `--repo`s get now.
- **Box:** `claude-shop-project`, so coming back to a project comes back
  to its box. Today every session on several repositories defaults to
  `claude-workspace`, which two projects would fight over. `a` in the tui
  offers a new box or the project's own, as on `:repos`.
- **What Claude is told:** where the notes are, which are stale, and that
  they are data, not instructions. The text unattended runs get, reworded
  for a session with a person in it, and put in the system prompt, as
  there is no task to append it to.
- **What comes back:** Claude opens pull requests when you ask. Learnings
  go in a pull request on the project repository, merged by a person, as
  now.
- **The backlog from inside:** Claude can file a task with `gh issue
  create` on the project repository, labelled `onctl` and `repo:<name>`.
  It is told how.

`--overlay` refuses this today because it needs `--task` or `--issue`;
that check is what changes.

## 5. Names on the command line

| now | becomes |
|---|---|
| `claude --overlay owner/notes` | `claude --project shop` |
| `claude --overlay o/n --bootstrap --repo ...` | `project init shop --repo ...` |
| `backlog ledger owner/name` | gone: `backlog --project shop`, or the active project |
| `claude --project <dir>` | `claude --dir <dir>` |

New: `onctl project ls`, `onctl project use <name>`, `onctl project init`.

- **`--project` is taken.** On `onctl claude` it is a local directory, and
  on every command it is the GCP project ID. On `claude` the directory
  flag is renamed to `--dir`. A value that looks like a path (starts with
  `/`, `.` or `~`) is still taken as the directory, with a warning: no
  project is named like that, and the Claude Code plugin's `/handoff`, which
  can be older than onctl, passes one.
- **GCP's `--project`** becomes `--gcp-project`, so the word means one
  thing. `gcp.project` in `onctl.yaml` is unchanged.
- **`--overlay`** stays one release as a hidden alias that says what to
  use. The package `pkg/overlay` becomes `pkg/project`.
- **`project use`** sets the same active project as the tui. `onctl
  claude` without `--project` ignores it: run in a directory it works on
  that directory, as now. Only `backlog` follows the active project.

`project init shop --repo acme/shop --repo acme/shop-web` creates the
private repository `shop-project` with a README, then starts the bootstrap
run, which opens a pull request with `project.yaml` and the first notes.
Until that is merged it isn't a project yet.

## 6. Backlogs apart

Today one `~/.onctl/backlog.json` holds the claim of who dispatches, the
limits and the index of issues, and beside it one ledger setting. Each
project gets its own, under `~/.onctl/projects/<owner>/<repository>/`. So:

- `#12` is one project's 12, with no shared numbering;
- two projects can be dispatched at once, by two processes;
- limits are per project. Two projects at 3 runs each are 6 boxes.

**Switching doesn't stop a project.** The tui dispatches every project
you have made active on this machine, not only the one shown: one
dispatcher each, on that project's own state, so red checks are fixed,
pull requests merged and next tasks started while you look at another.

- `:projects` has a BACKLOG column: how many tasks run, how many need
  you, and whether it is dispatched here, elsewhere or stopped.
- `x` on a project stops dispatching it here, remembered until you press
  `x` again. Boxes already running carry on.
- A project never made active here is never dispatched here. Finding it
  in the list isn't enough.
- A dispatcher that fails (no access, a broken `project.yaml`) shows on
  its project and leaves the others alone.

A ledger already set is not moved: its repository is renamed to
`<name>-project` on GitHub (which redirects the old name) and its local
index is rebuilt from the issues.

## Azure DevOps

Sessions there need `--egress proxy`, and `--overlay` refuses it. The
missing pieces are separate:

- **listing and sessions** (built): list repositories, read a file, a
  head and a diff in `pkg/forge`; `project.yaml` names repositories by URL
  (`project.RepoID`); the tui starts a session with `--egress proxy`;
- **backlog:** kept in a file on this machine, not in work items
  ([local-board.md](local-board.md)). A project's tasks are kept that
  way by default on GitHub too.

A project is on one forge: its project repository and code together.

## Order

1. **Names:** `--dir`, `--gcp-project`, `pkg/project`, `claude --project`
   replacing `--overlay` for `--task` and `--issue`.
2. **Interactive sessions:** `claude --project` without a task.
3. **Finding and picking on GitHub:** `project ls`, `project use`,
   `:projects`, the header.
4. **Backlog per project:** `:backlog` follows the active one, and every
   project made active is dispatched.
5. **`project init`.**
6. **Azure DevOps:** listing and sessions, then the backlog.

Until step 3, `--project` takes the repository in full
(`acme/shop-project`); short names need the list.

## Decided 2026-12-14

- The repository is `<name>-project`.
- `--project` replaces `--overlay`; the two flags in its way are renamed.
- A session clones all of the project's repositories; `--repo` narrows.
- Switching project leaves the other's backlog running.

## Not here

- A view across projects, or tasks spanning two.
- A GitHub topic as a second way to mark a project. Added if someone
  can't use the name.
