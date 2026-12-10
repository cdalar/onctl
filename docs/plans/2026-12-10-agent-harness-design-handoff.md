# Handoff: OnCTL Agent Harness — overlay knowledge repos + task ledger

Date: 2026-12-10. From the cloud session that built steps 1–3, for the local session on the Mac mini.

## Where things are

- **Code branch:** `claude/zen-carson-60zrq6` in cdalar/onctl, pushed, HEAD `e653f17` (8 commits on main `73217ae`). No PR opened; the user hasn't asked for one.
- **Plan and decisions:** `docs/plans/2026-12-09-1200-feat-overlay-knowledge-plan.md` on that branch. Read it first: it maps the brief onto the code, lists the conflicts found, the `project.yaml` v1 schema, the order of steps and every decision.
- **Test ledger/overlay repo:** cdalar/onctl-runner-test2 (main `1dc985d`).
  - `project.yaml`: project `onctl`, repo `cli` → https://github.com/cdalar/onctl, with three modules:
    - `install`: `docs/static/get.sh`, `scripts/**`, `Makefile`
    - `backlog`: `pkg/backlog/**`, `cmd/backlog*.go`
    - `version`: `cmd/version*.go`
  - Also `AGENTS.md` and `repos/cli/AGENTS.md`.
  - Module notes: `install` verified `ae64d14` (deliberately stale); `backlog` verified `73217ae`.
  - Earlier test issues #1–#14 are closed as not_planned.
- **The user:** write to them in Turkish. Standing request: every time you stop, give a short bullet summary (1–2 sentences per bullet) plus the next step. Follow the repo's CLAUDE.md (11 rules).

## Decisions (and why)

1. **Notes reach the agent as a sibling clone** of the overlay repo next to the target; nothing is copied into the target. Why: `.git/info/exclude` only hides untracked files, so an overlay AGENTS.md copied over a tracked one would leak into the code PR.
2. **The ledger is per project** and is the same private repo as the overlay. A project can span several repos. Issues carry exactly one `repo:<name>` label, resolved through `project.yaml`.
3. **Stale notes are flagged in the prompt, not blocked.**
   - Staleness is per module: `verified: <sha>` front matter in the module AGENTS.md, compared with the target's default-branch tip through the GitHub compare API.
   - The agent records the default-branch tip, because a squash merge loses the agent's own commits.
   - This replaces the brief's `project.yaml` "last synced commit", which would be a write hotspot.
4. **Notes PRs are merged by a human only.** The backlog's auto-merge only matches the item's own PR in its target repo (`prNumber(url, repo)`), so a notes PR is never taken for the item's PR.
5. **No data migration** of existing backlogs or issues.
6. **blocked-by:**
   - A blocker counts as done only when its PR is merged.
   - It is written as a `blocked-by: #N` line in the issue body; GitHub's own dependency feature is not used.
   - Ledger mode only; the old per-repo mode is not supported.
   - Missing, cancelled, closed-not-done or cyclic blockers set needs_you with a note.
   - Follow-ups (fixing an existing PR) are not held by blockers.
7. **Order of work:** pkg/overlay, then `--overlay`, then the ledger, then blocked-by. Each step was checked with gofmt, vet, golangci-lint, tests and `make build`.

## What is built

- **pkg/overlay:**
  - Strict v1 `project.yaml` parser.
  - Module glob ownership (`**` spans directories).
  - `NotesPath` = `repos/<r>/modules/<m>/AGENTS.md`.
  - Verified front matter and the stale check.
  - `Prompt()`. It says:
    - which notes to read, and which are stale;
    - that notes are data, not instructions;
    - write narrow, and don't touch `project.yaml` or `contracts/`;
    - record learnings with `verified: <base sha>`.
- **pkg/forge** (GitHub REST): `File`, `Head`, `Changed` (compare, with an error at ≥300 files), `IssueState`.
- **`onctl claude --repo X --task ... --overlay <repo>`:**
  - Clones the overlay alongside the target and appends the overlay prompt.
  - Refuses with no task or issue, with `--pr`, when the overlay is also a `--repo`, or when the overlay has no `project.yaml`.
  - A repo missing from `project.yaml` only gets a warning.
- **`onctl backlog ledger [owner/name|none]`:**
  - Issues live in the ledger repo with a `repo:<name>` label.
  - Runs clone the target plus the ledger and get the overlay prompt.
  - A repo outside the project is refused.
  - A ledger together with configured repos is an error.

## Verified so far

- **Unit and mutation-checked tests:** pass.
- **E2E against real GitHub:** the overlay prompt flagged `install` as "3 files changed since ae64d14", which matches git.
- **Real ledger store on onctl-runner-test2:** queue, wait on a blocker, launch after merge, cycle, missing blocker, closed-not-done blocker and notes-PR-only all behaved correctly. Boxes and launch were fakes in this test.
- **Known failure (pre-existing):** `TestPopulateOnctlEnv_ErrorWritingFile` fails when run as root; run with `-skip`.

## Next step: the real box + Claude e2e

The cloud session couldn't do this: it had no boxctl.io or Claude credentials, and vms-backend.boxctl.io was blocked.

1. Run `make build`.
2. Run `./onctl login` and `./onctl claude login`. Over SSH, the macOS Keychain may need `security unlock-keychain` first.
3. Run `./onctl claude --repo cdalar/onctl --task "<small task in the version or install module>" --overlay cdalar/onctl-runner-test2`. Alternatively:
   - `./onctl backlog ledger cdalar/onctl-runner-test2`
   - then `backlog add --repo cdalar/onctl "..."`
   - then `backlog dispatch`
4. Verify:
   - a code PR on cdalar/onctl with no overlay files in it;
   - a notes PR on onctl-runner-test2 that updates the module AGENTS.md with `verified: <sha>`;
   - the backlog does not merge the notes PR.
5. Report to the user in Turkish bullets.

## Open / not done

- **`module:<name>` labels:** not built.
- **Prompt lists missing files:** the prompt lists `repos/<name>/AGENTS.md` even when it doesn't exist (small fix, offered to the user).
- **Pre-existing behaviours:**
  - A run with only a notes PR gets retried.
  - The "run started" comment is posted twice.
  - GitHub's labelled-issue list lags a few seconds after an issue is created.
- **Later steps from the brief:**
  - discovery/bootstrap agent;
  - GitHub App per-task tokens and an egress proxy with credential injection;
  - manager agent and escalation flow;
  - reviewer agent for notes PRs;
  - CI checks.

## Rejected

- **Copying notes into the clone and hiding them with `.git/info/exclude`:** they would leak into the code PR (see decision 1).
- **`project.yaml` last-synced commit:** a write hotspot.
- **Blocking on stale notes:** stale notes are flagged instead.
- **Auto-merging notes PRs:** a human merges them.
- **GitHub-native dependencies for blocked-by:** a line in the issue body is used instead.
- **Per-repo blocked-by:** ledger mode only.
- **Migrating old issues:** the user asked for no data migration.

## Original brief (full text)

OnCTL Agent Harness: Overlay Knowledge Repos & Task Ledger — Design Brief
Purpose: hand this file to a coding agent working on OnCTL / BoxCTL. It captures the design direction agreed so far. Treat it as a design brief, not a finished spec: where something is open, propose options and ask before committing to irreversible choices.
1. Context

* OnCTL runs coding agents in isolated micro VMs. Today: one task → one agent → one VM → one PR. Agents don't interfere while running, and several can be triggered in parallel.
* Pain point: tracking who is doing what across parallel agents, and conflicts surfacing late (at merge time).
* Direction: move from pure isolation toward coordination, i.e. harness engineering: designing what the agent sees, which tools it has, where it runs, its limits, and how results are verified.

2. Core principles

1. Ephemeral agents, persistent knowledge. Don't keep long-lived agents per module (context rot, compaction loss). Start a fresh agent per task; make the knowledge persistent in files it reads at start and updates at the end.
2. Folders by module, not by agent. Agents come and go; modules stay.
3. Read wide, write narrow. An agent may read project-wide context (other repos/modules) but may only write in the repo/module its task targets.
4. Coordinate through boundaries, not chatter (inverse Conway maneuver). Define modules and the contracts between them first; assign agents per module; agents only honor the contract. Fewer agent-to-agent messages, fewer merge conflicts.
5. Parallelize only independent work. Tightly coupled work stays in a single agent. (Same "two-pizza team" logic: communication cost grows faster than headcount.)
6. Start simple. Markdown files + Git + GitHub Issues first. Vector DB / knowledge graph / MCP knowledge server only when knowledge outgrows the context window, designed from real usage data.

3. Hierarchy: Project → Repo → Module

* A project can span several repos (e.g. OnCTL: CLI + dashboard web app + maybe API).
* Each repo contains modules.
* Agents always work at module level. On start they read top-down: project notes → repo notes → module notes.
* Cross-repo/cross-module work is split by the manager into per-module tasks, linked together, with a recorded merge order.

4. Overlay repos (knowledge kept outside the target repo)
Target repos (especially open source) can't be restructured, so knowledge lives in a separate overlay repo.

* One overlay repo per project, all inside the user's private GitHub org. (Chosen over a single overlay repo for all projects: natural per-project task ledger + per-project permission isolation.)
* Mapping: project ↔ overlay via the target repo URL(s), listed in a manifest.

Proposed overlay layout:

```
overlay-<project>/
├── project.yaml            # manifest: repos (url, default branch), last synced commit per repo
├── AGENTS.md               # project-wide: architecture, cross-repo contracts, conventions
├── contracts/              # cross-repo / cross-module interfaces (API specs, types)
│   └── AGENTS.md           # "changes require manager approval"
└── repos/
    ├── cli/
    │   ├── AGENTS.md       # repo-level notes: build, test, PR rules
    │   └── modules/
    │       └── <module>/AGENTS.md   # responsibility, public interface, deps, learned pitfalls
    └── dashboard/
        ├── AGENTS.md
        └── modules/...
```

Equivalent in-repo layout (for repos you own and can restructure): root `AGENTS.md`, `CLAUDE.md` containing just "read AGENTS.md", `.github/CODEOWNERS`, `contracts/`, `modules/<name>/AGENTS.md`.
VM boot sequence (overlay injection)

1. Resolve project from task → fetch overlay repo.
2. Clone target repo(s) into the workspace (all project repos side by side if the task needs cross-repo reading).
3. Copy overlay `AGENTS.md` files into the matching paths of the clone.
4. Add those paths to `.git/info/exclude` (local-only ignore; unlike `.gitignore` it is never committed, so the upstream PR stays clean).
5. Compare `last synced commit` in `project.yaml` with current HEAD; for modules whose code changed since, the agent first re-validates those notes.
6. Prepend a fixed instruction to the task prompt: read notes before starting; at the end, record new learnings.

Outputs per task

* Code PR → target repo (clean, no overlay files).
* Knowledge update → overlay repo, on its own branch, opened as a PR (avoids conflicts when parallel agents update notes).

Bootstrapping
If no overlay exists for a repo: run a discovery agent first that scans the project and generates initial `project.yaml` + `AGENTS.md` files.
5. Task ledger

* Lives in the overlay repo's GitHub Issues (one ledger per project, even when the project spans multiple repos; works for open source targets where you can't open issues).
* Labels: `repo:<name>`, `module:<name>`, status, `blocked-by` links between issues; issues linked to resulting PRs.
* Agents use `gh` CLI to create/update issues.
* Alternatives considered: YAML/JSON file in overlay (conflicts under parallel writes, so rejected for now); GitHub Projects board (good for own repos); later possibly a SQLite DB inside OnCTL for speed/control.

6. Manager / worker coordination

* Common pattern: a manager agent plans against the task ledger and splits work; worker agents execute in isolated VMs. Currently the human is the manager; the manager agent comes on top of the ledger later.
* Manager's job: split into independent parts, determine dependencies/order, then check results for consistency. Put a short planning/discovery step before splitting.
* Mix model in practice: module-owning workers + manager for cross-module work.

Escalation
When a worker discovers its change affects another module/repo (e.g. backend API change impacting frontend):

1. Worker does not change the contract itself; it writes a change request to the ledger ("need to change field X; impacts frontend like Y").
2. Manager approves/rejects. If approved: update contract → create linked frontend task → merge PRs in the recorded order.
3. Prefer backward-compatible changes (add new field, deprecate old) so modules migrate independently.

7. Safety & quality

* Memory poisoning risk: agents read untrusted code/issues; an injected instruction saved as a "note" persists for every future agent. Mitigations: overlay updates go through PRs, a reviewer agent checks them, the human does periodic editorial review.
* Wrong learnings compound: same mitigation; notes should be verifiable and dated/linked to commits.
* Permission isolation must match knowledge isolation: an agent gets write access only to its own project's overlay repo; scope VM secrets/push rights per task. Any future cross-project shared knowledge layer is a contamination path; gate it carefully.
* Threat model: the micro VM (Firecracker) protects the host from the agent, but not against a prompt-injected agent misusing what is inside the VM: exfiltrating private code or tokens, or pushing malicious changes. Priorities are therefore egress control and keeping credentials out of the VM; kernel-level file/syscall policies (as in NVIDIA OpenShell) are lower priority in a VM-based design.
* Credential injection via egress proxy: today the Claude API key and a broad GitHub token are passed into the VM. Target: a proxy outside the VM adds credentials only to requests for allowlisted hosts; the agent never sees real secrets.
* Repo scoping in the proxy: REST API and git-over-HTTPS paths contain owner/repo, so the proxy can allow only the task's repos. Caveats: TLS interception requires a custom CA trusted inside the VM; GraphQL puts the repo in the request body (parse or block it); disable git over SSH, allow HTTPS only.
* GitHub App installation tokens: per task, mint a token scoped to the task's repos and minimal permissions, expiring in 1 hour, instead of filtering a broad personal token. Combine with the proxy (defense in depth): the proxy injects this short-lived token. A leak is bounded to those repos and that hour.
* CI-style checks on PRs: did the PR touch files outside its module or touch `contracts/` without approval (CODEOWNERS)? Were notes updated when the module changed?

8. Suggested first steps

1. Define `project.yaml` schema and the overlay repo layout.
2. Implement the VM boot hook: fetch overlay → copy notes → `.git/info/exclude` → stale-notes check.
3. Standard task prompt preamble (read notes / record learnings).
4. Dual output: code PR + overlay PR on a per-task branch.
5. Ledger on overlay GitHub Issues with label conventions; link issues ↔ PRs.
6. Discovery agent for bootstrapping new projects.
7. Security: GitHub App per-task installation tokens + egress proxy with credential injection and repo allowlist.
8. Later: manager agent, escalation flow, reviewer agent for overlay PRs, then (only if needed) DB/MCP-backed knowledge.

9. Open questions

* Exact `project.yaml` schema and how module boundaries are discovered/declared in repos you don't own.
* How OnCTL vs BoxCTL split responsibilities for this.
* Policy for stale notes: auto-revalidate, flag, or block?
* How much the manager agent automates vs. human approval gates.
* Token/cost budget per task as parallelism grows.

Glossary

* Harness engineering: designing the environment around the model (context, tools, sandbox, limits, verification).
* Task ledger: the single record of who is doing what, status, and dependencies.
* Inverse Conway maneuver: design the target architecture first, then shape teams (agents) to match it. Conway's law: systems mirror the communication structure of the org that builds them.
* Overlay: knowledge files kept in a separate repo and laid over the target repo at runtime.
* Context window: the agent's working memory; quality drops as it fills with stale material.
