---
title: Retire the boxctl CLI - Plan
type: feat
date: 2026-12-04
topic: retire-boxctl-cli
execution: code
artifact_contract: ce-unified-plan/v1
product_contract_source: ce-brainstorm
---

# Retire the boxctl CLI - Plan

## Goal Capsule

- **Objective:** A change to the command line or the terminal UI is made once. onctl is the only command-line tool for boxctl.io, and no boxctl CLI exists.
- **Means:** onctl gains the terminal commands only boxctl has today, then `boxctl-io/boxctl-cli` is archived.
- **Product authority:** boxctl is a backend service with an API, and the web is its main interface. onctl is the optional CLI for it.
- **Open blockers:** None.

---

## Product Contract

### Summary

boxctl becomes the name of the hosted service only: its API, its server and its web interface.
onctl gains the commands needed at a terminal that only the boxctl CLI has, and the Claude Code plugin and the boxctl.io installer switch to onctl.
The boxctl CLI is then archived in a hard cut.

### Problem Frame

onctl and the boxctl CLI do the same job, and each has its own commands and its own terminal UI.
boxctl-cli already imports onctl's packages, but every feature or tui change still has to be made in both, and each onctl change needs a tag and a version bump in boxctl-cli before it shows up there.

`docs/plans/control-plane.md` decision 2 planned to shrink the boxctl CLI to a thin wrapper around onctl so the hosted service kept a command of its own name.
A wrapper still means a second repository, a second release and a version pin.
The boxctl CLI has one user, its author, so a command named `boxctl` serves nobody else.

### Key Decisions

- **No boxctl CLI at all.** (session-settled: user-directed — chosen over one binary installed under two names and over the thin wrapper of `docs/plans/control-plane.md` decision 2: boxctl is a backend service whose interface is the web and its API, and onctl is the optional CLI for it.) Governs R9, R10, R11, R13.
- **Only terminal work is ported.** (session-settled: user-directed — chosen over porting every boxctl command and over retiring first and porting on demand: managing boxes belongs to the web and the API, so onctl carries only what is needed at a terminal or in the plugin.) Governs R1, R2, R3, R4, R5, R6.
- **Hard cut.** (session-settled: user-directed — chosen over a last boxctl release that tells users to switch: the boxctl CLI's only user is its author.) Governs R11, R12.
- **The Claude Code plugin moves to onctl.** (session-settled: user-approved — chosen over leaving it in boxctl-cli: it calls the `boxctl` binary, which goes away.) This reverses the removal recorded in `docs/plans/boxes-provider.md`. Governs R9.
- **onctl gets the browser login.** (session-settled: user-approved — chosen over token paste only: a web-first service expects approval in the browser, and onctl already has the client for it.) Governs R7.
- **Provider defaults do not change.** (session-settled: user-approved — chosen over making the hosted service onctl's default provider: onctl stays a multi-provider tool.) `onctl claude` and `onctl backlog` keep defaulting to hosted boxes; other commands need `-p boxes`. Governs R8.
- **"boxctl" stays the service's name.** (session-settled: user-approved — chosen over renaming what is on the box: boxctl is still what the service is called.) Governs R13.

### Requirements

**Commands onctl gains**

- R1. onctl runs one command in a fresh, disposable box and prints its result, as `boxctl exec` does.
- R2. onctl copies files and directories between this machine and a box in either direction, as `boxctl cp` does.
- R3. onctl publishes a box's port at a public URL, lists the published URLs, and removes them, as `boxctl expose`, `expose ls` and `unexpose` do.
- R4. onctl lists every run, going and ended, from the command line, as `boxctl runs` does.
- R5. `onctl claude` accepts a harness, a task, a pull request, an issue, a model, an effort and more than one repository, and onctl lists the harnesses it can use.
- R6. onctl shows the status and the logs of an unattended run, and fetches a run's evidence from its box.
- R7. `onctl login` opens the browser for approval, prints the link to open elsewhere when it has no browser, and still accepts a pasted token.
- R8. A command the chosen provider cannot perform says so and names the provider.

**Retiring the boxctl CLI**

- R9. The Claude Code plugin ships from the onctl repository under the name `onctl` and uses only the `onctl` command.
- R10. boxctl.io's installer, at its current addresses, installs onctl and no `boxctl` or `bx` command.
- R11. `boxctl-io/boxctl-cli` publishes no further release and is archived with a note that points to onctl; saved boxctl logins are not migrated.
- R12. The boxctl CLI is archived only after R1 to R10 are in a released onctl.

**Names and state**

- R13. On this machine onctl keeps its state under `~/.onctl` and reads `ONCTL_*` variables only; names on the box and the service's addresses stay as they are.
- R14. Backlog items in the current backlog file are still there after the file moves under `~/.onctl`.

**Documentation**

- R15. onctl's documentation describes hosted use with onctl alone, and boxctl.io's pages stop naming `boxctl` commands.
- R16. `docs/plans/control-plane.md` decision 2 and step 5 record this decision, and `docs/plans/shared-tui.md` is marked as superseded.

### Acceptance Examples

- AE1. **Covers R7.** Given a session over ssh with no browser, when `onctl login` runs, then it prints the approval link and waits until the login is approved elsewhere.
- AE2. **Covers R8.** Given a provider with no public URLs, when the expose command runs against it, then onctl says that provider does not support it and changes nothing.
- AE3. **Covers R10.** Given a machine with neither tool, when the boxctl.io install command runs, then `onctl` is on the path and `boxctl` and `bx` are not.
- AE4. **Covers R14.** Given items in the current backlog file, when the first onctl with the new location runs `onctl backlog ls`, then the same items are listed.
- AE5. **Covers R9.** Given a machine with no `boxctl` binary, when the plugin's remote bash is turned on, then commands run in a box.

### Success Criteria

- A feature or a tui change is made in one repository and needs no version bump anywhere else.
- A working day with the plugin, `onctl claude` runs and the backlog needs no `boxctl` binary installed.

### Scope Boundaries

Not carried into onctl; the web or the API does these:

- Backups, restore, and downloading or importing a snapshot bundle.
- `keep` and `label`.
- The local `boxctl dashboard` page; the hosted web replaces it.
- A `board` command; onctl's tui is the terminal UI.
- `create --idle-ttl` and the root `--api-url` flag.

Deferred for later:

- Public documentation of the boxctl API for people who write their own programs against it.
- Adding `keep` and `label` to the web.

Not part of this work:

- Changing which provider onctl uses by default.
- Renaming anything on the box or on the server.
- Changes to the boxctl server beyond its installer and the pages that name `boxctl` commands.

### Dependencies / Assumptions

- The web already offers backups, restore, snapshot download and public URLs. This was checked against `boxctl-io/boxctl` `dashboard/app` at commit 2cfba67.
- No `keep` or `label` control was found in the web at that commit, so those two are reachable through the API only.
- The installer scripts are served by the dashboard in `boxctl-io/boxctl` (`dashboard/public/get.sh`, `dashboard/public/get-edge.sh`), so R10 is a change in that repository.
- onctl's API client already has the calls behind R1, R3 and R7 (`pkg/boxesapi`); no onctl command uses them yet.
- This plan spans three repositories: `cdalar/onctl`, `boxctl-io/boxctl-cli` and `boxctl-io/boxctl`.

### Outstanding Questions

Deferred to Planning:

- What boxctl's tui and `board` show or do that onctl's tui does not. Planning lists the gaps; the user decides for each whether it is ported or dropped.
- Which pages and server files in `boxctl-io/boxctl` name `boxctl` commands, such as the login approval page.
- What the plugin on this machine is installed from today (`cdalar/onctl` and `cdalar/boxctl` marketplaces), and what has to be removed.

### Sources / Research

- `docs/plans/control-plane.md`: decision 2 and step 5, which this plan replaces; decision 8, which stays.
- `docs/plans/boxes-provider.md`: an earlier proposal to retire boxctl, reversed at the time, and the plugin's removal from onctl (#1187).
- `docs/plans/shared-tui.md`: the plan to share one tui package between both CLIs.
- `cmd/login.go`: onctl's login is token paste only; `pkg/boxesapi/login.go` holds the browser-login client.
- `pkg/run/cli.go`: the names that differ per CLI and the box-side names shared by both.
- `pkg/backlog/backlog.go`: onctl's backlog file is `~/.boxctl/backlog.json` today.
- In `boxctl-io/boxctl-cli`: `cmd/` for the commands listed above, `claude-plugin/bin/boxctl-claude` for the plugin's calls to `boxctl`, `scripts/release-build.sh` and `.github/workflows/` for its releases.
