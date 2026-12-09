# Overlay knowledge repos and the task ledger: Plan

Status: decisions 1 and 2 taken (2026-12-09, below); steps 1 (`pkg/overlay`), 2 (`--overlay`) and 3 (ledger, with `blocked-by`; `module:` labels not yet) built. Maps the design brief "OnCTL Agent
Harness: Overlay Knowledge Repos & Task Ledger" onto what onctl already
has, names where the brief conflicts with existing code, and proposes
an order. Open decisions are marked **Decision**.

## What onctl already has (checked at `73217ae`)

| Brief asks for | Already there | Gap |
|---|---|---|
| Ephemeral agent per task | `onctl claude --task`, one box per run (`pkg/run/task.go`) | none |
| Several repos side by side | `Options.Repos` / `Session.RepoDirs`, one clone each | none |
| Fixed preamble on the task prompt | `run.TaskPrompt` | add the "read notes / record learnings" text |
| Dual output (code PR + notes PR) | the runner opens one PR per repo from `pr-<dir>.md` files the agent writes | treat the overlay as one more repo: nothing new needed |
| Files fetched from a repo and laid onto the box | `pkg/harness` (rules → `/etc/claude-code`, fetched by `name@ref` from a repo) | overlay is per *project*, private, and is knowledge not rules |
| Task ledger on GitHub Issues | `pkg/backlog` issue store: `onctl`, `onctl:queued` … labels, run history as `<!-- onctl {json} -->` comments (`docs/plans/agent-layer.md`) | issues live in the **target** repo; no module labels; no `blocked-by` |
| Credentials kept off the box | `--github forward`: host-side `TokenServer` hands a token per request | the token is still the user's broad one; no GitHub App, no egress proxy |
| OnCTL vs BoxCTL split | `2026-12-04-…-retire-boxctl-cli-plan.md`: onctl is the only CLI, boxctl is the service | answers that open question for the CLI side; the egress proxy is a boxctl (server/VM) concern |

## Conflicts with the brief

1. **Copying `AGENTS.md` into the clone can clobber tracked files.**
   `.git/info/exclude` only hides *untracked* files. Many repos (onctl
   itself) already track a root `AGENTS.md` and `CLAUDE.md`; overwriting
   them shows up as a modification and lands in the code PR on the
   agent's `git commit -a`. Also, as far as I know Claude Code
   auto-loads `CLAUDE.md`, not `AGENTS.md`, so a copied `AGENTS.md` is
   only read because the preamble says so anyway.
   **Decision 1 — taken: (a) sibling clone.** Where the notes sit on the box:
   - (a, recommended) **Sibling clone, nothing copied.** The overlay is
     cloned next to the target(s) as one more repo of the run. The
     preamble lists the notes to read by path. No clobbering, no
     exclude bookkeeping, and the notes PR comes from the existing
     multi-repo runner for free.
   - (b) Copy into the tree only where the path is untracked, skip and
     warn on collisions. Needs a new post-clone hook: today
     `Options.Configure` runs *concurrently* with the clone
     (`pkg/run/session.go`), so it can't write into it.

2. **The ledger's home.** `agent-layer.md` decision put task issues in
   the target repo. The brief puts them in the overlay repo (works for
   open-source targets). Proposal: keep the backlog engine (`Decide`)
   unchanged and add a *ledger repo* setting to the issue store: issues
   live there, and each item's target repo(s) move into the existing
   fenced `onctl:` block (`repo=owner/name`), next to `model=` and
   `harness=`.
   **Decision 2 — taken:** the ledger is per *project*, not per git
   repo. Its issues live in the project's private repo, which can span
   many target repos. Confirmed: that private repo is the overlay repo
   itself (one private repo per project for notes and ledger).

3. **`last synced commit` in `project.yaml` would be a write hotspot.**
   Every task's notes PR would bump it, so parallel notes PRs conflict
   on one line: the reason a YAML ledger was rejected. Proposal: each
   module's notes carry their own `verified: <sha>` front matter; a
   module is stale when `git log <sha>..HEAD -- <its paths>` is
   non-empty. Two notes PRs then conflict only when they touch the same
   module, which is the conflict you want to see.

4. **The backlog merges PRs** (`gh pr merge --match-head-commit` path).
   Overlay PRs must never be auto-merged (memory poisoning, brief §7).
   The dispatcher has to tell the notes PR from the code PR and leave
   the former for review. **Decided:** notes PRs are merged by a human
   only; a reviewer agent may be added later in front of that, never
   instead of it.

## Proposed `project.yaml` (v1)

```yaml
version: 1
name: onctl
repos:
  - name: cli                       # the folder under repos/ in the overlay
    url: https://github.com/cdalar/onctl
    branch: main
    modules:
      - name: backlog
        paths: [pkg/backlog/**, cmd/backlog*.go, cmd/tuibacklog*.go]
```

Module boundaries are declared as path globs, because in a repo you
don't own nothing else can declare them. The same globs drive the
stale check and the later "PR touched files outside its module" check.
Module notes: `repos/<repo>/modules/<module>/AGENTS.md`, front matter
`verified: <sha>`.

## Order

1. **`pkg/overlay`** — parse and validate `project.yaml`; map a path to
   its module; list stale modules from `git log` output (pure, tested
   without git).
2. **`onctl claude --task … --overlay owner/repo`** — clone the overlay
   beside the target(s) on the task's branch, append the preamble
   (notes to read, stale modules to re-validate first, record learnings
   in the overlay, one PR per repo). Reuses the multi-repo runner.
   Built: stale notes are found before the box exists, from GitHub
   (contents and compare APIs), since the targets aren't cloned yet. A
   comparison that fails (commit force-pushed away, 300+ files changed)
   flags the module rather than refusing the run. The commit to record
   as `verified` is the target's default-branch tip the clone starts
   from, given in the prompt: the agent's own commits don't survive a
   squash merge.
3. **Ledger repo for the backlog** (Decision 2), `module:` and `repo:`
   labels, `blocked-by` as a line in the `onctl:` block.
   Built: `onctl backlog ledger owner/name`. The ledger's issues are the
   backlog; an issue's `repo:<name>` label (a repository of
   project.yaml) is the repository its task runs on, and an issue
   without one waits, saying so. The fenced `onctl:` block proposed
   above doesn't exist in the code (fields live in marker comments), so
   the label is used instead: a person can set it by hand. Code runs get
   the notes cloned beside them, as `--overlay` does. An item's pull
   request is only ever one of its own repository's (`prNumber` checks
   the URL's repository), so the backlog never merges a notes PR.
   `blocked-by` (decided 2026-12-09: a line in the issue body, not
   GitHub's own issue dependencies; ledger only; a blocker counts once
   its pull request is merged): a task's first run waits until every
   blocker is done. A blocker that never will be -- cancelled, closed
   without being done, not a backlog task, no such issue, or a cycle --
   makes the task need you, saying which. Blockers gone from the list
   are looked up on GitHub once per load. Follow-ups on a task's own
   pull request aren't held. Not built: `module:` labels (nothing reads
   them yet).
4. **Bootstrap** — a canned discovery task run through step 2 against
   an empty overlay. The model writes the first notes; code does the
   cloning and PR plumbing.
5. **Credentials** — GitHub App installation tokens per task, minted
   host-side and served through the existing `TokenServer`, scoped to
   the run's repos. The egress proxy with credential injection is a
   boxctl/VM image change and gets its own plan.
6. Later, unchanged from the brief: manager agent, escalation, reviewer
   agent for notes PRs, CI boundary checks.

## Decided 2026-12-09

- Ledger and notes share one private repo per project.
- Stale notes are flagged in the task prompt; the task is not blocked
  and no separate re-validation run is started. The agent checks the
  flagged modules' notes against the code first and puts the corrected
  notes, with a new `verified:` commit, in its notes PR.
- Notes PRs: human merge only.
- Next PR: step 2 (`--overlay`).
- Step 3 migrates no data: existing issues in target repos stay where
  they are. Only new backlog items go to the project's ledger repo.

## Open, not decided here

- How much the manager automates vs. human gates.
- Cost budget per task as parallelism grows (the backlog's per-kind run
  budget is the existing lever).
