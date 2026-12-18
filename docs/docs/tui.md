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
`q` quits. The agent sessions aren't polled until the Board is
opened, so a session of the tui that only looks at VMs never connects to a box.

Settings isn't a tile: `,` opens it from anywhere (`:settings` too), over the
page you're on, and `esc` comes back to that page. The header shows the
provider and the agent, so you see what's set without opening it.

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

| Key | Means | Repos: a repo | Repos: a project | Board | VMs |
|---|---|---|---|---|---|
| `enter` | open | details | details | attach to a session; a task's details | shell, as `s` |
| `n` | new | a task on it | a task on it | a task | a VM (the create form) |
| `a` | agent | on a box (asks which) | on a box, every repository | pick up a queued task: its session starts without you, `enter` attaches | on the VM |
| `s` | shell | | | | `onctl ssh` |
| `u` | use | its project active | make it the active project | | |
| `p` | pause / resume | | | | pause a running VM (asks), resume a paused one |
| `m` | merge | | | a READY pull request (asks) | |
| `r` | redo | | | a session on the pull request's branch, asked what to change | |
| `P` | push + PR | | | push a session's branch, `gh pr create` | |
| `o` | open PR | | | in the browser | |
| `L` | start log | | | what a session printed while starting, as it comes | |
| `y` | JSON | raw | raw | raw | raw |
| `+` | add to project | asks which project; a run adds it, modules and notes, in a pull request | | | |
| `ctrl-r` | restart | | | | from its own disk, `fc` only: a dead VM at once, any other after asking |
| `ctrl-d` | delete | | | a session's box, or close the task (asks) | destroy (asks) |

`→` and `←` open and close a project's group in Repos.

`d` describes a VM (on VMs `enter` is the shell). Everywhere: `/` filters,
`:` goes to a table, `?` is help, `R` refreshes, `esc` goes back, `q` quits.
Settings can have an `fc` host restart its dead VMs whenever it boots.

## Filtering

`/` opens a filter prompt; the rows narrow as you type, and `esc` clears it.
`:vms web` opens a table already filtered.

![Filtering the VMs view](/img/tui/filter.png)

## Working on a VM

With the cursor on a VM:

| | |
|---|---|
| `enter` or `s` | open a terminal on it (`onctl ssh`) |
| `a` | run a coding agent on it (`onctl agent --box <vm>`, see [A coding agent on a box](./agent)) |
| `d` | describe it; `y` for its JSON |
| `n` | create a VM: a form asks name, image and type, then runs `onctl create` |
| `p` | pause it (`onctl pause`), after asking; on a paused VM, resume it (`onctl resume`) |
| `ctrl-r` | restart it from its own disk (`onctl restart`, `fc` only): a dead VM at once, any other after asking |
| `ctrl-d` | destroy it (`onctl destroy`), after asking |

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
  are named, else GitHub. The Board shows that forge's sessions and tasks
  only, and the other forge isn't asked. Your projects are the
  repositories' groups. A project is a repository named
  `<name>-project`, confirmed by its `project.yaml` (see
  [Working on a project](./agent#working-on-a-project)); its row heads the
  repositories it names, and the repositories in no project come last,
  newest push first. `→` opens a group, `←` closes it; only the active
  project's is open at the start. `/` looks inside closed groups too. Once
  the Board has been listed, a project's row also says what of it is on the
  Board: `onctl (1 repo; 1 need you, 2 working)`. With no projects it's a
  flat list.

  On a repository, `enter` shows its details. `a` runs
  `onctl agent --repo owner/name`: a box on this provider with the
  repository cloned and the agent attached. It asks which box first: `n`, a
  new one (`<name>-<word>-<word>-<id>`), so two pieces of work on a
  repository never share a box, kept when the agent exits for `:vms` to
  pause or destroy; or `r`, the repository's own box, `claude-<name>`, which
  later `a`s come back to. `n` queues a task on it.

  A repository on Azure DevOps needs no project, and no GitHub login: `a`
  works on it the same way. Settings' Network row decides whether its box goes
  through sandbox-proxy, which keeps the Azure DevOps token on the host. `n`
  doesn't yet.

  On a project, `enter` shows its repositories and which notes are out of
  date: code under them changed since they were checked, or there are none
  yet. `u` makes it the active project, marked `●` and shown on the header
  (`onctl project use` sets the same), and the Board's tasks the project's
  backlog; `u` on it again makes none active. `a` starts the agent on a box
  with all of the project's repositories cloned, asking for a new box or
  the project's own, `claude-<name>-project`. `n` queues a task on the
  project's backlog, active or not, asking which of its repositories first.

![The GitHub repos view](/img/tui/repos.png)

- `:board` is the tasks (`onctl backlog`'s open items) and the agent
  sessions working on them, grouped by what they need:

  | Group | What's in it |
  |---|---|
  | NEEDS YOU | a session waiting for an answer, a pull request whose CI failed or that conflicts, a task's note |
  | READY | a pull request whose CI passed, with no session at work on it |
  | WORKING | sessions running, yours with no task (`●`) too; pull requests whose CI is running |
  | QUEUED | tasks no session has picked up |

  onctl only reads here: the tasks, the sessions on their boxes, and each
  pull request's checks on GitHub. Nothing starts on its own. `n` queues a
  task on one of the active project's repositories (asking which), or with
  no active project on the one you pick in `:repos` (`enter`). A long
  description gets a short title, which is all the Board and the task's
  issue title show: the LLM server in Settings writes it, else
  `claude -p` on this machine, else it is the description's first
  sentence. The agent gets the title and the whole description. `a` on a
  queued task picks it up: a session on a new box with the task as its
  first message, started without you. You stay on the Board, and `enter`
  on its row attaches, to watch the agent or talk to it (`ctrl-b q` comes
  back). It keeps this terminal's GitHub token (`ONCTL_GITHUB_TOKEN`, else
  `gh`'s) on its box to push and open its pull request; with neither, `P`
  does it from here. While it starts, its row is under WORKING with how far
  it has got (`starting: cloning …`), and `L` shows the whole start log as it
  comes. If that session fails to start, its run is
  recorded as failed with why, and the task goes back to QUEUED. `enter` attaches to a session, or shows a
  task. `m` squash-merges a READY pull request at the commit CI passed on
  (asking first). `r` asks what to change and starts a session on the pull
  request's branch. `ctrl-d` deletes a session's box, or closes a task
  (asking first). The sessions are polled on every refresh once the Board
  has been opened, and a desktop notification goes out when an agent
  starts waiting for you; the tasks and pull requests are listed when it
  opens, after an action, on `R`, and every minute while it shows.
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
  collections whose repositories, and projects, `:repos` lists; the login row under it says where the
  login comes from, and `enter` there checks it
  (see [Azure DevOps access](./agent#azure-devops-access)).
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
