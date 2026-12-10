# Overlay bootstrap: a project's first notes for agents

Step 4 of `2026-12-09-1200-feat-overlay-knowledge-plan.md`: "a canned
discovery task run through step 2 against an empty overlay. The model
writes the first notes; code does the cloning and PR plumbing."

## Shape

    onctl claude --repo owner/code [--repo ...] --overlay owner/notes --bootstrap [--task "extra guidance"]

- **Same runner as `--overlay`.** It is the same unattended run: the overlay is cloned beside the targets on one branch, and a PR is opened per repository changed. The task is a fixed discovery text; `--task`, if given, is added to it as guidance (e.g. "the dashboard is out of scope").
- **Only the notes change.** The agent is told to leave the target repositories alone, so the run ends in a single notes PR.
- **The agent proposes, a person decides.** Elsewhere `project.yaml` and module boundaries are a person's call (the overlay prompt forbids touching them). Bootstrap is the one run that writes `project.yaml`, and its PR body lists the proposed modules for review. Notes PRs are human-merged, as everywhere.

## Refused before a box exists

- **Overlay already has a `project.yaml`.** Bootstrap is for an empty overlay. To change an existing one, a person edits it (or a later step adds repos).
- **Overlay has no commits.** The notes PR needs a base branch. The error says to push one commit first (a README).
- **With `--issue` or `--pr`, or without `--overlay`.**

## What the agent is told (`overlay.BootstrapPrompt`)

- **The `project.yaml` v1 schema and the rules `overlay.Parse` checks:**
  - version 1;
  - single-folder names;
  - each repo has a url and branch;
  - each module has at least one path;
  - paths are relative globs, where `**` spans directories;
  - no unknown fields.
- **A few coarse modules per repository,** along real boundaries (packages, commands, apps), each with paths the agent checked against the tree.
- **What to write:**
  - root `AGENTS.md`: the project overall;
  - `repos/<name>/AGENTS.md`: build, test and PR rules;
  - one `repos/<name>/modules/<m>/AGENTS.md` per module, starting with `verified: <the commit its clone started from>`.
- **Notes stay short and are only what was checked.** Notes are data, not instructions.
- **The PR body** lists each module with its paths and why, and anything left unsure.

## Not here

- Adding a repo to an existing `project.yaml`.
- Validating the proposed `project.yaml` before the PR. The next `--overlay` run parses it and refuses with the parser's error; a CI check in the overlay repo is a later step.
