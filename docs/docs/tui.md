| `d` | describe | the task's details: the whole of its text, and what the Board knows of it | the VM |
---
sidebar_position: 3
---
# Terminal UI

Bare `onctl` opens a live, full-screen view laid out like
[k9s](https://k9scli.io): a header with the provider, VM counts and the
current view's hotkeys, one table, and a crumbs line. It refreshes every 15
seconds, and every action in it runs the matching `onctl` command.

```bash
onctl                    # the Board (the current provider: -p, the one last picked, or ONCTL_CLOUD; without one, pick from the providers list)
onctl -p fc
onctl --help             # the commands
```

## The Board first

`onctl` opens on the Board: your tasks, and the agents on them. The other
view, `:vms`, opens over it; `esc` from a view comes back to the Board, and
`esc` on the Board stays there; `q` quits. The agents' boxes are polled
from the start, so the Board says which agent is waiting for you as soon as
it opens.

On `fc`, the Board also says what the host still lacks to make a box, under
the tasks, each with what to do about it: onctl not running as root, no
`firecracker` binary, no `/dev/kvm`, no kernel, or no root filesystem at
`fc.rootfsImage`. onctl gets none of these by itself, and a task's start
would otherwise fail on them one at a time. The notice goes on the refresh
after they are fixed.

Settings isn't a view to go to: `,` opens it from anywhere (`:settings` too), over the
page you're on, and `esc` comes back to that page. The header shows the
provider, the agent and its LLM (Anthropic, or the LLM server Settings name,
which Claude Code uses too), so you see what's set without opening it.

![onctl tui: the VMs view](/img/tui/vms.png)

The screenshots on this page are the real view rendered against sample
data, so the keys, columns and colours are what the command draws.

## Moving around

`j`/`k` or the arrows move the cursor, `g`/`G` jump to the top and bottom,
`ctrl-f`/`ctrl-b` page. Each table keeps one order -- the VMs running first,
newest first; repos newest push first -- and no key reorders it. `esc` goes
back a page; `q` or `ctrl-c` quits.

`?` is the help: what the screens are, how to move, the keys of the view
you're in with what each does, and on the Board a legend of its marks and
the way of a task, from added to done, in boxes:

![The help page](/img/tui/help.png)

## One set of keys

A key on a row means the same thing in every table, or nothing there. The one
exception is `s`: a shell on a VM, and start on a task, which has no shell.

| Key | Means | Board | VMs |
|---|---|---|---|
| `enter` | open | the task's agent: attach, or start one on a new box | shell, as `s` |
| `n` | new | a task, on a repository you pick from a list | a VM (the create form) |
| `e` | edit | the task's text, while it is still `todo` | |
| `a` | agent | | on the VM |
| `s` | shell, or start | the task's agent, without going to it | `onctl ssh` |
| `p` | pause / resume | | pause a running VM (asks), resume a paused one |
| `o` | open PR | in the browser | |
| `l` | log | the task's conversation, as kept on this machine | |
| `y` | JSON | | raw |
| `ctrl-r` | restart | the task from the beginning, on a new box: a form asks for its agent, LLM, model, size and image (its box is deleted) | from its own disk, `fc` only: a dead VM at once, any other after asking |
| `ctrl-d` | delete | take the task off the Board and delete its box, with what on it isn't pushed (asks): the selected ones, else the cursor's | destroy (asks): the selected ones, else the cursor's |
| `space` | select | a task, for `ctrl-d`; again unselects, `esc` unselects all | a VM, for `ctrl-d`; again unselects, `esc` unselects all |
| `ctrl-a` | select all | the tasks listed (after the state and `/` filters); again unselects them | |
| `v` | cards | a card per task, or the rows again | |
| `0`-`4` | state | only the tasks in one state | |

`d` describes a row where `enter` does something else: the shell on VMs,
the task's agent on the Board. Everywhere: `/` filters,
`:` goes to a table, `?` is help, `R` refreshes, `esc` goes back, `q` quits.
Settings can have an `fc` host restart its dead VMs whenever it boots.

## Filtering

`/` opens a filter prompt; the rows narrow as you type, and `esc` clears it.
`:vms web` opens a table already filtered.

![Filtering the VMs view](/img/tui/filter.png)

On `:vms` the number keys filter by state: `1` lists only the running VMs,
`2` the paused ones, `3` the dead ones. `0`, the same number again or `esc`
lists them all. The title says which state is showing.

## AI sessions and other VMs

`:vms` lists the VMs `onctl agent` ran on under **AI SESSIONS**, and the rest,
like those you made with `onctl create`, under **OTHER VMS**. A VM of your own
moves to AI SESSIONS once you run an agent on it (`a`). With no AI sessions
the list has no headings.

On `boxes` the box's labels say which it is. On other providers it's the
record `onctl agent` keeps on the machine it ran on (`~/.onctl/agents.json`),
so a session started from another machine shows under OTHER VMS.

## Working on a VM

With the cursor on a VM:

| | |
|---|---|
| `enter` or `s` | open a terminal on it (`onctl ssh`) |
| `a` | run a coding agent on it (`onctl agent --box <vm>`, see [A coding agent on a box](./agent)); on an AI session, continue it, resuming its box if it is paused |
| `d` | describe it; `y` for its JSON |
| `n` | create a VM: a form asks name, image and type, then runs `onctl create` |
| `p` | pause it (`onctl pause`), after asking; on a paused VM, resume it (`onctl resume`) |
| `ctrl-r` | restart it from its own disk (`onctl restart`, `fc` only): a dead VM at once, any other after asking |
| `ctrl-d` | destroy it (`onctl destroy`), after asking |
| `x` | show or hide the AI sessions |
| `1` `2` `3` | list only the running, paused or dead VMs; `0` lists all |
| `space` | select it and move to the next row; `space` again unselects it |

With VMs selected (a `*` before the name, and the count in the title), `ctrl-d`
destroys all of them, asking once with their names; one that fails stays
selected. `esc` unselects them all. A selected VM the filter hides is still
selected. The other keys act on the VM under the cursor only.

![Describing a VM](/img/tui/describe.png)

Destroy asks first:

![The destroy confirmation](/img/tui/destroy.png)

## Views

`:` opens a command prompt, with `tab` completion: `:se` becomes
`:settings`; when several commands start with what you typed, `tab` again
goes to the next, and round (`shift-tab` back); the candidates show at the
bottom right. `:board`, `:vms`, `:capacity` and `:settings` switch view; words after one filter it (`:vms web`).
`:provider` opens the list of providers to switch to; `:provider fc`
switches without it. `:update` installs the latest onctl release, as `onctl
update` does, after asking; when one is newer than the onctl you run, the
header's `Rev` line says so from the start (the same once-a-day check as
the command line's notice, which `ONCTL_NO_UPDATE_NOTIFIER=1` turns off).
The tui keeps running the old onctl until you start it again. `:help` and
`:q` are the rest.

The provider's images and sizes, the ones `--image` and `--type` take, are
`onctl images` and `onctl sizes`; the create form (`n`) offers them too.

- `:capacity` is how many agents this machine runs at once: how many boxes
  in all and how many more right now, by box size, with the machine's CPU,
  memory, swap and disk and the boxes running on it. `onctl capacity` prints
  the same. It counts by the rule a new agent's box waits on: the boxes are
  given no more memory than the machine has, and 20 GiB of disk is free.
  vCPUs are shared, so they don't limit it. Only the selected provider's
  boxes are counted.

  In the pictures a circle is a box: `●` taken, `○` free, `✘` free memory a
  new box can't have yet. The gauges show how much is used: green, yellow
  from 70%, red from 90%.

  ![The Capacity view](/img/tui/capacity.png)
- `:board` is the tasks in `~/.onctl/board.json`, one row each, in the
  file's order, and nothing else (`onctl board` is the same file on the
  command line). A task is a repository and what to do there; STATE is the
  task's, from the file: `todo` (no box yet), `active` (a box is on it) or
  `done`. A task gets done in one of three ways: its agent said so and
  ended its turn (it runs `~/.boxctl/bin/onctl-task-done` on the box when
  its harness tells it to: `pr-merge` once the pull request is merged,
  `pr-only` once it is open; this needs no forge); its pull request on
  GitHub is merged and its agent has stopped, which the Board looks up once
  a minute while it is open; or you said so: `onctl board done`. AGENT is
  what the box of a task
  that is active says: `working`, `asking you` (a question, in the middle
  of its work), `your turn` (its turn ended: read what it did, then
  answer it or mark the task done), `paused`, `stopped`, `not started`, `saved`, `box gone` or `unreachable`
  (the box is there but can't be asked). A task on its way to a box says
  that instead, with how far it has got: `starting · Cloning owner/web...`.
  Its keys wait until it is there.

  What matters of a task is its conversation, not the box it was had on.
  Each time a Claude Code agent's turn ends, and before `onctl` destroys a
  task's box, the Board copies the conversation from the box to this
  machine, under `~/.onctl/conversations/<box>/`. A task whose box is gone
  then reads `saved`, and `enter` (or `s`) makes a new box, puts the
  conversation back and the agent carries on with it, in place of the
  task said again from the start (`onctl agent --conversation` is what it
  runs). The agent's work goes with it: what in the task's clone wasn't
  pushed -- its branch, the commits on it that aren't on origin, and its
  uncommitted changes -- is kept beside the conversation, under
  `~/.onctl/work/<box>/`, as a git bundle, and put back on the new box's
  clone (`onctl agent --work`), so the agent finds the tree it left.
  Stashes, and anything on the box outside the clone (packages it
  installed, files elsewhere), aren't kept: the box's disk is on its
  host. Both are copied while the tui is open; a box that goes between
  two turns loses the turn it was in. `box gone` is a task with
  nothing kept: `enter` starts it over. OpenCode's sessions aren't kept
  yet.

  `enter` takes you to the task's agent. When its agent is running, it
  attaches. Otherwise it starts it, as `s` does, and you stay on the
  Board: a paused box is resumed, an agent that has stopped is started
  again on the same conversation, and only when the box is gone a new one
  is made, with the task as the agent's first message, and written into
  the file. The row says `starting` meanwhile, and `enter` again goes to
  the agent once it is there. Nothing you start takes the screen while a
  box is slow to answer. Detach
  (`ctrl-q`, in herdr and in tmux) and the agent keeps working; `enter` again comes
  back. Before it takes you in, the tui says so: `enter` goes in, `d` goes in
  and doesn't show it again, `esc` stays. `a` on a VM says it too. To have it
  back, delete `~/.onctl/no-detach-notice`. A start that ends with no box puts the task back to `todo`, with
  why. `o` opens the pull request the agent opened:
  its box reports it, and the Board writes it into the task, so it stays
  when the box goes. TASK is the task's first line until the agent's
  session has a title of its own (Claude Code gives it one, and changes it
  as the conversation moves on; `/rename` sets it); the Board then shows
  that, and writes it into the task as `title`. `ctrl-r` starts a task again
  from the beginning, on a new box with the task as the first message. Its
  conversation isn't carried over: to carry on with it, use `s` (or
  `enter`) instead. A
  form asks what it runs on -- Agent, LLM (your server's URL; empty for
  Anthropic), Model, and the new box's Size and Image -- each filled in
  with what Settings has; `tab` moves, `←`/`→` walk the agent, and the
  sizes and images the provider lists, `enter` restarts, `esc` cancels.
  The agent, LLM and model are written into the task and stay its own
  when it is continued, whatever Settings say by then: this is how one
  task is given to another agent or model. Its pull request and title go
  from the task, and the box it was on is deleted, with whatever on it isn't
  pushed; if it can't be deleted, the task stays on it. `ctrl-d` takes a task off the Board and deletes its box (asking first,
  saying what on it isn't pushed is lost). `space` selects a task (a `*` before its id, and the count in the title),
  `ctrl-a` selects every task listed -- after the state and `/` filters, so `2`, `ctrl-a`, `ctrl-d` clears the
  active ones -- and `ctrl-d` then deletes the selected tasks, asking once with their ids and the boxes that go;
  one whose box can't be deleted stays selected. `esc` unselects them all. Nothing else starts on its own, and nothing
  is asked of GitHub but the pull request.

  `s` on a done task that still has its box takes it up again: the task
  is `active`, the box stays, and the conversation goes on (a paused or
  stopped agent is started). A pull request merged before then, or the
  agent's earlier word that it was done, doesn't mark it done again.
  `enter` only looks: the task stays done and its box still goes.

  So, to take a task further: `s` (or `enter`) keeps the conversation,
  `ctrl-r` starts over without it.

  A done task's box isn't kept. One with nothing to lose -- all of its
  work committed and pushed, no terminal open on it -- is deleted at
  once. Any other goes 30 minutes after the task got done (`done` in the
  file is when), and until then the task's AGENT says how long the box
  has left (`rm in 12m`). The conversation is copied here first either
  way. A box whose agent is still at work waits. A task done before onctl kept the time counts
  from when the Board first sees it. `enter` on the task afterwards makes
  a new box that carries on with the conversation.

  `d` shows a task's details: the whole of its text, which a row cuts
  off, with its repo, state (and when it got done), what its agent says,
  its box, pull request, harness, the agent, LLM and model it was started
  again with, when it was added, and whether its conversation is kept
  here. Under those come the agent's run on the box (its branch,
  directory, multiplexer, whether a terminal is attached) and the box's
  VM as `d` on `:vms` describes it: its state, type (the size: vCPUs and
  memory on fc and ch), image, IPs, age and cost. The page follows the Board, so the agent's word changes as the
  row's does; `esc` comes back.

  `l` shows a task's log: its conversation as kept on this machine, under
  `~/.onctl/conversations/<box>/` -- what you said, what the agent said,
  and each tool it used with what it was given, a tool's result in one
  line -- with the time of each, for any task whose box was copied from:
  there, at work, or gone. It is read from the copy here, not from the
  box; `l` on a running box copies it again first, and the page catches
  up when that is done. It opens at its end, where the newest is, and
  stays there as lines come in; `j`/`k` scroll, `g`/`G` jump, `esc`
  comes back. A task that was never on a box has none, and OpenCode's
  sessions aren't kept.

  On `fc`, `ch` and `ac` you needn't start a task: a `todo` task starts by
  itself, as `s` would, once this machine has room for its box (the rule
  `:capacity` counts by). That goes for every `todo` task on the Board, the
  ones added before too, one at a time in the file's order, while the tui is
  open. A task is started this way once per run of the tui, and a start that
  fails stops the others until `R`. On the clouds and `boxes` nothing starts
  by itself, as each box is paid for.

  `n` adds a task. It first asks which repository, in a list to pick from:
  type to narrow it, `enter` picks, `esc` goes back. The list is one forge's,
  Settings' Repos from: GitHub's, those `gh`'s account can reach, newest push
  first, or those of the Azure DevOps collections named in Settings. Unset,
  it is Azure DevOps when collections are named, else GitHub; the other
  forge isn't asked. A repository on Azure DevOps needs no project and no
  GitHub login, and Settings' Network row decides whether its box goes
  through sandbox-proxy, which keeps the Azure DevOps token on the host.
  Then it asks for the task. Leave it empty for a session on the repository
  with nothing asked of the agent yet: it is a row of the Board like any
  other, and `enter` on it starts the agent on a new box, waiting for you.
  There is no `:repos` view: the list is only this pick.

  `e` changes the text of a task that is still `todo`, in the same prompt
  with the text in it. A task that has started keeps its text: its agent
  was given it already (`ctrl-r` starts the task again from the beginning);
  so does a done one.

  `v` shows the tasks as cards instead of rows, and `v` again brings the
  rows back. A card has room for what a row cuts off: the whole title, the
  task's text under it, the repo and its pull request, and the box with the
  task's own harness, agent and model. The cards are the same tasks in the
  same order, under the same filter, and every key does on a card what it
  does on a row; the arrows also move across them. The layout is for this
  run of `onctl`: it opens on rows again.

  The Board is made to be seen before it is read. Each state has a mark
  and a colour: `○ todo`, `◐ active` (blue), `✔ done` (green, the rest of
  the task greyed). So has the agent: `●` at work (green), `▲` waiting for
  you, whether it asks or its turn ended (yellow), `‖` paused or stopped,
  `✘` gone or not started (red), `!` out of reach. A pull request is marked for what
  became of it: `○` open (green), `✔` merged (purple), `✘` closed without
  being merged (red). It is blue with no mark while GitHub hasn't been
  asked, as for one on Azure DevOps.
  The title tallies all the tasks by the same marks -- `Board[5] ○ 1 ◐ 3
  ✔ 1 ▲ 1` -- whatever a filter hides, and on the cards the border is the
  agent's colour, so the ones that wait for you stand out.

  `h` gives a task a harness of its own, in place of Settings' Harness,
  picked from a list: yours, the harness repository's (`onctl harness ls`
  lists them), `none`, or one typed in. A task that hasn't
  started starts under it. An agent starts under its harness, so a task
  that has started gets a new one by moving: its conversation is copied to
  this machine, its box is deleted, and a new box is made under the new
  harness, where the agent carries on with the conversation: it is told
  it was moved, and goes on with the task without waiting for you. Before
  anything is deleted the Board says what on the box isn't pushed, and
  whether it is kept here to be put back on the new box -- it is, unless
  it couldn't be copied -- and asks. A task whose conversation can't be kept
  (OpenCode's, or a box that can't be reached and was never copied from)
  isn't moved. The new box is made from the default image and size.

  The number keys list only some of the tasks: `1` those that are `todo`,
  `2` `active`, `3` `done`, and `4` those whose agent waits for you (`asking
  you` or `your turn`). The table's title says which (`Board<active>`). The
  same key again, `0` or `esc` lists them all; `/` narrows what is listed.
  It works in both layouts, and is for this run of `onctl`.

  The boxes are polled on every refresh, and
  a desktop notification goes out when an agent asks you something or
  its turn ends.
  The first time, with no `board.json` yet, the open tasks of the older
  backlog files (`~/.onctl/backlog.json` and each project's) are copied in.
- Settings (`,`, or `:settings`) shows where boxes are made and what runs on them: the
  provider, the agent (Claude Code or OpenCode), its LLM (Anthropic, or
  your own LLM server, whose URL and model stay in the file while Anthropic
  is picked), whether the API key (`ONCTL_LLM_API_KEY`) is set, the network
  (direct, or `proxy` through the host's sandbox-proxy), the agent's binary
  and the rules (harness). Each row says where its value comes from: a
  flag beats an environment variable, which beats the `agent:` section of the
  `onctl.yaml` on the File row (see
  [Defaults in onctl.yaml](./agent#defaults-in-onctlyaml)). `enter` changes a
  row and writes it to that file, its comments kept. On the Provider row it
  opens the provider pick. On the Harness row it opens a pick of the harnesses
  (`onctl harness ls`), with the default, `none` and one typed in; the one
  in use is marked. On the File row it opens that file in your editor
  (`$VISUAL`, else `$EDITOR`, else `vi`); the rows show what you saved when
  you quit it. The API key is never written. Repos from is `github` or
  `azure`, in `repos.from`. The Azure DevOps row is the
  collections whose repositories the Board's `n` lists; the login row under it says where the
  login comes from, and `enter` there checks it
  (see [Azure DevOps access](./agent#azure-devops-access)).
- Default image and Default size, in Settings, are what a new agent's box is
  made from and how big it is, on the provider in use: `<provider>Image` and
  `<provider>Size` in `agent:` (see
  [Defaults in onctl.yaml](./agent#defaults-in-onctlyaml)). Unset, the size
  is `medium` on `boxes` and 2 vCPUs with 8 GiB (`2vcpu-8192mb`) on `fc`,
  `ch` and `ac`.
- Pause idle sessions, in Settings, is for `fc` and `ch`: how long an AI
  session is idle before its box is paused, 10 minutes unless you change it,
  or `off` (see [Idle sessions](./agent#idle-sessions)).
- Start at boot, in Settings, is for the `fc` provider: no Firecracker VM
  survives its host rebooting, so they show as `dead` afterwards. On, they
  boot again from their own disks when the host does; what was only in memory
  is lost, and paused VMs stay paused. It is off unless you turn it on, for
  the whole host, and needs root (`sudo onctl`) and systemd: it enables the
  service `onctl-fc-boot.service`, which runs `onctl restart --dead` with the
  onctl and the `onctl.yaml` you turned it on with. Turn it on again if you
  move either. `journalctl -u onctl-fc-boot` shows what it did. A VM created
  with `--egress proxy` gets its access to the proxy back too. Its credentials
  are kept for that in its directory, encrypted with the host's systemd key
  (`systemd-creds`, systemd 250 or newer). On an older systemd they aren't
  kept, and neither are those of a VM from onctl v0.1.43 or before: such a VM
  boots without a network, so create it again.
- `:provider` lists the providers onctl knows. The current one is marked
  with where it came from (`-p`, the saved pick, or `ONCTL_CLOUD`), and the
  ones this host can't run are greyed with why (fc and ch need Linux, ac a
  Mac). `enter` switches the tui to that one. `:provider fc` switches
  directly. The pick sticks: the next `onctl` opens on it even with
  `ONCTL_CLOUD` set to another one (only `-p` overrides it), and every command
  without `-p` or `ONCTL_CLOUD` (`onctl ls`, `onctl ssh`, ...) uses it too. On a
  machine with no `.onctl` directory yet it first offers to run `onctl init`
  (not for `boxes`, which needs no config).
- `R` refreshes now. VMs refresh on their own every 15 seconds; repos are
  listed when their view opens and on `R`.
