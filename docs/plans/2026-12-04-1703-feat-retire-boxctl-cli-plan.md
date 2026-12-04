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
- **Means:** onctl gains the terminal commands only boxctl has today (KTD1), then `boxctl-io/boxctl-cli` is archived.
- **Product authority:** boxctl is a backend service with an API, and the web is its main interface. onctl is the optional CLI for it.
- **Authority:** The Product Contract decides behaviour, the Planning Contract decides mechanism, and a unit overrides neither.
- **Execution profile:** One pull request on `cdalar/onctl` carrying U1 to U13. The implementer ships it, and it merges once checks are green. The work in `boxctl-io/boxctl` and `boxctl-io/boxctl-cli` is follow-up, listed under Scope Boundaries.
- **Stop conditions:** Stop if a ported command needs a server change, or if a session-settled Key Decision turns out not to work.
- **Open blockers:** None for the onctl pull request.

---

## Product Contract

Product Contract preservation: changed: R14 and AE4. onctl's own backlog already lives in `~/.onctl/backlog.json`, so the requirement is to carry boxctl's items in, not to move a file.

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
- **No local dashboard command.** (session-settled: user-directed — chosen over porting `boxctl dashboard`: it duplicates the hosted web and would be a third interface to maintain.)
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
- R14. Open items in boxctl's backlog file can be carried into onctl's backlog with one command, and none is lost.

**Documentation**

- R15. onctl's documentation describes hosted use with onctl alone, and boxctl.io's pages stop naming `boxctl` commands.
- R16. `docs/plans/control-plane.md` decision 2 and step 5 record this decision, and `docs/plans/shared-tui.md` is marked as superseded.

### Acceptance Examples

- AE1. **Covers R7.** Given a session over ssh with no browser, when `onctl login` runs, then it prints the approval link and waits until the login is approved elsewhere.
- AE2. **Covers R8.** Given a provider with no public URLs, when the expose command runs against it, then onctl says that provider does not support it and changes nothing.
- AE3. **Covers R10.** Given a machine with neither tool, when the boxctl.io install command runs, then `onctl` is on the path and `boxctl` and `bx` are not.
- AE4. **Covers R14.** Given open items in boxctl's backlog file, when the import command is pointed at that file, then each of them is listed by `onctl backlog ls`, and running the import again adds nothing.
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
- boxctl's `ssh --detach/--wait/--follow/-T`, `ls -a/-p/-l`, and `pause|resume|rm all`.

Considered and not built in this plan:

- boxctl's image pick from a repository's root files. onctl keeps its `go.mod` check; revisit if a run starts on the wrong image.
- A plugin hint printed after `onctl login`, which the removed plugin had. The docs carry the install steps.
- Removing the `run.Names` seam in `pkg/run/cli.go`, which only boxctl-cli overrides. It is harmless once that repository is archived.
- A new capability-matrix column for public URLs or exec. KTD2 covers R8 without it.

Deferred for later:

- Public documentation of the boxctl API for people who write their own programs against it.
- Adding `keep` and `label` to the web.

### Deferred to Follow-Up Work

These wait on an onctl release that contains this plan's pull request. Tagging a release needs the user's go-ahead, so they cannot finish inside this work.

- **`boxctl-io/boxctl`, the installer (R10, AE3).** `dashboard/public/get.sh` downloads from `boxctl-io/boxctl-cli` releases today. onctl already publishes `onctl-<os>-<arch>` archives with the same `checksums.txt` format and has its own installer in `docs/static/get.sh`. Known gaps to settle there: onctl has no windows/arm64 archive, `onctl version` prints no build time, and the `bx` link and Git Bash support exist only in boxctl's script.
- **`boxctl-io/boxctl`, the pages (R15).** About 148 lines in 35 files name a `boxctl` command, mostly `dashboard/content/docs/cli.md` and `ai-agents.md`, the CLI-login approval page, the tokens page, the sandbox page, and two email templates pinned by `server/internal/notify/notify_test.go`.
- **`boxctl-io/boxctl-cli`, the archive (R11, R12).** A README and `AGENTS.md` notice, `edge.yml` and dependabot switched off in the same commit so the notice does not publish an edge build, then the repository archived.
- **This machine.** Uninstall the `boxctl@boxctl` plugin and its marketplace, reinstall `onctl@onctl` from the restored plugin, and remove `~/.boxctl` once R14's import has run.

Not part of this work:

- Changing which provider onctl uses by default.
- Renaming anything on the box or on the server.
- Changes to the boxctl server beyond its installer and the pages that name `boxctl` commands.

### Dependencies / Assumptions

- The web already offers backups, restore, snapshot download and public URLs. This was checked against `boxctl-io/boxctl` `dashboard/app` at commit 2cfba67.
- No `keep` or `label` control was found in the web at that commit, so those two are reachable through the API only.
- The installer scripts are served by the dashboard in `boxctl-io/boxctl` (`dashboard/public/get.sh`, `dashboard/public/get-edge.sh`), so R10 is a change in that repository.
- onctl's API client already has the calls behind R1, R3 and R7 (`pkg/boxesapi`); no onctl command uses them yet.
- The server does not depend on which CLI calls it: no User-Agent check, no CLI version endpoint. The browser login keeps the `cli: <hostname>` label the approval page expects.
- This plan spans three repositories: `cdalar/onctl`, `boxctl-io/boxctl-cli` and `boxctl-io/boxctl`.

### Outstanding Questions

Gate on archiving boxctl-cli (R12), not on this pull request. The user decides for each whether it is ported to onctl's tui or dropped:

- Boxes side: a `:urls` view and an expose key, a `:backups` view, a keep key, a task-log key, and RUN, PROJECT and PR columns in the box list.
- Agent side: a `:prs` view, a `:harnesses` view with a harness picker before a run starts, and a backlog run history with shell, log, pause, resume and kill.
- `:backlog`: priority and ordering keys, the slot limit, and the current run's log and shell.
- `:repos`: a key to open a repository's pull requests, and whether `r` starts an unattended task as in boxctl or an interactive session as in onctl today.
- One-key switches between views.

### Sources / Research

- `docs/plans/control-plane.md`: decision 2 and step 5, which this plan replaces; decision 8, which stays and which KTD1 follows.
- `docs/plans/boxes-provider.md`: an earlier proposal to retire boxctl, reversed at the time, and the plugin's removal from onctl (#1187).
- `docs/plans/shared-tui.md`: the plan to share one tui package between both CLIs.
- `cmd/login.go`: onctl's login is token paste only; `pkg/boxesapi/login.go` holds the browser-login client.
- `pkg/run/cli.go`: the names that differ per CLI and the box-side names shared by both.
- `cmd/backlog.go` `backlogLocal`: onctl's backlog is `~/.onctl/backlog.json`. `pkg/backlog/backlog.go` `Path()` returns `~/.boxctl/backlog.json` and has no caller in onctl.
- In `boxctl-io/boxctl-cli`, the code each unit ports from: `cmd/exec.go`, `cmd/cp.go`, `cmd/expose.go`, `cmd/runs.go`, `cmd/login.go`, `cmd/loginbrowser.go`, `cmd/claudegoal.go`, `cmd/claudepr.go`, `cmd/claudemodel.go`, `cmd/claudeharness.go`, `cmd/harnessremote.go`, `cmd/harnesses.go`, `cmd/claudelogfmt.go`, `cmd/output.go`, and their `_test.go` files.
- Commit `adff60b` in onctl removed the plugin; `adff60b^` holds its last files.

---

## Planning Contract

### Key Technical Decisions

- KTD1. **Port, don't redesign.** Each command is moved from boxctl-cli with its tests and changed only where onctl differs: provider selection, flag names, `~/.onctl` paths and `ONCTL_*` variables. Logic that is not flag parsing or printing goes into `pkg/`, per decision 8 of `docs/plans/control-plane.md`. Covers R1 to R7.
- KTD2. **Service-only commands check the provider themselves.** A command that needs the boxes service calls one helper that returns an error wrapping `box.ErrUnsupported` in the form `(*box.Client).unsupported` already uses, plus a `-p boxes` hint. No optional interface and no capability-matrix cell is added, because that would pull in `pkg/cloud/matrix.go`, its tests and the pinned docs for commands only one provider has. Covers R8.
- KTD3. **`-p boxes` is required where the service is needed.** New top-level commands go through `useSavedProvider` like every other command; only `onctl claude` and its subcommands, `onctl backlog dispatch` and the new `onctl runs` default to boxes, because the runs they start and list live on the service (Key Decision "Provider defaults do not change", R8).
- KTD4. **`cp` uses the system ssh stack.** It runs `scp` with the arguments of the `run.SSH` that `openBox` returns, as boxctl does, so it works on every provider `onctl claude` works on. The Go sftp stack behind `onctl ssh --upload/--download` has no recursive download, and the two stacks are not merged here.
- KTD5. **`onctl runs` joins the backlog with the boxes.** Rows come from the backlog's recorded runs and from the service's box list (`newClient().List`, as `onctl backlog dispatch` reads it) for boxes that no backlog item owns, with boxctl's columns. `runsSource()` is not used: its `run.Run` has no labels, creation time or ended runs, so it cannot give a run's kind or age. Covers R4.
- KTD6. **Harnesses live in a new `pkg/harness`.** It resolves a harness (a directory, a local name, or `name[@ref]` from the harness repository), caches fetched ones, lists them, and returns the function `run.Options.Configure` expects. Local harnesses are in `~/.onctl/harness`, the cache in `~/.onctl/harness-cache`. The harness repository default stays `boxctl-io/harnesses`.
- KTD7. **Settings come from flags, then `ONCTL_*`, then `onctl.yaml`.** For a run's model and effort a harness's `model.json` sits between the flag and the variable, as the precedence list under High-Level Technical Design gives it. `ONCTL_CLAUDE_MODEL`, `ONCTL_CLAUDE_EFFORT`, `ONCTL_HARNESS_REPO` and `ONCTL_EXPOSE_PASSWORD` replace boxctl's variables, and `claude.model`, `claude.effort` and `claude.harnessRepo` replace `~/.boxctl/config.json`. The same keys are added, commented, to `internal/files/init/onctl.yaml`.
- KTD8. **The plugin is restored from `adff60b^` in its `"source": "./claude-plugin"` form.** That form installed; the later `plugin-stable` form did not, because only a release created the branch. The helper keeps its own exec mode (create, ssh, destroy) and does not call `onctl exec`, so a plugin taken from main never needs a command the installed binary lacks. Covers R9.
- KTD9. **boxctl's backlog is imported, not merged by hand.** `onctl backlog import` gains a flag naming another backlog file. Each open item is copied whole under a new ID (state, branch, pull request, runs and budget), the way `(*Issues).Import` in `pkg/backlog/issues.go` copies with `cloneItem`, so an item whose run is going or whose pull request is being watched carries on instead of starting again. An item already imported is recognised and skipped. Covers R14.
- KTD10. **`-o json` gets one shared helper.** boxctl's `cmd/output.go` moves across because four new commands need the flag. boxctl's `ui.go` does not: progress and notes use `fmt.Fprintln(os.Stderr, ...)` and `internal/ui`'s spinner, as onctl's commands do today.

### High-Level Technical Design

Where each ported piece lands:

```mermaid
flowchart TB
  subgraph cmd["cmd: flags and printing"]
    exec["exec"]
    expose["expose / unexpose"]
    cp["cp"]
    runs["runs"]
    login["login"]
    claude["claude: --task --pr --issue --harness --model --effort, -R repeated"]
    csub["claude status / logs / evidence"]
    hls["harness ls"]
    bl["backlog import --from, backlog add --harness"]
  end
  subgraph pkg["pkg: behaviour"]
    api["pkg/boxesapi (exists)"]
    run["pkg/run (exists): Session, Task, labels"]
    harness["pkg/harness (new)"]
    backlog["pkg/backlog (exists)"]
  end
  exec --> api
  expose --> api
  login --> api
  cp --> run
  csub --> run
  csub --> api
  claude --> run
  claude --> harness
  hls --> harness
  runs --> backlog
  runs --> run
  bl --> backlog
  bl --> harness
```

Order of precedence for the model and effort of a run, highest first: the flag, a `--model` passed after `--`, the harness's `model.json`, the `ONCTL_*` variable, `onctl.yaml`, then the user's own Claude settings.

### Assumptions

- boxctl's tests port with their code and pass against onctl's packages, since boxctl-cli already builds against onctl v0.1.40.
- The restored plugin helper still works with today's onctl: every flag it uses exists (`ls -o json`, `resume -k`, `create -n -k`, `ssh -k`, `ssh-proxy`, `destroy --force`, `claude --project --handoff --detach`).
- Checks against the live service (a real box, a real public URL, a real browser approval) are run by the user after merge. This plan's verification uses fakes.

### Risks

- **Size.** The harness, model and task work is about 2,100 lines plus tests in boxctl, merged into a `claude` command with a different shape. U6 to U8 are ordered so each leaves `onctl claude` working.
- **Provider wiring.** `PersistentPreRunE` builds the provider for every command not on its skip list and exits when there is no boxes login. `harness ls` reads only local files and one public repository, so it must be exempted the way backlog commands are (`isBacklogCommand`); the skip list matches leaf names, and `ls` cannot be added to it.
- **Builds for other targets.** CI cross-compiles for windows and darwin and builds the whole CLI for `GOOS=js`. The login callback listener and the `scp` call must compile there.
- **Shuffled, race-checked tests.** Flag variables are package-level, so every test restores what it sets, and viper keys are reset to `nil`, never to their old value.

---

## Implementation Units

| Unit | Title | Key files | Depends on |
|---|---|---|---|
| U1 | Shared helpers: `-o json` and the service-only check | `cmd/output.go`, `cmd/claudevm.go` | none |
| U2 | `onctl exec` | `cmd/exec.go` | U1 |
| U3 | `onctl expose`, `expose ls`, `unexpose` | `cmd/expose.go` | U1 |
| U4 | `onctl cp` | `cmd/cp.go` | none |
| U5 | Browser login | `cmd/login.go`, `cmd/loginbrowser.go` | none |
| U6 | `claude`: several repos, `--task`, `--issue`, `--pr` | `cmd/clauderepo.go`, `cmd/claudetask.go`, `pkg/run` | none |
| U7 | Harnesses | `pkg/harness`, `cmd/harness.go`, `cmd/backlog.go` | U6 |
| U8 | Model and effort | `pkg/run/model.go`, `cmd/claude.go` | U7 |
| U9 | `claude status`, `logs`, `evidence` | `cmd/claudestatus.go`, `cmd/claudelogs.go`, `cmd/claudeevidence.go` | U1, U6 |
| U10 | `onctl runs` | `cmd/runs.go` | U1 |
| U11 | The Claude Code plugin | `.claude-plugin/`, `claude-plugin/` | none |
| U12 | Names and the backlog import | `pkg/backlog`, `pkg/boxesapi/client.go`, `cmd/backlog.go` | none |
| U13 | Documentation and plans | `README.md`, `docs/docs/`, `docs/plans/` | U2 to U12 |

### U1. Shared helpers: `-o json` and the service-only check

- **Goal:** Give the new commands one way to print JSON and one way to refuse a provider that is not the boxes service.
- **Requirements:** R8, AE2; KTD2, KTD10.
- **Dependencies:** none.
- **Files:** `cmd/output.go` (new), `cmd/output_test.go` (new), `cmd/claudevm.go`, `cmd/claudevm_test.go`.
- **Approach:**
  1. Move boxctl's `addOutputFlag`, `wantJSON` and `printJSON` into `cmd/output.go`. Existing commands with their own `-o` variable are left alone.
  2. Next to `onBoxes()` in `cmd/claudevm.go`, add a helper that returns the boxes client, or an error naming the current provider and what it cannot do, wrapping `box.ErrUnsupported` and ending with a `-p boxes` hint.
- **Patterns to follow:** `(*box.Client).unsupported` in `pkg/box/capabilities.go`; `newClient()` in `cmd/claude.go`.
- **Test scenarios:**
  - Covers AE2. With provider `hetzner`, the helper returns an error for which `errors.Is(err, box.ErrUnsupported)` holds and whose text contains `hetzner` and `-p boxes`.
  - With a `cloud.ProviderBoxes` set through `withProvider`, the helper returns that provider's client and no error.
  - `printJSON` of a nil slice prints `[]`, not `null`.
- **Verification:** The helper is the only place the new commands decide whether the provider is the service.

### U2. `onctl exec`

- **Goal:** Run one command in a fresh box that is destroyed afterwards, and print the result as JSON.
- **Requirements:** R1, R8; KTD1, KTD3.
- **Dependencies:** U1.
- **Files:** `cmd/exec.go` (new), `cmd/exec_test.go` (new).
- **Approach:** Port `cmd/exec.go` from boxctl-cli: validate the timeout before any box exists, create a box named `agent-exec-<8 hex>`, wait for it, run the command through the service's exec call, and destroy the box whatever happened. Flags `-i/--image`, `-s/--size` and `-T/--timeout` keep boxctl's meaning. Standard output is exactly one JSON object; progress goes to standard error. The process exits with the command's exit code, or 1 on a transport error or timeout. boxctl had no test for this command, so the scenarios below are new.
- **Patterns to follow:** `cmd/ssh.go` for passing an exit code through; `pkg/boxesapi/execwhenup_test.go` for a fake server.
- **Test scenarios:**
  - Against a fake server, a command that prints `hi` and exits 0 yields JSON with `stdout` `hi` and `exit_code` 0, and the fake saw create, exec and destroy in that order.
  - A command that exits 3 yields `exit_code` 3, and the box is still destroyed.
  - A timeout of 6 minutes is refused before the fake sees any request.
  - When the exec call fails, the box is destroyed and the JSON carries `error`.
  - With provider `hetzner`, the command returns the U1 error and sends nothing.
- **Verification:** No box is left behind on any path the tests cover.

### U3. `onctl expose`, `expose ls`, `unexpose`

- **Goal:** Publish, list and remove a box's public URLs from the terminal.
- **Requirements:** R3, R8, AE2; KTD1, KTD3, KTD7.
- **Dependencies:** U1.
- **Files:** `cmd/expose.go` (new), `cmd/expose_test.go` (new), `pkg/boxesapi/client.go` (only if the docs link default needs the onctl page).
- **Approach:** Port `cmd/expose.go` and its tests from boxctl-cli. `expose <name> [port]` lists with one argument and publishes with two, then waits up to 30 seconds while the URL is pending unless `--no-wait`. Basic-auth flags and the password order are kept: first line of standard input with `--basic-auth-password-stdin`, then `ONCTL_EXPOSE_PASSWORD`, then a hidden confirmed prompt. `unexpose <name> <port|all>` removes one or all. `-o json` on `expose` and `expose ls`.
- **Patterns to follow:** boxctl's `cmd/expose_test.go` (13 tests); `readBoxesToken` in `cmd/login.go` for a hidden prompt.
- **Test scenarios:**
  - Covers AE2. With provider `hetzner`, `expose web 8080` returns the U1 error and sends nothing.
  - Publishing port 8080 prints one line `URL -> name:8080` on standard output and the status note on standard error.
  - `--basic-auth-user u` with a piped password sends both; `--no-basic-auth` sends an empty user; neither flag sends no credentials field.
  - The password is taken from standard input before `ONCTL_EXPOSE_PASSWORD`, and `BOXCTL_EXPOSE_PASSWORD` is ignored.
  - `expose ls` shows an AUTH column only when at least one URL is protected.
  - `unexpose web all` removes every port the list returned.
  - A port of `0` or `abc` is refused before any request.
  - A 404 from the server reads as the service not offering public URLs.
- **Verification:** boxctl's ported tests pass with only names changed.

### U4. `onctl cp`

- **Goal:** Copy files and directories between this machine and a box in either direction.
- **Requirements:** R2; KTD1, KTD4.
- **Dependencies:** none.
- **Files:** `cmd/cp.go` (new), `cmd/cp_test.go` (new), `cmd/cp_sshd_test.go` (new).
- **Approach:** Port the `cp` half of boxctl's `cmd/cp.go`: argument parsing, the directory-needs-`-r` checks, and the `scp` invocation built from the box's ssh arguments. The box connection comes from `openBox(ctx, name)`, so the command is not limited to the boxes service. The evidence half of that file, with its tar extraction, is ported in U9 and shares no code with `cp`.
- **Patterns to follow:** `openBox` in `cmd/claudevm.go`; `cmd/claudegit.go` for a command built on `run.SSH`.
- **Test scenarios:**
  - `web:/etc/hosts ./hosts` parses as box to local; `./a web:/tmp/a` as local to box; `./a ./b` and `x:/a y:/b` are refused.
  - A path with a `/` before its first `:` is local; `C:\x` is local.
  - Copying a local directory without `-r` is refused with a message naming `-r`.
  - The `scp` arguments carry the box's ssh options, `-r` when asked, and `-q` when standard output is not a terminal.
  - Through a real `sshd` started by the test, a file goes up and comes back with the same bytes; the test skips where `sshd` is missing.
- **Verification:** The command builds for windows and for `GOOS=js`.

### U5. Browser login

- **Goal:** `onctl login` approves in the browser and still takes a pasted token.
- **Requirements:** R7, AE1; KTD1.
- **Dependencies:** none.
- **Files:** `cmd/login.go`, `cmd/loginbrowser.go` (new), `cmd/login_test.go` (new), `cmd/loginbrowser_test.go` (new).
- **Approach:**
  1. Port boxctl's `cmd/loginbrowser.go` and its tests: a loopback callback with a state nonce, the start and poll calls already in `pkg/boxesapi/login.go`, and the poll-only path.
  2. In `cmd/login.go`, take a pasted token when `--paste` is given or standard input is not a terminal; otherwise run the browser login; on `boxesapi.ErrNoBrowserLogin` fall back to the paste prompt. Add `--no-browser` and `--paste`.
  3. Always print the approval link, because `openbrowser` in `cmd/common.go` cannot report that nothing opened.
  4. Keep the validate-then-`SaveCredentials` step and the `cli: <hostname>` label.
- **Patterns to follow:** the existing paste path in `cmd/login.go`; boxctl's `cmd/loginbrowser_test.go` (fake server, substituted opener).
- **Test scenarios:**
  - Covers AE1. With `--no-browser`, the link and code are printed, nothing is opened, and an approval on the fake server ends the login with the token saved under a temp `HOME`.
  - With a callback, a request carrying the right state ends the wait early; one with a wrong state is refused and the wait continues.
  - A denied login and an expired login each end with an error naming which happened, and save nothing.
  - Cancelling the context ends the wait and saves nothing.
  - A server without the login routes falls back to the paste prompt.
  - A token piped on standard input is used without any browser step.
  - A token the service rejects is not saved.
- **Verification:** The token never appears in the callback URL or in printed output.

### U6. `claude`: several repos, `--task`, `--issue`, `--pr`

- **Goal:** Start a Claude run on one or more repositories, attended or unattended, from a task, an issue or a pull request.
- **Requirements:** R5; KTD1.
- **Dependencies:** none.
- **Files:** `cmd/clauderepo.go`, `cmd/claudetask.go` (new), `cmd/claudepr.go` (new), `cmd/claude.go`, `cmd/runs.go`, `pkg/run/labels.go`, `cmd/clauderepo_test.go`, `cmd/claudetask_test.go` (new), `cmd/claudepr_test.go` (new).
- **Approach:**
  1. Make `--repo/-R` repeatable and comma-separated, feeding `run.Options.Repos`, which already clones several side by side. Update the readers of the old single value: `projectHasGoMod`, `repoAttachHint`, `runClaude` and `runStartArgs`.
  2. Port `--task` from boxctl's `cmd/claudegoal.go`: the three-word check, `run.TaskPrompt`, `Session.StartTask`, and the Box, Branch, Logs and Status lines printed at the end. It needs a saved Claude token, as boxctl's does. The Status line is printed only on the boxes provider, where `claude status` works.
  3. Port `--issue N`: one repository only, a task text that tells Claude to read the issue.
  4. Port `--pr N` from boxctl's `cmd/claudepr.go`: look the pull request up, refuse a fork, work on its branch with `BranchExists`, and use `run.FollowUpPrompt`.
  5. Add label constants for the issue next to the existing ones in `pkg/run/labels.go`, with boxctl's `boxctl.*` names.
  6. Keep onctl's box naming and its image choice. An unattended run (`--task`, `--issue`, `--pr`) cannot use the `forward` default, which lends the token only while attached: it runs as `--github store`, and an explicit `--github forward` with one of these flags is refused. The stored token comes from onctl's existing `githubToken` in `cmd/claudegithub.go` (`ONCTL_GITHUB_TOKEN`, else the prompt for a fine-grained token). Do not port boxctl's `readGitHubToken`, which falls back to `gh auth token`: that token usually reaches every repository and would sit on a box where Claude runs unattended and reads issue text anyone can write.
- **Execution note:** `cmd/backlog.go` `launchBacklogRun` with `backlog.StartOptions` is the working example of an unattended start in onctl; follow it before reading boxctl's version.
- **Patterns to follow:** `runRepo` in `cmd/clauderepo.go`; `pkg/backlog/launch.go`.
- **Test scenarios:**
  - `-R a/b -R c/d` and `-R a/b,c/d` both give two repositories; `-R a/b` behaves as today.
  - `--task "fix it"` is refused for being under three words; `--task "fix the login bug"` starts an unattended run and prints the box and how to follow it.
  - `--task` without a saved Claude token is refused with a message naming `onctl claude login`.
  - `--task` with no `ONCTL_GITHUB_TOKEN` and no terminal is refused before any box is created, with a message naming `ONCTL_GITHUB_TOKEN`; `--task --github forward` is refused.
  - `--issue 12` with two repositories is refused; with one, the task text names issue 12.
  - `--pr 7` sets the branch to the pull request's and marks it as existing; a pull request from a fork is refused.
  - `--pr` or `--issue` together with `--workspace`, `--own-box`, `--handoff` or `--project` is refused, as `--repo` already is.
  - Without any of the new flags, `runClaude` builds the same options as before.
- **Verification:** `README.md`'s existing claim that `onctl claude` takes `--task` becomes true.

### U7. Harnesses

- **Goal:** A run can be given a harness, onctl can list harnesses, and backlog runs get theirs.
- **Requirements:** R5; KTD6, KTD7.
- **Dependencies:** U6.
- **Files:** `pkg/harness/harness.go` (new), `pkg/harness/remote.go` (new), `pkg/harness/harness_test.go` (new), `pkg/harness/remote_test.go` (new), `cmd/harness.go` (new), `cmd/harness_test.go` (new), `cmd/claude.go`, `cmd/backlog.go`, `cmd/root.go`, `internal/files/init/onctl.yaml`.
- **Approach:**
  1. Move boxctl's `cmd/claudeharness.go` and `cmd/harnessremote.go` into `pkg/harness`: resolving, the default pick, fetching by commit with the 20 MiB cap, the cache, and applying a harness to a box through `run.StreamTar`, `run.AddFiles` and `run.ConfigFilesIn`. The package prints nothing and takes its directories and repository setting as arguments.
  2. `--harness` on `onctl claude` sets `run.Options.Configure` from the package. Defaults follow boxctl: `~/.onctl/harness/default` when present, otherwise nothing for an attended run and `pr-only` for `--task` and `--issue`; `none` disables.
  3. `onctl harness ls` ports the listing from boxctl's `cmd/harnesses.go` without its tui view: yours first, then the repository's that yours do not shadow, with `-o json`.
  4. Exempt `harness` commands from provider setup in `PersistentPreRunE`, the way `isBacklogCommand` exempts backlog commands. That exemption returns before `initState()` reads `onctl.yaml`, so the command loads the config file itself (a missing file is not an error) before reading the repository setting.
  5. In `launchBacklogRun`, apply the item's harness with the unattended default, and add `--harness` to `onctl backlog add`. Today the stored `Item.Harness` is ignored, so dispatched runs get no `pr-only` rules.
  6. Read the repository setting per KTD7 and add the commented keys to the init template.
- **Patterns to follow:** `isBacklogCommand` in `cmd/root.go`; `pkg/forge` for token lookup when resolving a commit.
- **Test scenarios:**
  - A directory path resolves to itself; `name` resolves to `<dir>/name`; `name@v1` is fetched from the fake repository; an unknown name is an error naming where it looked.
  - With no flag: a `default` directory is picked when present; otherwise an attended run gets none and an unattended run gets `pr-only`.
  - `none` gives no harness even for an unattended run.
  - A harness that carries only `model.json` gets `pr-only` rules added on an unattended run.
  - A fetched harness is cached by commit, and a second resolve makes no download request.
  - A tarball over 20 MiB is refused.
  - Applying a harness puts `CLAUDE.md` and `managed-settings.json` under `/etc/claude-code` and `agents`, `skills` and `commands` under `~/.claude`, and does not copy `model.json`.
  - `harness ls` lists a local harness as yours and marks `default`; with the repository unreachable and a local harness present it still lists, with a warning.
  - `harness ls` runs with no provider configured and no boxes login, and with `claude.harnessRepo` set in a temporary `onctl.yaml` it queries that repository.
  - A backlog item with harness `none` launches with no harness; one with no harness set launches with `pr-only`.
- **Verification:** A run dispatched by `onctl backlog dispatch` is configured the way one dispatched by boxctl was.

### U8. Model and effort

- **Goal:** A run's model and effort can be chosen per run, per harness, by environment or in `onctl.yaml`.
- **Requirements:** R5; KTD7.
- **Dependencies:** U7.
- **Files:** `pkg/run/model.go` (new), `pkg/run/model_test.go` (new), `pkg/run/labels.go`, `cmd/claude.go`, `cmd/claudemodel.go` (new), `cmd/claudemodel_test.go` (new), `cmd/backlog.go`, `internal/files/init/onctl.yaml`.
- **Approach:** Port boxctl's `cmd/claudemodel.go`. The resolution, with the precedence stated under High-Level Technical Design, goes into `pkg/run` as a pure function over its sources; cmd reads the flags, variables and viper keys and announces the choice. The chosen values reach Claude through `run.Options.NewSession` for an attended run and the task's arguments for an unattended one, and the box is labelled with boxctl's `boxctl.model` and `boxctl.effort` names. Efforts are `low`, `medium`, `high`, `xhigh` and `max`. `launchBacklogRun` uses the same resolution, with the item's model as the flag value.
- **Patterns to follow:** boxctl's `cmd/claudemodel_test.go`; `withViper` in `cmd/root_provider_test.go`.
- **Test scenarios:**
  - `--model opus` wins over a harness `model.json`, `ONCTL_CLAUDE_MODEL` and `claude.model`.
  - `-- --model opus` after the separator counts as the flag, and the model is not passed twice.
  - With no flag, the harness's model wins over the variable, and the variable over `onctl.yaml`.
  - With no source at all, no `--model` argument is passed.
  - `--effort extreme` is refused with the list of valid efforts.
  - `BOXCTL_CLAUDE_MODEL` is ignored.
  - A new box is created with the model and effort labels; a run that sets neither adds no such label.
- **Verification:** The init template documents the three keys.

### U9. `claude status`, `logs`, `evidence`

- **Goal:** Follow an unattended run from the terminal and collect what it produced.
- **Requirements:** R6, R8; KTD1, KTD2.
- **Dependencies:** U1, U6.
- **Files:** `cmd/claudestatus.go` (new), `cmd/claudelogs.go` (new), `cmd/claudelogfmt.go` (new), `cmd/claudeevidence.go` (new), and a `_test.go` beside each.
- **Approach:**
  1. `claude status <box> [--wait]` reads the run status the service stores, through `run.ParseReportedStatus`, so it works on a paused box. It uses U1's check. `--wait` polls every 5 seconds and exits 0 for done and 1 for failed.
  2. `claude logs <box> [-f] [--raw]` streams the newest task's status and log over `openBox`'s ssh, through boxctl's log formatter unless `--raw`. It works on any provider.
  3. `claude evidence <box> [dir]` ports the evidence half of boxctl's `cmd/cp.go`: a tar stream of `/root/evidence`, unpacked beside the destination and renamed, with links and devices skipped and escaping paths refused. The marker file is named `.onctl-evidence`.
- **Patterns to follow:** `cmd/claudels.go` for a `claude` subcommand; `fakeRunBox` in `cmd/runs_test.go` for a fake box over ssh.
- **Test scenarios:**
  - `status` on a box whose stored status says done prints done and returns no error; one that says failed returns an error carrying the run's error text.
  - `status` on a box with no run label says the box is not running a task.
  - `status --wait` returns once the fake server's status changes from running to done.
  - `status` with provider `hetzner` returns the U1 error.
  - The logs script without `-f` prints the status and the last 200 log lines; with `-f` it stops once the status is no longer running.
  - The formatter turns an assistant text line, a tool use and a tool result into one line each; `--raw` passes lines through unchanged.
  - Evidence unpacks regular files and directories; a symlink is skipped and reported; an entry whose path leaves the destination is an error and nothing is left behind.
  - A named destination that is non-empty and has no marker file is refused.
- **Verification:** The lines `--task` prints in U6 name commands that exist.

### U10. `onctl runs`

- **Goal:** List every run, going and ended, without opening the tui.
- **Requirements:** R4; KTD5.
- **Dependencies:** U1.
- **Files:** `cmd/runs.go`, `cmd/runs_test.go`.
- **Approach:** Add the cobra command to `cmd/runs.go`, which today holds only the tui's helpers. Port boxctl's `allRuns`, `backlogRuns`, `runState` and `runKind`: one row per run recorded on a backlog item, plus one row per box in `newClient().List` that no backlog item owns, with kind from the box's run label, age from its creation time and state from its stored run status. The same list, as `[]boxesapi.VM`, feeds `backlog.BoxesOf` for the state of going backlog runs. Going runs sort first, then newest first. Columns are ITEM, REPO, KIND, BOX, STATE and AGE, with `-o json`. A failure to list boxes is a warning, and backlog rows then show `?` for a going run's state.
- **Patterns to follow:** `stubBacklogHere` in `cmd/backlog_test.go`; a fake boxes server set through `withProvider`.
- **Test scenarios:**
  - A backlog item with one ended and one going run yields two rows, the going one first.
  - A box labelled as an unattended task run that no backlog item owns appears with kind `code` and a non-empty age; an attended one appears as `interactive`.
  - With a saved provider other than boxes and no `-p`, going backlog runs are still looked up on the service.
  - A going backlog run whose box is not listed shows `gone`; when listing boxes fails it shows `?` and a warning is printed.
  - An ended run still appears after its box is destroyed.
  - `-o json` prints `item`, `repo`, `kind`, `box`, `state`, `started`, `ended` and `error` per row, and `[]` when there are none.
- **Verification:** The tui's `:runs` view is unchanged.

### U11. The Claude Code plugin

- **Goal:** The plugin installs from `cdalar/onctl` and routes Bash to a box with only `onctl` on the machine.
- **Requirements:** R9, R13, AE5; KTD8.
- **Dependencies:** none.
- **Files:** `.claude-plugin/marketplace.json` (new), `claude-plugin/.claude-plugin/plugin.json` (new), `claude-plugin/README.md` (new), `claude-plugin/bin/onctl-claude` (new), `claude-plugin/commands/on.md`, `off.md`, `status.md`, `handoff.md` (new), `claude-plugin/hooks/hooks.json`, `route-bash`, `session-start`, `session-end` (new), `claude-plugin/skills/onctl-remote-bash/SKILL.md` (new).
- **Approach:**
  1. Restore the files from `adff60b^`, with `marketplace.json` in the `"source": "./claude-plugin"` form of commit `342b055`. Do not restore `plugin-release.yml`.
  2. Remove what refers to the boxctl CLI: the fallback to `~/.boxctl/claude/id_ed25519` and the `boxctl ` pattern in `route-bash`'s stay-local list.
  3. Replace the `go install ...@main` install hint with the installer command the docs give.
- **Execution note:** This is bash and packaging; prove it by running the helper's `status` and argument handling against a fake `onctl` on `PATH`, not by unit tests.
- **Test scenarios:**
  - Covers AE5. With a fake `onctl` first on `PATH` that records its arguments, `onctl-claude on` calls `create -p boxes -n <box> -k <key>.pub`, and no call names `boxctl`.
  - `route-bash` leaves a command starting with `onctl ` local and routes `ls` to the box.
  - `grep -r boxctl claude-plugin` finds only the service's own names: `boxctl.io` addresses and box-side paths.
  - `marketplace.json` and `plugin.json` parse as JSON and name the plugin `onctl`.
- **Verification:** `claude plugin marketplace add` pointed at the working tree installs `onctl@onctl`. If the CLI is not available in the sandbox, say so in the hand-off and leave it to the user.

### U12. Names and the backlog import

- **Goal:** onctl's messages and defaults say onctl, and boxctl's open backlog items can be carried in.
- **Requirements:** R13, R14, AE4; KTD9.
- **Dependencies:** none.
- **Files:** `pkg/backlog/backlog.go`, `pkg/backlog/backlog_test.go`, `pkg/boxesapi/client.go`, `pkg/boxesapi/onctl_client_test.go`, `cmd/login.go`, `cmd/backlog.go`, `cmd/backlog_test.go`.
- **Approach:**
  1. In `pkg/backlog`, reword the messages that reach users from "boxctl" to "onctl": the newer-version error, the lock message and the package comment. Keep `Path()`, which returns `~/.boxctl/backlog.json`: onctl does not call it, but boxctl-cli does, and that repository takes onctl updates automatically until it is archived. Its removal follows the archive.
  2. Make the onctl names the defaults of `boxesapi.Commands` and drop the override in `cmd/login.go`'s `init`.
  3. Add `--from <file>` to `onctl backlog import`. It reads another backlog file and copies each open item whole under a new ID per KTD9, keeping its state, branch, pull request and runs along with repository, task, priority, model and harness. Finished and cancelled items are not carried. An item is recognised as already imported by repository and task text.
- **Execution note:** Do not run the import against the real `~/.boxctl/backlog.json` on this machine; with an issue-backed backlog it opens real GitHub issues. That step is the user's, run with boxctl's board and dispatcher closed.
- **Test scenarios:**
  - Covers AE4. Importing a file with two open items and one done item into an empty backlog lists two items; importing the same file again still lists two.
  - Imported items get IDs that do not clash with an existing item 1 in the target.
  - An item's priority, model and harness survive the import.
  - An `active` item with pull request 7 and one run is imported as `active` with that pull request and run, and a dispatch pass starts no new run for it.
  - `--from` naming a missing file is an error that names the path; a file written by a newer format is refused with the existing newer-version error.
  - Without `--from`, `backlog import` behaves as before.
  - The message for a 401 from the service names `onctl login` with no override in place.
- **Verification:** `grep -rn '\.boxctl' cmd pkg internal --include='*.go'` finds only box-side paths, `backlog.Path()`, tests of boxctl coexistence, and comments about the box.

### U13. Documentation and plans

- **Goal:** The docs describe hosted use with onctl alone, and the older plans record the change.
- **Requirements:** R15 (onctl's half), R16.
- **Dependencies:** U2 to U12.
- **Files:** `README.md`, `docs/docs/boxes.md` (new), `docs/docs/claude.md`, `docs/docs/getting-started.md`, `docs/docs/index.md`, `docs/docs/tui.md`, `docs/plans/control-plane.md`, `docs/plans/shared-tui.md`, `docs/plans/boxes-provider.md`.
- **Approach:**
  1. Add `docs/docs/boxes.md` for hosted use: login, `exec`, `cp`, `expose`, `runs` and the plugin's install steps.
  2. Document the new `claude` flags, harnesses, model and effort, and `status`, `logs` and `evidence` in `docs/docs/claude.md`.
  3. Remove sentences that send the reader to the boxctl CLI in `README.md` and the docs pages, and add the new commands to `README.md`'s command list.
  4. In `docs/plans/control-plane.md`, rewrite decision 2 and step 5 to say there is no boxctl CLI and point to this plan. Mark `docs/plans/shared-tui.md` as superseded at its top, and correct the header of `docs/plans/boxes-provider.md`.
- **Test expectation:** none -- documentation only. `TestCapabilitiesDocsMatchTheMatrix` must still pass, so the capabilities block in `README.md` and `docs/docs/capabilities.md` is not touched.
- **Verification:** The Docusaurus build passes with no broken link.

---

## Verification Contract

| Gate | Command | Applies to |
|---|---|---|
| Format | `gofmt -s -l .` prints nothing | all Go changes |
| Modules | `go mod tidy` leaves no diff | all Go changes |
| Vet | `go vet ./...` | all Go changes |
| Build | `go build ./...` | all Go changes |
| Cross-build | `GOOS=windows GOARCH=amd64 go build ./...` and `GOOS=darwin GOARCH=arm64 go build ./...` | U2 to U10 |
| Browser build | `web/wasm/build.sh` | U2 to U10 |
| Tests | `go test -count=1 -race -shuffle=on ./...` | all units |
| Lint | `golangci-lint run` | all Go changes |
| Contract tests | `go test -tags contract -count=1 -run TestContract ./pkg/cloud/` | unchanged, must stay green |
| Docs | `npm ci && npm run build` in `docs/` | U13 |
| Plugin | the U11 scenarios, run by hand with a fake `onctl` | U11 |

Not run by the implementer: anything against the live service or a real GitHub repository. After merge the user checks one `onctl exec`, one `onctl expose`, one browser login, and one `onctl claude --task` on a real box.

## Definition of Done

- R1 to R9, R13, R14, R16 and onctl's half of R15 are met, each by the unit that cites it.
- Every gate in the Verification Contract passes, with no test skipped other than the `sshd` test where `sshd` is missing.
- `onctl claude` with none of the new flags behaves as before.
- No code path onctl runs reads `~/.boxctl` on this machine or a `BOXCTL_*` variable. Tests that set one to prove it is ignored, and the kept `backlog.Path()`, are not exceptions to hunt down.
- Code tried and abandoned during the port is not in the diff.
- The pull request description lists what waits on a release: R10, R11, R12, the boxctl.io half of R15, the tui decisions under Outstanding Questions, and the live checks left to the user.
