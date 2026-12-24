---
sidebar_position: 3
---
# Terminal UI

Bare `onctl` opens a live, full-screen view laid out like
[k9s](https://k9scli.io): a header with the provider, VM counts and the
current view's hotkeys, one table, and a crumbs line. It refreshes every 15
seconds, and every action in it runs the matching `onctl` command.

```bash
onctl                    # Home (the current provider: -p, the one last picked, or ONCTL_CLOUD; without one, pick from the providers list)
onctl -p hetzner
onctl --help             # the commands
```

## Home

`onctl` opens on Home: a tile per view -- `:repos`, `:board` and `:vms`
-- each with a live count. `enter` on a tile opens the
view; `esc` from a view comes back to Home, and `esc` on Home stays there;
`q` quits. The agents' boxes aren't polled until the Board is
opened, so a session of the tui that only looks at VMs never connects to a box.

Settings isn't a tile: `,` opens it from anywhere (`:settings` too), over the
page you're on, and `esc` comes back to that page. The header shows the
provider, the agent and its LLM (Anthropic, or the LLM server Settings name,
which Claude Code uses too), so you see what's set without opening it.

![onctl tui: the VMs view](/img/tui/vms.png)

The screenshots on this page are the real view rendered against sample
Hetzner data, so the keys, columns and colours are what the command draws.

## Moving around

`j`/`k` or the arrows move the cursor, `g`/`G` jump to the top and bottom,
`ctrl-f`/`ctrl-b` page. Each table keeps one order -- the VMs running first,
newest first; repos newest push first -- and no key reorders it. `esc` goes
back a page; `q` or `ctrl-c` quits.

`?` lists every key for the view you're in:

![The help page](/img/tui/help.png)

## One set of keys

A key on a row means the same thing in every table, or nothing there:

| Key | Means | Repos | Board | VMs |
|---|---|---|---|---|
| `enter` | open | details | the task's agent: attach, or start one on a new box | shell, as `s` |
| `n` | new | a task on it | a task | a VM (the create form) |
| `a` | agent | on a box (asks which) | | on the VM |
| `s` | shell | | | `onctl ssh` |
| `p` | pause / resume | | | pause a running VM (asks), resume a paused one |
| `o` | open PR | | in the browser | |
| `y` | JSON | raw | raw | raw |
| `ctrl-r` | restart | | | from its own disk, `fc` only: a dead VM at once, any other after asking |
| `ctrl-d` | delete | | take the task off the Board (asks; its box stays) | destroy (asks): the selected ones, else the cursor's |
| `space` | select | | | for `ctrl-d`; again unselects, `esc` unselects all |

`d` describes a VM (on VMs `enter` is the shell). Everywhere: `/` filters,
`:` goes to a table, `?` is help, `R` refreshes, `esc` goes back, `q` quits.
Settings can have an `fc` host restart its dead VMs whenever it boots.

## Filtering

`/` opens a filter prompt; the rows narrow as you type, and `esc` clears it.
`:vms web` opens a table already filtered.

![Filtering the VMs view](/img/tui/filter.png)

## AI sessions and other VMs

`:vms` lists the VMs `onctl agent` ran on under **AI SESSIONS**, and the rest,
like those you made with `onctl create`, under **OTHER VMS**. A VM of your own
moves to AI SESSIONS once you run an agent on it (`a`). With no AI sessions
the list has no headings.

The sessions are hidden at first: their heading says how many there are, and
`x` shows them, or hides them again. `/` finds them either way.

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
bottom right. `:repos`, `:board`, `:vms` and `:settings` switch view; words after one filter it (`:vms web`).
`:provider` opens the list of providers to switch to; `:provider hetzner`
switches without it. `:help` and `:q` are the rest.

The provider's images and sizes, the ones `--image` and `--type` take, are
`onctl images` and `onctl sizes`; the create form (`n`) offers them too.

- `:repos` lists the repositories of one forge, Settings' Repos from:
  GitHub's, those `gh`'s account can reach, or those of the Azure DevOps
  collections named in Settings. Unset, it is Azure DevOps when collections
  are named, else GitHub. The other forge isn't asked. It is one flat
  list, newest push first; a `<name>-project` repository is a row like any
  other (projects are on the command line: `onctl project`, `onctl agent
  --project`).

  On a repository, `enter` shows its details. `a` runs
  `onctl agent --repo owner/name`: a box on this provider with the
  repository cloned and the agent attached. It asks which box first: `n`, a
  new one (`<name>-<word>-<word>-<id>`), so two pieces of work on a
  repository never share a box, kept when the agent exits for `:vms` to
  pause or destroy; or `r`, the repository's own box, `claude-<name>`, which
  later `a`s come back to. `n` adds a task on it to the Board.

  A repository on Azure DevOps needs no project, and no GitHub login: `a`
  works on it the same way. Settings' Network row decides whether its box goes
  through sandbox-proxy, which keeps the Azure DevOps token on the host. `n`
  adds a task on it to the Board too.

![The GitHub repos view](/img/tui/repos.png)

- `:board` is the tasks in `~/.onctl/board.json`, one row each, in the
  file's order, and nothing else (`onctl board` is the same file on the
  command line). A task is a repository and what to do there; STATE is the
  file's: `todo` (no box yet), `working` (a box is on it) or `done`. On a
  working task the Board also says what its box says: `waiting for you`,
  `paused`, `stopped` or `box gone`.

  `enter` takes you to the task's agent. When its box is there, it
  attaches; a paused box is resumed first, and an agent that has stopped is
  started again on the same conversation. Only when the box is gone it starts a new one with the task as the agent's
  first message, writes the box into the file, and attaches. Detach
  (`ctrl-b q` in herdr) and the agent keeps working; `enter` again comes
  back. A start that ends with no box puts the task back to `todo`, with
  why. `n` adds a task, on the repository you pick in `:repos` (`enter`),
  GitHub or Azure DevOps. `o` opens the pull request the agent opened:
  its box reports it, and the Board writes it into the task, so it stays
  when the box goes. TASK is the task's first line until the agent's
  session has a title of its own (Claude Code gives it one, and changes it
  as the conversation moves on; `/rename` sets it); the Board then shows
  that, and writes it into the task as `title`. `ctrl-d` takes a task off the Board (asking first);
  its box stays, for `:vms`. Nothing starts on its own, and nothing is
  asked of GitHub.

  The boxes are polled on every refresh once the Board has been opened, and
  a desktop notification goes out when an agent starts waiting for you.
  The first time, with no `board.json` yet, the open tasks of the older
  backlog files (`~/.onctl/backlog.json` and each project's) are copied in.
- Settings (`,`, or `:settings`) shows where boxes are made and what runs on them: the
  provider, the agent (Claude Code or OpenCode), your own LLM server and
  model, whether the API key (`ONCTL_LLM_API_KEY`) is set, the network
  (direct, or `proxy` through the host's sandbox-proxy), the agent's binary
  and the rules (harness). Each row says where its value comes from: a
  flag beats an environment variable, which beats the `agent:` section of the
  `onctl.yaml` on the File row (see
  [Defaults in onctl.yaml](./agent#defaults-in-onctlyaml)). `enter` changes a
  row and writes it to that file, its comments kept. On the Provider row it
  opens the provider pick. On the File row it opens that file in your editor
  (`$VISUAL`, else `$EDITOR`, else `vi`); the rows show what you saved when
  you quit it. The API key is never written. Repos from is `github` or
  `azure`, in `repos.from`. The Azure DevOps row is the
  collections whose repositories `:repos` lists; the login row under it says where the
  login comes from, and `enter` there checks it
  (see [Azure DevOps access](./agent#azure-devops-access)).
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
  Mac). `enter` switches the tui to that one. `:provider hetzner` switches
  directly. The pick sticks: the next `onctl` opens on it even with
  `ONCTL_CLOUD` set to another one (only `-p` overrides it), and every command
  without `-p` or `ONCTL_CLOUD` (`onctl ls`, `onctl ssh`, ...) uses it too. On a
  machine with no `.onctl` directory yet it first offers to run `onctl init`
  (not for `boxes`, which needs no config).
- `R` refreshes now. VMs refresh on their own every 15 seconds; repos are
  listed when their view opens and on `R`.
