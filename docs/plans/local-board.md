# The Board's tasks off the forge

Status: steps 1 and 4 built. Steps 2 and 3 are open.

## The idea

The Board's tasks (the backlog) should live on the machine that runs
onctl, not in GitHub issues or Azure DevOps work items. Two things
follow:

- **It works air-gapped.** The only forge it needs is the one the code is
  on (an internal Azure DevOps Server, say), and from that only the pull
  requests.
- **Nothing is created or changed on the forge for the Board's sake:**
  no issues, labels, comments or work items. The pull requests an agent
  opens, and the merge you ask for (`m`), are the only writes. They are
  the work itself, not bookkeeping.

## What was there (2026-12-18, `bbc0f2c`)

| backlog | where its tasks were |
|---|---|
| this machine's own, no project | `~/.onctl/backlog.json`, unless `backlog repos` or `backlog ledger` named issues |
| a project on GitHub | always its project repository's issues, labelled `onctl`, `onctl:<state>` and `repo:<name>`, with onctl's own comments as their history |
| a project on Azure DevOps | none: "its tasks would be work items, not built yet" |

A session on a GitHub project was also told to file tasks with `gh api
.../issues`.

The file store (`backlog.File`) already did everything the Board needs.
Only a project could not use it.

## Step 1: a project's tasks are kept in a file here (built)

- `~/.onctl/projects/<owner>/<repository>/backlog.json` holds the tasks.
  An Azure DevOps project's is under
  `.../projects/<host>/<collection>/<project>/<repository>/`.
- **Default: the file.** A project whose tasks this machine listed from
  its issues before (its `backlog.json.index` is here) keeps them there,
  so nothing goes missing on upgrade. `project migrate` marks the project
  it makes the same way.
- **`onctl backlog kept [file|issues]`** shows or changes it. The choice
  is stored in `backlog.json.kept`:
  - `file` copies the open tasks out of the issues, each under its number
    and with its runs. It only reads the issues: they stay open on GitHub
    for you to close.
  - `issues` is GitHub only, and is refused while the file holds open
    tasks (they would stop being listed).
- **The repository check stays.** A task on a repository that
  `project.yaml` doesn't list is refused, as the issue store refused it.
  `project.yaml` is read from the project repository (a read, on the
  internal forge).
- **Sessions** are told about the issues backlog only when the project's
  tasks are kept there. A box can't reach a file on this machine, so in
  file mode the session gets no backlog instructions.
- **Lost in the file:** a ledger issue's `blocked-by: #12` line. It is
  read from the issue's text, and the file has none. `kept file` drops it
  from the copied tasks.

This machine's own backlog (no project) is unchanged. It was already the
file unless `backlog repos` or `backlog ledger` said otherwise.

## Step 2: what still reaches the forge from the Board (open)

All of these are reads of pull requests, or writes you start yourself:

- listing each task's pull request, its state and checks (GitHub GraphQL,
  Azure DevOps REST): reads;
- finding a session's pull request from its branch: a read;
- `m` merges, at the head CI passed on: a write you ask for.

To check on an air-gapped host: does the Board make any call to
`github.com` for an Azure DevOps project? The PR lookups go by the task's
repository (`boxrun.IsAzureDevOps`), so it should not. `taskTitle` asks the
LLM server from the agent settings, else `claude -p`. Offline, that waits
up to 20s before falling back to the first sentence. It should give up at
once when no LLM server is set and `claude` can't reach its API.

## Step 3: a session that files tasks (open)

With the tasks on this machine, an agent on a box can't add one. The
agent-status stream (docs/plans/agent-status-push.md) already carries the
box's state to this machine over ssh. A proposed task could ride the
same stream: the agent writes it to a file on the box, the Board shows it
under NEEDS YOU, and you accept it into the backlog. Nothing goes to the
forge, and nothing new is opened on the box.

## Step 4: the file is the only store (built)

Step 1 kept the issues as an option. It is gone, with all of its code:

- `pkg/backlog`'s issue store (`Issues`), `Local.Repos`, `Ledger` and
  `KeptIn`, and the `blocked-by` blockers (only a ledger issue had them).
- `onctl backlog repos`, `backlog ledger`, `backlog kept` and `project
  migrate`. `backlog import` keeps only `--from`.
- `forge.Tasks` and GitHub's issue calls. `pkg/forge` is the pull
  requests, plus `Me` and `CreateRepo` for `project init`.
- A session is never told to file tasks as issues.

**Upgrading:** the `.repos`, `.ledger`, `.kept` and `.index` files beside
a `backlog.json` are now ignored, and the file is listed. Tasks still
open in issues no longer show on the Board. Before upgrading, run
`onctl backlog kept file` with the release before this change to copy
them in. Their issues stay on GitHub either way.

## Not here

- **Sharing one Board between machines or people.** "Local" means one
  machine. A team that needs a shared Board keeps its tasks in issues
  on the on-prem control plane host, later. That needs its own plan.
- **Azure DevOps work items as a store.** Not needed for the Board any
  more. If someone wants their tasks in work items for their own
  tooling, it would be `forge.Tasks` on work items, as projects.md
  planned.
- **A project with no project repository at all**, defined only on this
  machine. `project.yaml` still comes from the forge (a read). Worth
  doing if creating `<name>-project` is itself not allowed on some
  forges.
