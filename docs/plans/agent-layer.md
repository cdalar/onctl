# Step 4: the agent layer behind the interface

Status: being built in the order below; steps 1-4 done (onctl #1419,
#1420, #1422, #1425, #1426; boxctl-cli #224, #225, #226, #227), step 5
done (onctl #1438, #1439, #1440, #1441, #1442, #1445; boxctl-cli #228,
#231); step 6 started with Azure DevOps ahead of GitLab:
its `Code` (onctl #1446), with `Tasks` and choosing the forge by host
next. Step 4 of
[control-plane.md](control-plane.md): a forge interface (`pkg/forge`),
tasks as the forge's issues, the runner opening pull requests, and the
backlog dispatcher moved from the boxctl CLI into onctl.

## What's there (compared 2026-11-29)

Checked at onctl `ffdae50` and boxctl-cli `171b88d`.

- **The backlog is boxctl-cli's.** `internal/backlog` (about 1,500
  lines) is a JSON file (`backlog.json`) and an engine: `Decide(backlog,
  observations) []Action` is pure, with no I/O, and is well tested. The
  file holds each item's goal, repo, priority, model, harness, state,
  branch, PR number, runs (kind, box, outcome), attempt budget, CI
  reruns, branch updates, the head it's ready at, and a change you asked
  for. It also holds limits, a backoff, and which process holds the
  dispatch loop.
- **The dispatcher is boxctl-cli's `cmd`.** `cmd/backlogdispatch.go`
  (440 lines) observes boxes (server labels and `run_status`) and PRs,
  calls `Decide`, and carries out its actions. It launches runs by
  running `boxctl claude --task` as a child process.
- **Every forge call is the `gh` CLI**, through `ghRun`, five of them:
  - one GraphQL query for a PR's state, mergeability, head, base,
    behind-by and checks;
  - `gh run rerun --failed`;
  - the REST update-branch call;
  - `gh pr merge --match-head-commit`;
  - in the tui, `gh pr list`, `gh pr view` and `gh api`.
- **The agent opens the pull request.** Both CLIs tell it to run `gh pr
  create` (onctl's `run.PRInstruction`, boxctl's goal prompts), so every
  image needs `gh` and a token on the box.
- **onctl has the GitHub pieces for a run** in `pkg/run`: `GitHubRepo`,
  the token server, and storing a token on a box. It has no API client.

## Proposal

1. **`pkg/forge`, two interfaces, one per job (decision 5).**
   - `Code`: open a pull request; observe it (state, mergeable, head,
     base, behind-by, checks with their failed runs); re-run failed
     checks; update its branch; merge at a head; list open ones.
   - `Tasks`: list issues with a label, with their labels and
     comments; add and remove labels; comment.
   - A forge is chosen by the repository's host. GitHub and GitHub
     Enterprise Server share one implementation (the base URL differs).
     GitLab and Azure DevOps Server come later, each its own.
   - It speaks the forge's HTTP API itself, not `gh`. A token comes from
     `GH_TOKEN` or `GITHUB_TOKEN`, then `gh auth token`, so nothing
     changes for someone already logged in with `gh`. The same package
     then works on the server and for forges with no `gh`.
2. **The backlog engine moves into onctl as `pkg/backlog`, as it is.**
   `Decide` and its tests move unchanged, the way `pkg/boxesapi` moved.
   boxctl-cli imports it, and its `internal/backlog` goes. This step
   keeps `backlog.json` as the store, so it changes nothing for users.
3. **The runner opens the pull request.** The agent's instructions say
   to commit and push, then stop. When the run ends, the runner opens
   the PR through `forge.Code`, with the task under "## Task" and the
   agent's summary under "## Summary", as the prompts ask today. The run
   status a box reports keeps its PR URL, written by the runner.
4. **Tasks become issues.** What an item holds goes to the forge:
   - state and priority: onctl's own labels, `onctl:queued`,
     `onctl:active`, `onctl:needs-you`, `onctl:done`, and `onctl:p1` to
     `onctl:p3` (Azure DevOps: tags). The forge's own workflow state is
     never read or set.
   - the goal: the issue's title and body.
   - model and harness: a fenced block at the top of the body,
     `onctl: model=... harness=...`, so they can be edited.
   - each run, rerun, branch update and change request: a comment the
     dispatcher writes. Its first line is for people, and an HTML comment
     after it, `<!-- onctl {json} -->`, is parsed back. An item is the fold
     of its issue's labels and these comments, so attempt counts survive
     any process and any machine.
   - the branch and PR: from the run comments, checked against the
     forge's PR.

   Limits, the backoff and the dispatch-loop claim are not task data, so
   they stay local (`~/.onctl/backlog.json` shrinks to them). `backlog
   add` opens an issue; `backlog import` turns an existing
   `backlog.json`'s open items into issues once.
5. **The dispatcher moves into onctl**, behind `pkg/controlplane`
   `Tasks`, which is written in this step (step 3 left it for now).
   - Runs launch through `run.Session`, in-process, not by running a CLI.
   - Boxes come from `controlplane.Runs`.
   - `onctl backlog` and `boxctl backlog` are the same code. The server
     gains no task or run endpoints.
6. **One-off runs** (`--task "<text>"`) stay as they are: no issue.

## Step 4 in detail: the backlog on issues

- **A store behind the engine.** `pkg/backlog` gets `Store` (Load, and
  Update with a function over the `Backlog`, as the file has today). The
  file is one store and issues are another; `Decide` doesn't change.
- **Which issues.** The open issues labelled `onctl` in the repositories
  the backlog is given (`backlog repos`, kept locally with the limits).
  The state and priority labels sit beside that label.
- **Item IDs stay small local numbers.** Box names (`q3-code-1`) and
  commands (`backlog merge 3`) use them, and issue numbers clash across
  repositories. A local index maps `owner/name#n` to an ID. It is a
  handle, not data: lose it and items get new IDs, while their history
  is still on the issue. A run comment names its box, so a box is still
  matched to its item.
- **Update writes the difference.** After the function runs, each item
  is compared with how it was:
  - a changed state or priority becomes a label change (added before
    the old one is removed);
  - a new or ended run becomes a comment, its people-readable line plus
    `<!-- onctl {"run":...} -->`;
  - any other change (branch, PR, reruns, branch updates, the head it's
    ready at, a change you asked for, the added budget) becomes one
    `<!-- onctl {"item":...} -->` comment with those fields. The newest
    one wins when the issue is read back.
- **Adding** opens an issue with `onctl` and `onctl:queued`. **Import**
  opens one for each of `backlog.json`'s open items, with its runs as
  comments, and is never run without being asked.

## Step 5 in detail: the dispatcher in onctl

onctl has no unattended run yet: boxctl-cli's `claude --task` (its
runner script, prompts and the PR it opens) is what the dispatcher
launches, as a child `boxctl claude`. So the runner moves first.

1. `pkg/run`: the unattended runner. `TaskPrompt`, `FollowUpPrompt`,
   `TaskRunner` (the script) and `Session.StartTask`, moved from
   boxctl-cli's `claudegoal.go` and `claudepr.go`. boxctl imports them.
2. `pkg/backlog`: the dispatcher's pass (observe boxes and pull
   requests, `Decide`, carry the actions out), moved from boxctl-cli's
   `backlogdispatch.go`. What differs per CLI sits behind a small
   interface: listing and deleting boxes, and launching a run.
3. `onctl backlog` (add, ls, dispatch, merge, repos, import), launching
   runs in-process: `run.Open`, `Prepare`, `StartTask`, on the boxes
   server, whose `run_status` is how a pass sees a run end.
4. boxctl launches in-process too, and its backlog commands become the
   same code as onctl's.

Built: boxctl-cli #228 does 4 but for the launch, which #231 moves
in-process: `backlog.StartOptions` and `run.StartUnattended` on onctl's
`ServiceBoxes`, with boxctl's harness and model picked per item
(`pickHarness`, `resolveModel`) rather than read from `boxctl claude`'s
flag globals. `onctl backlog dispatch` starts each run in-process with
the credentials found once when it starts -- the token `onctl claude
login` saved (or `--claude-api-key`), and `ONCTL_GITHUB_TOKEN` or one
typed then -- since a run can't ask for them. Run end to end on
2026-11-30 (#1444, a backlog item to a merged PR); what that showed is
fixed in #1445. boxctl's in-process launch hasn't been run live yet.

Not written: `controlplane.Tasks`. `backlog.Store` is already the seam
between a local backlog (the file) and a shared one (issues), and the
dispatcher needs only two calls of the boxes server. A `Tasks` interface
in front of them would have one implementation.

## Steps

Each is one onctl PR, then a boxctl-cli PR where it applies.

1. `pkg/forge` `Code` for GitHub/GHES over HTTP: observe a PR, re-run its
   failed checks, update its branch, merge at a head. boxctl's dispatcher
   switches from `ghRun` to it. The tui's `gh` calls (listing PRs,
   opening one in the browser) follow when step 5 moves the tui.
2. `pkg/backlog`: the engine moved. boxctl-cli imports it.
3. The runner opens the PR. Prompts in both CLIs stop saying `gh pr
   create`.
4. `forge.Tasks` for GitHub, and the backlog's items on issues, with
   `backlog import`.
5. The dispatcher in onctl, behind `controlplane.Tasks`. boxctl's goes.
6. GitLab, then Azure DevOps Server: `Code` first, `Tasks` after
   (decision 5).

## Decided (2026-11-29)

- The forge client speaks HTTP, with `gh`'s token as a fallback, rather
  than shelling out to `gh`. Azure DevOps and GitLab have no `gh`, and
  the server can't count on one.
- The engine moves before the store changes, so steps 2 and 4 can each
  be checked on their own: a pure move, then a new store under the same
  `Decide`.
- Step 3: the runner on the box opens the pull request, not the CLI.
  Unattended runs detach, so after the agent pushes nothing on your
  machine is watching a one-off `--task` run: a PR opened from there
  would never come. The agent writes the PR's title and body to a file
  (`pr.md`) and pushes; the runner opens it with `gh` once the agent
  exits, if the branch is on origin and has none yet. `gh` stays in the
  images for now: it also holds the stored token and is git's
  credential helper there, and replacing those is step 6's work (a
  forge with no `gh`). onctl's attended runs (`:runs`, in herdr) have
  no runner and still tell the agent to open it, until step 5 moves the
  unattended runner into onctl.
- Step 4: two things found while building it. Only the store's own
  comments are read back (`forge.Tasks.Me`): a marker in anyone else's
  could set the head a PR is merged at. And a finished item stays listed
  until a pass has seen it finished, since that pass deletes its boxes.
  The issue store is opt-in: `boxctl backlog repos add` switches it on,
  and with no repositories the file stays the store.
- Item history lives in issue comments, with a machine-readable marker,
  not in hidden issue fields. Every forge has comments, and people can
  read them.

## Decided (2026-11-30)

- `controlplane.Tasks` isn't written: `backlog.Store` is already the
  local/shared seam, and the dispatcher needs two calls of the boxes
  server (`backlog.Boxes`). See step 5 in detail.
- onctl's dispatch launches in-process; boxctl's ran a child `boxctl
  claude` at first, since its run setup read the harness, model and
  image from the command's flags (`runRepo`). Done since (2026-12-01,
  boxctl-cli #231): a launch picks them per item, reading no globals.
- onctl's attended runs (`:runs`) keep `run.PRInstruction`, telling the
  agent to open the pull request. An attended agent in herdr doesn't
  exit when it's done, so there's no point at which a runner could open
  it; only unattended runs have one.
- `onctl backlog dispatch` finds a run's credentials once, when it
  starts, since a run can't ask for them: the Claude token `onctl claude
  login` saved (or `--claude-api-key`), and `ONCTL_GITHUB_TOKEN` or one
  typed then.
