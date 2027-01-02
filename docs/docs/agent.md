---
sidebar_position: 4
---
# A coding agent on a box

`onctl agent` runs a coding agent -- [Claude Code](https://claude.com/claude-code),
or OpenCode with `--agent opencode` -- on a box
instead of on your laptop, with your project on it, attached to your terminal.
This page says Claude throughout; `--agent`, `--llm-base-url` and
`--llm-model` (see [Flags](#flags)) pick another agent and model server. `onctl claude`, the command's
old name, still works.
Claude's file tools and its shell both live on the box, so it can't touch
anything on your machine, and it keeps working after you close the lid.

```bash
cd my-project
onctl agent
```

That creates a box of its own for the run, puts the project there, installs
Claude Code and your Claude configuration, and starts Claude in it. When
Claude exits, whatever it did comes back as git branches (`box/*`, see
[Getting the work back](#getting-the-work-back)) and the box is deleted.

## Where it runs

The box is a VM of the provider you pick, the same way as for every other
command: `-p`, else `ONCTL_CLOUD`, else the provider last used in the tui.
Nothing is picked for you: without
one, `onctl agent` says so and stops, and never makes a box on a service you
didn't choose.

```bash
onctl -p fc agent         # a Firecracker microVM on this machine (or ch)
onctl -p ac agent         # an Apple container, from the claude-agent image
onctl -p boxes agent      # a hosted box (see [Hosted boxes](./boxes))
```

On a cloud VM, `--size` and `--image` are the provider's type and image (unset,
the `onctl.yaml` defaults), and onctl installs tmux, git and Claude Code on
first use: with apt, or with apk on an Alpine image (`onctl -p ac agent --image
alpine:latest`), which also gets bash. `claude-agent-alpine` is the Alpine
image with all of it baked in, so nothing is installed: `--image
claude-agent-alpine` on `fc`, `--image ghcr.io/cdalar/claude-agent-alpine` on
`ac`. The `ac` provider boots `ghcr.io/cdalar/claude-agent`, which has
them baked in, so nothing is installed. A hosted box is paused after 24 hours
unused (`--idle-ttl`); a VM is paused and resumed with `onctl pause`/`resume`, and on `fc` and `ch` also
when its session is idle ([Idle sessions](#idle-sessions)).

## What goes to the box

- A git repository with an `origin` is **cloned** from it: the default branch,
  then a new branch `onctl/<slug>-<id>` for Claude to work on. Nothing local,
  uncommitted or unpushed, goes along.
- Anything else is **copied**, with `.gitignore`'d files left out.

Either way the project lands at the same absolute path it has here. With
`--repo owner/name` there needs to be no local copy at all: a box named
`claude-<name>` gets the repository cloned from GitHub onto a new `onctl/...`
branch, and Claude starts in it.

Repeat `--repo`, or separate the names with commas, to work on several
repositories at once. They are cloned side by side on one box,
`claude-workspace`, each on the same new branch:

```bash
onctl agent --repo owner/api --repo owner/web
onctl agent --repo owner/api,owner/web
```

## Working on a project

A project is several repositories that belong together, and a repository of
its own that says so: by convention named `<name>-project`, usually private.
It holds a `project.yaml` listing the code repositories, and notes for agents
(`AGENTS.md` files) beside it.

```bash
onctl agent --project shop                    # a session on the whole project
onctl agent --project shop --repo owner/web   # only this repository, and the notes
```

`shop` is looked up among the projects your GitHub account (`gh`) can reach:
the repositories named `<name>-project` whose `project.yaml` names the same
project. When two owners each have one, say which with `owner/shop`. The
repository in full, `owner/shop-project`, always works.

```bash
onctl project ls             # the projects found, the active one marked
onctl project use shop       # make shop the active project; no name: show it, --none: none
```

The list is kept for an hour in `~/.onctl/projects.json` (`project ls
--refresh` asks GitHub again). A repository named like a project that has no
`project.yaml` yet is listed below the projects, with why. The active project
is what the tui shows; `onctl agent` doesn't follow it.

Tasks are on the Board, one file on this machine, `~/.onctl/board.json`,
whatever the project: a task names its repository. Nothing of it is read from
or written to GitHub or Azure DevOps. `onctl board start <id>` (or `s` on a
todo task in the tui's Board; `enter` asks for the box's image first) starts the task's agent on a new box, with the
task as its first message, and leaves it working. `onctl board open <id>` (or
`enter` on a task that is active) attaches to it.

```bash
onctl board                                        # the tasks
onctl board add --repo owner/web "fix the login bug"
onctl board start 3                                # start its agent, don't attach
onctl board open 3                                 # attach (started first if need be)
onctl board restart 3                              # from the beginning, on a new box
onctl board done 3
```

`onctl board start <id>` (or `s`) on a done task whose box is still there
makes it `active` again, which keeps the box, with its conversation.

`onctl board restart <id>` (or `ctrl-r` on the task in the tui's Board, which
asks the same in a form) starts a task again from the beginning: a new box,
with the task as the agent's first message. It is how a task started with
one agent or model is given to another:

```bash
onctl board restart 3 --agent claude-code --llm anthropic --model opus
onctl board restart 3 --agent opencode --llm http://10.0.0.5:8080/v1
onctl board restart 3 --size 2vcpu-4096mb --image claude-agent-go
```

`--agent`, `--llm` (your LLM server's URL, or `anthropic`), `--model`, `--size`
and `--image` each default to what Settings has. The agent, LLM and model
are written into the task (`agent`, `llm`, `model` in `board.json`) and stay
its own when it is continued, whatever Settings say by then. The box it was
on is deleted first, with whatever on it isn't pushed.

All of the project's repositories are cloned side by side on the project's own
box, `claude-shop-project`, on the same new branch. The same command comes back
to that box. Claude is told which notes to read and which may be out of date
because the code under them changed. What it learns goes into the notes as a
pull request of its own, for you to review.

To start a project:

```bash
onctl project init shop --repo owner/web --repo owner/api
```

It creates the private repository `owner/shop-project` (under `--owner`, else
the first repository's owner), with a README, and runs a bootstrap: Claude
reads the code and opens a pull request there with `project.yaml` and the
first notes. Once you merge it, `shop` is a project. For a repository that
exists already, with a commit and no `project.yaml`, the bootstrap alone is:

```bash
onctl agent --project owner/shop-project --repo owner/web,owner/api --bootstrap
```

To add a repository to a project, run the same command on it: with a
`project.yaml` there, Claude reads the new repository's code and opens a
pull request that adds its entry, with its modules, and its notes, leaving
the rest of `project.yaml` as it is.

```bash
onctl agent --project owner/shop-project --repo owner/admin --bootstrap
```

A project can also be on Azure DevOps: its project repository and code in
one collection, the repositories named by URL in `project.yaml`. Name the
collections to look in, since a PAT doesn't say which it is for:

```yaml
azureDevOps:
  collections:
    - https://ado.example.com/DefaultCollection
```

(or `ONCTL_ADO_COLLECTIONS`, comma-separated, or the Azure DevOps row of the
tui's Settings, which writes this and checks the login). See
[Azure DevOps access](#azure-devops-access) for the login. Tasks on Azure DevOps
repositories go on the Board as GitHub's do. `project init`
makes GitHub repositories only.

## Logging in

Claude on the box needs to be logged in to Claude, separately from your
machine. The first time, with nothing saved, Claude on the box asks you to
`/login`: it prints a URL to open here and a code to paste back. That login
stays on that box, and the next box asks again.

To skip that on every new box, save a long-lived token once:

```bash
onctl agent login
```

It runs `claude setup-token`, which needs a Pro, Max, Team or Enterprise plan
and opens the browser for approval, and asks you to paste the token it prints
(input hidden). A token can also be piped in, made with `claude setup-token`
on any machine with Claude Code:

```bash
echo "$TOKEN" | onctl agent login
```

The token is kept in `~/.onctl/claude/oauth-token` (mode 0600), on macOS
and Linux alike; one an older onctl kept in the macOS Keychain moves there
the first time it's used. Each box's Claude gets it in its
environment when it starts, never on the box's disk. `onctl agent logout`
forgets it.

:::note
The token can only make model requests: Remote Control and claude.ai
connectors don't work with it. For a box that needs them, use
`--claude-auth login` and log in on the box.
:::

`--claude-auth` picks the method for a run:

| | |
|---|---|
| `auto` | this terminal's `CLAUDE_CODE_OAUTH_TOKEN` or the saved token, else its `ANTHROPIC_API_KEY`, else `/login` on the box (default) |
| `token` | the saved token; fails if none is saved |
| `login` | `/login` on the box, even with a token saved |
| `api-key` | `ANTHROPIC_API_KEY` from this machine's environment, passed to the box |

## GitHub access

The agent on the box gets **this machine's GitHub token** for `git push` and
`gh pr ...`: `ONCTL_GITHUB_TOKEN`, else `gh`'s own login (`gh auth token`). It
is put in the agent's environment (`GH_TOKEN`) and never written to the box's
disk, so it works whether or not you're attached. A machine with no GitHub
login starts the agent without one.

- `--github forward` lends the token only while you're attached: the box asks
  this machine per use over the ssh connection and keeps nothing (each use is
  logged to `~/.onctl/claude/github.log`). Detached, it has none.
- `--github store` keeps the token on the box's disk until the box is
  destroyed, and asks you for one when this machine has none. To keep tokens
  off the box entirely, use `--egress proxy`.
- `--github off` gives it nothing.

Your git `user.name` and `user.email` are set on the box either way. If this
machine has none, commits there are by `onctl <onctl@localhost>`, and onctl
warns you.

## Azure DevOps access

`--repo https://dev.azure.com/org/project/_git/repo`, or
`https://server/collection/project/_git/repo` on Azure DevOps Server, uses the
login this terminal has, the first of:

1. `ONCTL_ADO_PAT`, else `AZURE_DEVOPS_EXT_PAT`: a personal access token with
   the Code (read & write) scope;
2. the one git has stored for that host (its credential helper: the macOS
   Keychain, Git Credential Manager);
3. on dev.azure.com, `az login`'s. It lasts about an hour, so use one of the
   others for longer runs.

With none of them onctl asks for a token. The login is **kept on the box**
until it's destroyed, where git and `curl` send it to that host only. To keep
it off the box, use `--egress proxy` (`-p fc`), or Network `proxy` in the tui's Settings.

The box has to reach the server, and both it and this machine have to trust
the server's certificate (here, `SSL_CERT_FILE` can name it). There is no `gh`
for Azure DevOps, so a Board task tells the agent to open its pull request over
the server's REST API.

## Detaching and coming back

Claude runs in [herdr](https://herdr.dev), so it keeps going when you detach
(`Ctrl-q`, one key, no prefix) or the connection drops. herdr is a terminal workspace manager
for coding agents: it shows every run on the box in one window, each marked
working, blocked or idle. The key is on the screen the whole time you're
attached, at the right of herdr's tab bar (in tmux, of the status line):
`Ctrl-q leaves; the agent keeps running`.

![Attached to a session in herdr: the key is at the right of the tab bar](/img/agent/herdr-detach-hint.png)

The message on detaching says how to come back:

```bash
onctl agent --box <name>
```

A session can also be continued when nothing runs there any more:

```bash
onctl agent --box <name> --continue
```

It resumes a paused box, and boots a dead one (`fc`, after its host rebooted)
again from its own disk. Where the agent is still running, as after a pause on
`fc`, `ch` or `boxes`, which keep the memory, it attaches to it. Elsewhere it starts
the agent on its last conversation, which is on the box's disk. It never makes
a new box. Opening a task on the Board does the same.

### Idle sessions

On `fc` and `ch`, the box of a session that has been idle for 10 minutes is paused, so
it stops using CPU and memory. Nothing is lost: the agent is kept in the
snapshot, and opening the session or its Board task again resumes it where it
was. A paused box is never deleted by itself; its memory takes disk space
until you delete it.

Idle means the agent is done, or isn't running, and no terminal is open on the
box. A box stays running while its agent works or waits for your answer, while
another session on it is busy, or when onctl can't tell. Only boxes
`onctl agent` made are paused, from this version on: never a VM of your own
that you ran an agent on. A server left running on the box is paused with it.

onctl starts a background process for this, `onctl agent idle-watch`, when a
session or the tui opens. It checks every minute, writes what it paused to
`~/.onctl/idle-watch-<provider>.log`, and ends when there is nothing left to watch.

Change the time in Settings (**Pause idle sessions**), or in `onctl.yaml`:

```yaml
agent:
  idlePause: 30m # at least 1m, or off
```

`--mux tmux` runs Claude in tmux instead (`Ctrl-q` detaches there too, and
tmux's own `Ctrl-b d` still does).
`ONCTL_MUX=tmux` makes it the default. A box keeps using the one its sessions
were started in.

![Attached to a session in tmux: the key is at the right of the status line](/img/agent/tmux-detach-hint.png)

Either way, the agent says what it is doing itself. onctl gives the box's
Claude hooks, and OpenCode a plugin, that write `~/.boxctl/agent-status.json`
on every change: working, blocked (a question for you), done
(its turn ended). That is what `onctl agent ls` and the tui's Board show, so a
session in tmux needs you on the Board too. The hooks and the plugin also say
what the agent is at just then -- thinking, or the tool in its hand -- which
the Board's cards (`v`) show in a word after the agent's state: reading,
editing, running. Your own Claude hooks run programs on this machine and
aren't copied to the box.

## Keeping a box

A run's box is deleted when Claude exits. To keep one around:

```bash
onctl agent --keep                      # the project's own box, claude-<project>
onctl agent --detach                    # start Claude, don't attach; the box stays
```

With `--keep`, the first run creates `claude-<project>` and puts the project
there (a clone on branch `onctl/<project>`, or a copy). Later runs come back to
it and don't copy again. Nothing is synced back: Claude commits and pushes from
the box. `--box`, `--detach`, `--workspace` and `--repo` keep their box too.

## Several workspaces at once

```bash
onctl agent --workspace auth            # a worktree <project>@auth on branch auth
onctl agent --workspace docs --own-box  # a box of its own, claude-<project>-docs
onctl agent ls --workspaces             # this project's workspaces
```

Each `--workspace` gets a git worktree of its own beside the project on the box,
with a Claude of its own and its own GitHub forwarding, so several Claudes
can work on one project without touching each other's files. `onctl agent ls
--workspaces` lists them with their branch, whether Claude is running and when it last showed
activity.

## Tasks the agent carries out without you

There is one kind of session: an agent working on a box, which you can attach
to. What differs is how it starts.

| You do | What happens |
|---|---|
| `onctl agent --repo owner/name` | a session starts with no first message, and you are attached |
| `onctl board start 3`, or `s` on a todo task in the tui's Board (`enter` asks for the image first) | a session starts with the task's text as its first message, asked to end in a pull request; you are not attached |
| `onctl board open 3`, or `enter` on a task that is active | you are attached to it |

```bash
onctl board add --repo owner/name "fix the flaky auth test"
onctl board start 1                 # prints the box's name
onctl agent status --wait <box>     # wait until the agent has stopped working
```

- The task gets a new box of its own, with the repository cloned onto a new
  branch.
- The agent works until it has pushed the branch and opened the pull request
  itself.
- No session asks for permission, attached or not: the box is the sandbox.
  `blocked` means the agent has a question for you.
- The agent has this machine's GitHub token in its environment, not on the
  box's disk (`--github store` keeps it there instead), and the Claude login
  `onctl agent login` saves ([Logging in](#logging-in)).

`--pr N` starts a session on an open pull request's own branch instead of a new
one, on a box of its own, for example to fix its CI or address a review. It
takes one repository:

```bash
onctl agent --repo owner/name --pr 7
```

### Following a session

```bash
onctl agent status <box>            # what the agent is doing
onctl agent status --wait <box>     # wait until it has stopped working
onctl agent evidence <box>          # fetch the session's screenshots and recordings
```

`onctl agent status <box>` prints what [`onctl agent ls`](#listing-sessions)
and the Board show for the session: its repository, what the agent is doing and
when that last changed, its branch and its pull request. With `--wait` it waits
while the agent is working, or hasn't been asked anything yet, then exits 0 if
there is a pull request and 1 if there is none:

```bash
onctl board start 3 && onctl agent status --wait web-fix-login-a1b2 && echo done
```

It also exits 1 when the agent is `blocked` on a question, or the box is paused.
To see what the agent said and did, attach.

`onctl agent evidence <box> [dir]` copies the box's `/root/evidence/` (the
screenshots and recordings a run leaves there) into `./evidence/<box>/`, or
into `dir`, and lists the files with their sizes. A box with no
`/root/evidence` says so and the command exits non-zero. Symbolic links and
other special files are skipped.

[`onctl agent ls`](#listing-sessions) lists every session.

### Audit log

`audit.file` in `onctl.yaml` (or `ONCTL_AUDIT_FILE`) names a file on this
machine that records the agent's runs, one JSON object per line. Without it
nothing is recorded.

```yaml
audit:
  file: /var/log/onctl/audit.jsonl
```

| `event` | When | Besides who, host, run, box, repositories and branch |
|---|---|---|
| `run.start` | before the agent starts | `task` (a Board task's first message), `pr`, `llm`, `egress` |
| `run.command` | one per command or other tool the agent used | `tool`, `command`, and `failed` if it failed |
| `run.end` | after them | how many `commands`, `error` |

```bash
jq -r 'select(.event=="run.command") | [.box, .tool, .command] | @tsv' /var/log/onctl/audit.jsonl
```

- `user` is who ran onctl, and `sudo_user` who ran `sudo`.
- A run that can't be recorded doesn't start.
- The commands are on the box until onctl destroys it: that is when they, and
  `run.end`, are written (`time` is that moment). If the box can't be read
  then, because it's paused, say, `run.end` has the reason in `error`.
- Claude Code's commands are recorded, but not OpenCode's. A box on `-p boxes`
  that `onctl agent` deletes itself gets no `run.end`.
- The commands are what the box says. The agent is root there and could change
  its own log. Under `--egress proxy`, sandbox-proxy's audit log has every
  request the box made, with the box's name as `sandbox`, and the box can't
  touch that one.
- In the tui, `d` on a Board task opens its details, and `a` there shows that
  box's lines of sandbox-proxy's audit log (`/var/log/sandbox-proxy/audit.jsonl`):
  each request, whether it was allowed, and how many were denied. The host
  has to keep the log and onctl has to be able to read it.
- A command is recorded as it was run, up to 4096 characters, secrets in it
  included. The file is readable by its owner only. onctl doesn't rotate it;
  `logrotate` can.

## Listing sessions

```bash
onctl agent ls
onctl agent ls -o json
```

A session is an agent working on a box, which you can attach to.
`onctl agent ls` lists every one whose box is there, one row each: the same list as the
Board's in the tui, so the two never disagree. Working sessions come first,
then the newest. It reads the provider `onctl agent` uses (`-p`,
`ONCTL_CLOUD`, or the one last used in the tui).

| Column | |
|---|---|
| `REPO` | the repository |
| `BOX` | the session's box |
| `TASK` | the Board task it works on (`#14`), or `-` for none |
| `STATE` | what its agent is doing, as its box reports: `working`, `blocked` or `done` (both wait for you); `paused` or `dead` when its box isn't running, `stopped` when only the agent isn't |
| `AGE` | how long ago its box was made |

## Harnesses

A harness is a directory of rules for Claude on the box. `--harness` gives a
run one:

```bash
onctl agent --harness ./my-rules           # a directory
onctl agent --harness docs-only            # yours: ~/.onctl/harness/docs-only
onctl agent --harness pr-only              # from the harness repository
onctl agent --harness none                 # no harness
onctl harness ls                            # the harnesses you can name
```

A harness directory can hold:

| | |
|---|---|
| `CLAUDE.md` | instructions for Claude; goes to `/etc/claude-code` on the box |
| `managed-settings.json` | Claude Code settings the run cannot change; goes to `/etc/claude-code` on the box |
| `agents/`, `skills/`, `commands/` | go to `~/.claude` on the box, on top of your own |
| `model.json` | the run's model and effort ([Model and effort](#model-and-effort)); read on this machine, not copied to the box |
| `harness.json` | a label and description for `onctl harness ls` |

`--harness` takes one of:

- a directory;
- a name. onctl looks in `~/.onctl/harness/<name>` first, then in that
  directory of the harness repository;
- `name@ref`, for the harness repository's at that git ref, for example
  `pr-only@v1`;
- `none`, for no harness.

The harness repository is `cdalar/onctl-harnesses`. To use another, set
`ONCTL_HARNESS_REPO=owner/name`, or `claude.harnessRepo` in `onctl.yaml`. The
variable wins. A harness fetched from the repository is cached in
`~/.onctl/harness-cache`.

Without `--harness`:

- `~/.onctl/harness/default` is used when it exists.
- Otherwise a Board task gets `pr-only`: open a pull request, never merge. Its
  agent works with nobody watching and without asking for permission. Harness
  `none` in the tui's Settings turns that off.
- Any other session gets no harness.

A task can have a harness of its own, which wins over Settings': `h` on a todo
task in the Board opens a pick of the harnesses -- yours, the harness
repository's, `none`, or one typed in -- and `onctl board add --harness <name>`
takes it on the command line. The Board's `HARNESS` column shows which harness
each task's agent works under: the task's own, else Settings' or the one it
falls back to. It is only there while the tasks shown differ in it; the cards
(`v`) and `onctl board ls` say every task's. With `pr-merge` the agent merges
its own pull request once the checks pass. The task's first message asks for a
pull request and leaves what comes after it to the harness, and a continued
session keeps the task's harness:

```bash
onctl board add --repo owner/name --harness pr-merge "bump the linter"
```

`onctl harness ls` lists your harnesses first, then the harness repository's
that yours do not shadow. `-o json` prints them as JSON. It needs no provider
and no login. A harness's description comes from its `harness.json`:

```json
{"label": "Docs only", "description": "Edits under docs/, nothing else"}
```

Without that file the description is the first line of the harness's
`CLAUDE.md`.

## Model and effort

`--model` and `--effort` choose the model and the effort for a run:

```bash
onctl agent --model opus --effort high
onctl agent --repo owner/name --model sonnet
```

The efforts are `low`, `medium`, `high`, `xhigh` and `max`. Any other value is
refused.

The model and the effort are each taken from the first of these that sets
one:

1. the flag: `--model` or `--effort`
2. a `--model` or `--effort` passed to `claude` after `--`; an effort given
   this way is not checked by onctl
3. the harness's `model.json`
4. the variable: `ONCTL_CLAUDE_MODEL` or `ONCTL_CLAUDE_EFFORT`
5. `onctl.yaml`: `claude.model` or `claude.effort`
6. your own Claude settings

A `model.json` sets either or both:

```json
{"model": "opus", "effort": "high"}
```

In `onctl.yaml`:

```yaml
claude:
  model: opus
  effort: high
```

## Getting the work back

```bash
onctl agent fetch                       # every branch on the box, as box/<branch>
git log box/fix-auth
git diff main box/fix-auth
git show --stat box/wip                  # what Claude is in the middle of
git checkout -b fix-auth box/fix-auth

onctl agent push                        # the current branch, to the box
onctl agent push main:main
```

`fetch` brings every branch of the project on its box into this repository as
`box/<branch>`, plus `box/wip`: a commit of the box's uncommitted work on top of
whatever it has checked out. Nothing on the box changes. It runs on its own when
a run's box is deleted.

`push` sends local commits to the box, so Claude has a fix or a rebase onto the
latest `main`. Pushing to the branch the box has checked out updates its files
too, as long as Claude has no uncommitted changes there.

## Flags

```
onctl agent [flags] [-- agent-args...]

      --agent string       coding agent to run on the box: claude-code (default) or opencode
      --llm-base-url string  use this LLM server instead of Anthropic's API, without a Claude login
      --llm-model string   the --llm-base-url server's model to use
      --agent-bin string   the agent's Linux binary here, put on the box instead of one downloaded
      --egress string      proxy: the box reaches only the host's sandbox-proxy (-p fc)
      --continue           carry on with the last conversation on the box; never makes a new one
  -k, --keep               use the project's own box, claude-<project>, and keep it
      --box string         box to use, kept after the run
      --dir string         project directory (default: the git repository, or directory, you're in)
      --project string     work on a project: its project repository (owner/name-project) and the repositories its project.yaml lists
  -R, --repo strings       GitHub repository (owner/name) to clone on a box of its own; repeat or comma-separate for several
      --pr int             work on this open pull request's branch instead of a new one
      --harness string     rules for Claude on the box: a directory, a name[@ref], or none
      --model string       model for the run
      --effort string      effort for the run: low, medium, high, xhigh or max
  -w, --workspace string   work in a workspace of its own, in parallel: a worktree and Claude on the box
      --own-box            with --workspace: a box of its own instead of a worktree
  -f, --force              copy a project directory even if it isn't a git repository
  -d, --detach             start Claude on the box without attaching to it
      --conversation string   continue the conversation saved in this directory from a box that is gone (the Board does, from ~/.onctl/conversations/<box>)
      --work string        put the work saved in this directory from a box that is gone back on the clone: its branch, unpushed commits and uncommitted changes (the Board does, from ~/.onctl/work/<box>)
      --handoff string     continue this local Claude Code session (its ID) on the box
      --claude-auth string how Claude on the box logs in: auto, token, login or api-key
      --github string      GitHub credentials for the box: env, forward, store or off (default env)
  -s, --size string        size of a box created for this (default Settings' Default size, else medium, or 2vcpu-8192mb on fc, ch and ac)
  -i, --image string       image of a box created for this (default claude-agent)
      --idle-ttl duration  pause the box after this long unused, 10m to 720h (default 24h)
      --mux string         herdr or tmux (default herdr, or $ONCTL_MUX)
```

Everything after `--` goes to the agent itself:

```bash
onctl agent -- --verbose
```

### Defaults in onctl.yaml

`--agent`, `--llm-base-url`, `--llm-model`, `--egress`, `--agent-bin`,
`--harness` and `--mux` can be set once instead, in the `agent:` section of the
`onctl.yaml` onctl reads (`./.onctl` before `~/.onctl`), or by an
environment variable. A flag beats the variable, and the variable beats the
file. The tui's Settings screen (`,`, or `:settings`) shows each value and where it
comes from, and writes this section for you.

```yaml
agent:
  name: opencode                  # --agent, ONCTL_AGENT
  llmBaseURL: http://10.0.0.5:8080 # --llm-base-url, ONCTL_LLM_BASE_URL
  llmModel: qwen3-coder           # --llm-model, ONCTL_LLM_MODEL
  llm: anthropic                  # Settings' LLM row: anthropic keeps llmBaseURL in the file but out of the run; server (the default with one set) uses it
  egress: proxy                   # --egress, ONCTL_EGRESS
  agentBin: /opt/agent/opencode   # --agent-bin, ONCTL_AGENT_BIN
  harness: pr-only                # --harness
  mux: tmux                       # --mux, ONCTL_MUX: herdr (the default) or tmux
  idlePause: 30m                  # pause idle sessions' boxes (fc, ch): 10m by default, or off
  acImage: ghcr.io/me/agent:latest # the image a new agent's box is made from on ac
  fcSize: 4vcpu-16384mb           # the size a new agent's box is made in on fc
```

The image is set per provider, as `<provider>Image` (`acImage`, `fcImage`,
`boxesImage`), since each provider has its own images; Settings' "Default
image" row writes the one for the provider in use. It is the default: one
session can be made from another image with `--image`, `onctl board start
<id> --image`, or enter on a todo task in the tui's Board, which asks (r there
starts the task on the default, asking nothing). Enter on it lists the
provider's images to pick from (on ac, the ones pulled on this Mac), with the
default and "other…", a name typed in, above them; on a provider that can't
list its images the name is typed. It is used as it is: a
project with a `go.mod` no longer gets the `-go` image in its place. `--image`
beats it, and boxes that exist keep the image they were made from.

The size is set per provider the same way, as `<provider>Size` (`fcSize`,
`boxesSize`), since each names its sizes its own way: Settings'
"Default size" row writes the one for the provider in use, typed in. On `fc`,
`ch` and `ac` a size is vCPUs and memory, `<vcpus>vcpu-<MiB>mb`; on `boxes`
it is `small`, `medium` or `large`; on a cloud it is a VM type (`onctl sizes`
lists them). Unset, a new agent's box is `medium` on `boxes`, 2 vCPUs and
8 GiB (`2vcpu-8192mb`) on `fc`, `ch` and `ac`, and the cloud's own default
elsewhere. `--size` beats it, and boxes that exist keep their size.

On `fc` a new agent's box also gets at least 16 GiB of disk, whatever size
it is: its image's is 4 GiB for the published agent images. The disk is
sparse, so it costs the host only what the box writes. `fc.rootfsSizeMib`
in `onctl.yaml` sets another size, smaller ones too.

The LLM server's API key goes only in `ONCTL_LLM_API_KEY`, never in this file.

## Subcommands

| | |
|---|---|
| `onctl agent login` | save a Claude token here, so Claude on every box is logged in ([Logging in](#logging-in)) |
| `onctl agent logout` | forget the saved token |
| `onctl agent ls` | list every live session ([Listing sessions](#listing-sessions)); `--workspaces` lists this project's workspaces ([Several workspaces at once](#several-workspaces-at-once)) |
| `onctl agent fetch` | fetch the box's branches and uncommitted work as `box/*` ([Getting the work back](#getting-the-work-back)) |
| `onctl agent push [refspec...]` | push local commits to the project on its box |
| `onctl agent status <box>` | show what the agent on a box is doing; `--wait` waits until it has stopped working ([Following a session](#following-a-session)) |
| `onctl agent evidence <box> [dir]` | fetch a run's `/root/evidence/` from its box |

:::tip From the TUI
In the terminal UI (bare `onctl`), `a` runs the agent on the VM under the cursor, and `n` on
the Board (`:board`) adds a task on a repository you pick from a list: `enter` on the task
starts the agent on a new box with the repository cloned (`onctl agent --repo`). Leave the
task empty for a session with nothing asked of the agent yet.
:::
