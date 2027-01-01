# The tui, simplified: one Home, three tables, one set of keys

Status: decided 2026-12-15, nothing built yet. Builds on
[projects.md](projects.md) (projects, active project) and supersedes the
two-sided layout from [control-plane.md](control-plane.md) step 5.

The same decisions as a visual map, with the screens drawn as terminal
mock-ups: [tui-simplification.pdf](tui-simplification.pdf).

## What it should feel like

    onctl                       # Home: Repos, Board, VMs, and a small Settings tile
      Repos                     # GitHub repos, grouped by project; u makes a project active
      Board                     # tasks and the agent sessions working on them
      VMs                       # every machine on the provider; n creates one
      Settings                  # provider, agent, model, network, rules
    onctl agent --repo o/r      # what `onctl claude` is today

Today a table is three screens deep (split, side home, view), the same
key means different things on different tables (`r` is resume, retry
and run; `c` is create and "ask for changes"; `b`, `t`, `x` and `enter`
vary too), and the agent and LLM the tui uses can only be set through
environment variables read at start.

## Decided 2026-12-15

- No `onctl tui` command. Bare `onctl` opens Home.
- One Home, kept: no split, no two side homes, no `ctrl-t`.
- Three tables: **Repos** (projects become groups in it), **Board**
  (`:runs` and `:backlog` become one), **VMs**. `:images`, `:sizes` and
  the `:providers` table go.
- "Run" is gone from the tui's words: what an agent does on a box is a
  **session**.
- One set of keys, each with one meaning on every table (below).
- A plain VM never appears on the Board: Home → VMs → `n` is its whole
  path. The Board shows only tasks and agent sessions.
- Dispatching leaves onctl completely. It comes back later as a project
  of its own, working from the same issues. The Board never mentions it.
- `onctl claude` becomes **`onctl agent`**: it already runs Claude Code
  and OpenCode. `onctl claude` stays as a hidden alias for a while.
- A **Settings** screen holds provider, agent, model, network, offline
  agent binary and rules. "Provider", never "cloud": fc, ch and ac run on
  your own machine. `:provider` stays and opens the provider picker.

## 1. One way in, one Home

- `onctl tui` (`cmd/tui.go`'s `tuiCmd`) goes; `runBareRoot` is the only
  entry. `tuiStartAt` keeps two values: Home, and a provider's VMs after
  a switch.
- `cmd/tuihome.go`: `vmsApp`/`agentsApp`, the split (`topView`,
  `handleTopKey`, `goTop`, `atTop`, `topCursor`) and the per-side stacks
  (`m.stacks`, `enter(a)`) go. One `homeTiles` list: Repos, Board, VMs,
  and Settings drawn smaller under them.
- A tile shows its counts: the Board's "2 need you · 1 ready", VMs'
  running and paused, Repos' active project.
- `esc` on a table goes to Home; `esc` on Home does nothing (`q` quits).

## 2. One set of keys

Every screen: `↑↓ j k` move, `enter` open, `esc` back, `/` filter, `:`
go to a table, `?` help, `R` refresh, `q` quit.

Rows: a key does its meaning, or nothing.

| Key | Means | Repos | Board | VMs |
|---|---|---|---|---|
| `enter` | open | details | attach to a session, or open a task | shell (ssh), as `s` |
| `→ ←` | open / close | a project's group | | |
| `n` | new | task on it | task | VM (the create form) |
| `a` | agent | new or own box (asks): one repo, or a project's all | session on the task, or a new one | on the VM |
| `s` | shell | | | ssh |
| `u` | use | make the project active | | |
| `p` | pause / resume | | | toggle (asks before a pause) |
| `m` | merge | | a ready PR (asks) | |
| `r` | redo | | a session on the PR's branch, asking what to change | |
| `P` | push + PR | | your session | |
| `o` | open PR | | browser | |
| `y` | JSON | raw | raw | raw |
| `+` | add to project | a repo: asks which project, a run adds it (2026-12-17) | | |
| `ctrl-d` | delete | | close a task, or destroy a session's box (asks) | destroy (asks) |

`d` stays on VMs: describe (enter is the shell there, since 2026-12-15),
and is the Board's too since 2026-12-30: a task's details (enter is its agent).

Removed: `d` elsewhere (same as `enter`), `c` (`n`), VMs' `r` (`p` toggles), `t`
restart and `b` build (fc only; the CLI has them), `space` marks and
multi-destroy, `0`/`1`/`2` and the `0` toggles (`/` filters), shift+letter
sorts (fixed order: running first, newest first), backlog's `c`, `x`,
`l`, `t`, repos' and projects' `r`/`b`.

`:` commands: `:repos :board :vms :settings :provider [name] :help :q`.
Words after a table filter it (`:repos shop`). `:ssh`, `:claude`,
`:create`, `:agents`, `:home` and the views' aliases go.

`tableView.hotkeys` stays the source of the header and `?`; a test walks
every view and fails when a key's label differs from the table above, so
a later view can't give `r` a fourth meaning.

## 3. Repos, with projects as groups

Projects are found in the same `gh` listing `:repos` caches
(`projects.json` beside `repos.json`), and both tables already have the
same keys. `:projects` (`cmd/tuiprojects.go`) folds into `:repos`
(`cmd/tuirepos.go`):

- A project row heads its repos: name, repo count, its Board counts.
  `→`/`←` open and close it. Only the active project is open at start;
  repos in no project come last, newest push first.
- The `<name>-project` repo itself is the heading, not a row of its own.
- `/` matches inside closed groups and opens them.
- `d` on a project: its repos and which notes are out of date
  (`checkProjectNotes`, as today).
- Azure DevOps repos aren't in `gh`'s list: `project.yaml` places them,
  under their project only.
- Someone with no projects sees a flat list, as today.

The active project keeps one job: it narrows Repos and the Board. The
active repo (`~/.onctl/tui-repo`, `activeRepo`, `setActiveRepo`) goes:
`n` on a repo row names its repo, and `n` on the Board asks which of the
project's repos when it has several (`askProjectTask` already does).

## 4. The Board

`:runs` (`cmd/tuiruns.go`) and `:backlog` (`cmd/tuibacklog.go`) become
`:board`. onctl only reads: the groups come from the tasks (issues, via
`backlog.Local`), the session boxes (`cmd/runs.go` already joins the two,
with an ITEM column), and each PR's state and checks (`pkg/forge`).

    Board · shop
     NEEDS YOU   a session waiting for an answer, a PR with failing CI
     READY       a PR with CI passed
     WORKING     sessions running, yours (●, no task) and tasks'; "2 of 2 boxes"
     QUEUED      tasks no session has picked up

- `a` on a queued task starts an **interactive** session with the task
  as its first message: the agent's own screen, never `claude -p`. Check
  whether `onctl claude` takes a first message for an attached session
  today (`Agent.commandLine` has the prompt); add the flag if not.
- `enter` on a working row attaches (`attachRun`, herdr over ssh), as
  `:runs` does now; leaving herdr comes back.
- `m` merges when the PR's checks passed, at that head (`Merge`'s
  pinned-SHA rule stays). `r` starts a session on the PR's branch with
  what you typed (`FollowUpPrompt` without the dispatcher).
- A box onctl didn't make for an agent never shows (`runKind` is "").
- Home's Board tile and a project row's counts share one cached tally.

### Sessions on the command line

Today two commands list agent work, and neither matches the Board:

- `onctl runs` (`cmd/runs.go`): account-wide, the backlog's runs from
  its file (ended ones too, with ITEM and the follow-up kinds `ci_fix`,
  `conflict_fix`, `change`) plus every other box `onctl claude` made.
  It reads only the boxes service, so a session on a Hetzner VM or an fc
  microVM never shows.
- `onctl claude ls` (`cmd/claudels.go`): this directory's project only,
  its workspaces on the project's box (the checkout and each
  `--workspace` worktree, with branch and activity).

With dispatching gone (step 4), what is left of `runs` is the sessions
that exist now: the Board's WORKING list. So:

- **`onctl agent ls`** lists every live session, one row each: REPO,
  BOX, TASK (`#14`, or `-` for none), STATE, AGE; going first, then
  newest. It reads the current provider's boxes as well as the boxes
  service, through the same listing as the Board, so the two never
  disagree. `-o json` as `runs` has now.
- **`onctl agent ls --workspaces`** is today's `claude ls`, unchanged.
- **`onctl runs`** goes.
- Ended runs and how they ended (`done`, `failed`, `lost`, `killed`)
  are the dispatcher's record; its project lists them, not onctl.

## 5. Settings and `onctl agent`

### `onctl agent`

`claudeCmd` becomes `agentCmd` (`Use: "agent"`), with `claude` in a
hidden alias command so `onctl claude ...`, the onctl Claude Code plugin
and scripts keep working. Subcommands move with it: `ls`, `status`,
`logs`, `evidence`, `fetch`, `push`, `login`/`logout` (Claude's; an own
LLM server needs none). The `cmd/claude*.go` files are renamed only
where it doesn't make the diff unreadable; that can follow.

### Settings

One screen (a small Home tile, and `:settings`), `enter` changes a row:

| Row | Values | Today |
|---|---|---|
| Provider | fc, ch, ac, boxes, static, openshell, aws, hetzner, azure, gcp, ovh | `:provider`, `~/.onctl/tui-provider` |
| Agent | Claude Code, OpenCode | `--agent`, `ONCTL_AGENT` |
| Model | Anthropic login, or own LLM server: URL and model | `--llm-base-url`, `--llm-model`, `ONCTL_LLM_*` |
| API key | where it comes from; never written to the file | `ONCTL_LLM_API_KEY` |
| Network | direct, egress proxy | `--egress`, `ONCTL_EGRESS` |
| Agent binary | a path, for hosts without internet | `--agent-bin`, `ONCTL_AGENT_BIN` |
| Rules | none, pr-only, a harness name | `--harness`, `claude.harnessRepo` |

- Saved in an `agent:` section of onctl.yaml, and added to
  `internal/files/init/onctl.yaml`. Written with `yaml.Node` so the
  file's comments survive.
- Which onctl.yaml: the one onctl reads (`box.ConfigDir`: `./.onctl`
  before `~/.onctl`). Settings shows its path, so a project's own
  `.onctl` is visible.
- A flag beats an environment variable beats the file. Each row says
  where its value came from ("from ONCTL_AGENT"). `tuiAgentArgs` reads
  the resolved settings instead of only the environment.

### Provider picker

`enter` on the Provider row, or `:provider`, opens the provider list
(name, title and where it runs, from `providerPlaces`) over the current
screen. `:provider fc` switches without it. First start shows it before
Home.

- Precedence is unchanged: `-p`, then `ONCTL_CLOUD`, then the saved pick.
  The picker's last line says which one won.
- A switch restarts the tui on the new provider and saves it, as now.
- Providers this host can't run are greyed with the reason (fc and ch
  off Linux, ac off a Mac), instead of refused after the pick.
- A switch changes VMs and where `a` and `n` make boxes; Repos and the
  Board don't depend on the provider.

## 6. Dispatching leaves onctl

The dispatcher works tasks without anyone watching: a pass every 30s
starts sessions, follows them, re-runs CI, starts fix sessions, marks
tasks ready and deletes boxes. It only moves while a tui or
`onctl backlog dispatch` is open, needs its own credentials, runs only
on boxes, and making a project active quietly enrolled it. It becomes
its own project later, sharing only the issue (labels for state and
priority, a comment per session).

Out of onctl:

- `cmd/tuidispatch.go`, `startTUIDispatches`, `m.disps`/`m.disp`,
  `toggleDispatch`, `markMadeActive` and the dispatch-enrolment in
  `useProject`.
- `onctl backlog dispatch`, `limit` and `retry`; `change` becomes the
  Board's `r` (a session you drive).
- The GitHub token prompt the tui shows for dispatched sessions.

Stays: `pkg/backlog` (the store, `Decide`, `Pass`), so the separate
project starts from it; `onctl backlog add`, `ls`, `merge`, `cancel`,
`repos`, `ledger` and `import`.

Until the dispatcher exists, nothing works tasks unattended, fixes CI
on their PRs or cleans up after them. Anyone using
`onctl backlog dispatch` today loses that; the release notes say so.

## README and the words

README.md describes today's onctl, accurately: two sides and `ctrl-t`,
`:runs`, `onctl runs`, and "Concepts: tasks, runs, workspaces, boxes".
It changes with the code, never ahead of it: each step below rewrites
the README parts it makes untrue, in the same PR.

The words after the last step, for the Concepts section,
`docs/plans/shared-vocabulary.md` and `docs/media/concepts.svg`:

| Word | Means | Where you meet it |
|---|---|---|
| **Project** | A group of repos: a `<name>-project` repo with `project.yaml`, notes for agents and its tasks | Repos in the tui, `onctl project` |
| **Repo** | A repository the agent works in | Repos in the tui, `onctl agent --repo` |
| **Task** | Something to do, ending in one pull request: an issue | the Board, `onctl backlog add` |
| **Session** | An agent working on a box, which you can attach to | the Board, `onctl agent`, `onctl agent ls` |
| **Agent** | The program doing the work, Claude Code or OpenCode, and the model it talks to | Settings, `onctl agent` |
| **Box** | A VM, microVM or container on any provider | VMs in the tui, `onctl create`, `ls`, `destroy` |

- **Run** goes: a session is what you attach to. `onctl runs` goes in
  step 7; `onctl agent ls` lists the sessions (§4).
- **Workspace** leaves the Concepts: `--workspace` stays an
  `onctl agent` flag, described with it, not a word everyone needs; its
  list is `onctl agent ls --workspaces`.
- **Backlog** stays as the CLI's name for the tasks (`onctl backlog`);
  the tui calls the screen the Board.
- Follow-up runs (`ci_fix`, `conflict_fix`, `change`) and "a few at a
  time" leave with the dispatcher (step 4).

What each step rewrites in README.md:

| Step | README parts |
|---|---|
| 1 `onctl agent` | the `onctl claude` feature bullet; `claude` in the command list; the Agent row |
| 2 One Home | the tui paragraph and its example (`onctl tui`, two sides, `ctrl-t`, `:images`, `:sizes`) |
| 3 Keys | the keys in the tui paragraph |
| 4 Dispatching out | the Backlog row, the follow-up sentence under the table, `backlog`'s line in the command list |
| 5 Repos | the tui paragraph's `:repos` and projects |
| 6 Settings | `--agent`/`--llm-base-url` in the agent bullet point to Settings too |
| 7 Board | the Concepts section and its figure, as above; `runs` leaves the command list |

## Order

Each step is one PR off `main`, with README.md (as above),
`docs/docs/tui.md` and the other docs it touches in the same PR. The wasm build (`cmd/browser_js.go`,
`browserrepos_js.go`) keeps building at every step.

1. **`onctl agent`.** Rename, hidden `claude` alias, docs
   (`claude.md` → `agent.md`, README, getting-started, index, boxes).
   No tui change beyond the `a` label.
2. **One Home.** Remove `onctl tui`, the split, side homes and `ctrl-t`;
   Home's tiles are today's tables for now. `:images`, `:sizes` and the
   `:providers` table go; `:provider` opens the picker.
3. **One set of keys.** The table in §2 on the existing tables, the cuts,
   and the test that holds every view to it.
4. **Dispatching out.** §6. Small, mostly deletion; ships with the
   release note.
5. **Repos with projects as groups.** §3; the active repo goes.
6. **Settings.** §5's screen, the `agent:` section, the provider row and
   picker moved in.
7. **Board.** §4; `:runs` and `:backlog` go, and so does
   `onctl runs` (§4, "Sessions on the command line"). The largest step:
   the tally, interactive pick-up and the merge rules.

Steps 1, 4 and 6 don't depend on each other; 3 needs 2; 7 needs 4.

## Tests that hold the intent

- Every view's key labels match §2's table; a new view with a
  different meaning for an existing key fails.
- A VM made from VMs' `n` never appears on the Board; one with an agent
  session does.
- `esc` from any table reaches Home in one step.
- Provider precedence: `-p` over `ONCTL_CLOUD` over the saved pick, and
  the picker names the winner.
- A flag over an environment variable over Settings, for each agent row;
  the API key is never written to onctl.yaml.
- `a` on a task starts an attached session with the task as its first
  message, never `-p`.
- With dispatching gone, nothing in the tui starts a session on its own.

## Not here

- The dispatcher project itself.
- Sessions from other providers on the Board after a switch.
- A column linking a VM to the session or task that made it.
- An Azure DevOps project's tasks (work items): projects.md's next plan.
