---
sidebar_position: 3
---
# Terminal UI

Bare `onctl` opens a live, full-screen view laid out like
[k9s](https://k9scli.io): a header with the provider, VM counts and the
current view's hotkeys, one table, and a crumbs line. It refreshes every 15
seconds, and every action in it runs the matching `onctl` command.

```bash
onctl                    # Home (the current provider: -p, ONCTL_CLOUD, or the one last picked; without one, pick from the providers list)
onctl -p hetzner
onctl --help             # the commands
```

## Home

`onctl` opens on Home: a tile per view -- `:repos`, `:runs`, `:backlog`,
`:vms` and `:settings` -- each with a live count. `enter` on a tile opens the
view; `esc` from a view comes back to Home, and `esc` on Home stays there;
`q` quits. The runs aren't polled until `:runs` is
opened, so a session that only looks at VMs never connects to a box.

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

| Key | Means | Repos: a repo | Repos: a project | Runs | Backlog | VMs |
|---|---|---|---|---|---|---|
| `enter` | open | details | details | attach | details | shell, as `s` |
| `n` | new | a task on it | a task on it | a run | a task | a VM (the create form) |
| `a` | agent | on a box (asks which) | on a box, every repository | | | on the VM |
| `s` | shell | | | | | `onctl ssh` |
| `u` | use | its project active | make it the active project | | | |
| `p` | pause / resume | | | | | pause a running VM (asks), resume a paused one |
| `m` | merge | | | | a ready PR (asks) | |
| `P` | push + PR | | | push, `gh pr create` | | |
| `o` | open PR | | | in the browser | in the browser | |
| `y` | JSON | raw | raw | | raw | raw |
| `ctrl-d` | delete | | | the run's box (asks) | cancel the task (asks) | destroy (asks) |

`→` and `←` open and close a project's group in Repos.

`d` describes a VM (on VMs `enter` is the shell). Everywhere: `/` filters,
`:` goes to a table, `?` is help, `R` refreshes, `esc` goes back, `q` quits.
`onctl restart` has no key; it's the CLI's.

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
| `ctrl-d` | destroy it (`onctl destroy`), after asking |

![Describing a VM](/img/tui/describe.png)

Destroy asks first:

![The destroy confirmation](/img/tui/destroy.png)

## Views

`:` opens a command prompt, with `tab` completion: `:r` becomes
`:repos`, `tab` again `:runs`, and round (`shift-tab` back); the
candidates show at the bottom right. `:repos`, `:runs`, `:backlog` and
`:vms` switch view; words after one filter it (`:vms web`).
`:provider` opens the list of providers to switch to; `:provider hetzner`
switches without it. `:help` and `:q` are the rest.

The provider's images and sizes, the ones `--image` and `--type` take, are
`onctl images` and `onctl sizes`; the create form (`n`) offers them too.

- `:repos` lists the GitHub repositories `gh`'s account can reach, with
  your projects as their groups. A project is a repository named
  `<name>-project`, confirmed by its `project.yaml` (see
  [Working on a project](./agent#working-on-a-project)); its row heads the
  repositories it names, and the repositories in no project come last,
  newest push first. `→` opens a group, `←` closes it; only the active
  project's is open at the start. `/` looks inside closed groups too. With
  no projects it's a flat list.

  On a repository, `enter` shows its details. `a` runs
  `onctl agent --repo owner/name`: a box on this provider with the
  repository cloned and the agent attached. It asks which box first: `n`, a
  new one (`<name>-<word>-<word>-<id>`), so two pieces of work on a
  repository never share a box, kept when the agent exits for `:vms` to
  pause or destroy; or `r`, the repository's own box, `claude-<name>`, which
  later `a`s come back to. `n` queues a task on it.

  On a project, `enter` shows its repositories and which notes are out of
  date: code under them changed since they were checked, or there are none
  yet. `u` makes it the active project, marked `●` and shown on the header
  (`onctl project use` sets the same), and `:backlog` the project's
  backlog; `u` on it again makes none active. `a` starts the agent on a box
  with all of the project's repositories cloned, asking for a new box or
  the project's own, `claude-<name>-project`. `n` queues a task on the
  project's backlog, active or not, asking which of its repositories first.

![The GitHub repos view](/img/tui/repos.png)

- `:backlog` is `onctl backlog`: the open items of every repository, with
  each one's state, last run, pull request and note. `n` asks for a task on
  one of the active project's repositories (asking which), or with no
  active project on the one you pick in `:repos` (`enter`); `enter` shows an item
  with its runs, `m` merges a ready one at the commit CI passed on (asking
  first), `ctrl-d` cancels it (asking first), and `o` opens its pull
  request. onctl keeps the list; nothing here works the tasks on its own.
  It's listed when it opens, after an action, on `R`, and every minute
  while it shows.
- `:settings` shows where boxes are made and what runs on them: the
  provider, the agent (Claude Code or OpenCode), your own LLM server and
  model, whether the API key (`ONCTL_LLM_API_KEY`) is set, the network
  (direct, or `proxy` through the host's sandbox-proxy), the agent's binary
  and the rules (harness). Each row says where its value comes from: a
  flag beats an environment variable, which beats the `agent:` section of the
  `onctl.yaml` on the File row (see
  [Defaults in onctl.yaml](./agent#defaults-in-onctlyaml)). `enter` changes a
  row and writes it to that file, its comments kept. On the Provider row it
  opens the provider pick. The API key is never written.
- `:provider` lists the providers onctl knows. The current one is marked
  with where it came from (`-p`, `ONCTL_CLOUD`, or the saved pick), and the
  ones this host can't run are greyed with why (fc and ch need Linux, ac a
  Mac). `enter` switches the tui to that one. `:provider hetzner` switches
  directly. The pick sticks: the next `onctl`, and every command without `-p` or
  `ONCTL_CLOUD` (`onctl ls`, `onctl ssh`, ...), uses it too. On a
  machine with no `.onctl` directory yet it first offers to run `onctl init`
  (not for `boxes`, which needs no config).
- `R` refreshes now. VMs refresh on their own every 15 seconds; repos are
  listed when their view opens and on `R`.
