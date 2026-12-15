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

`onctl` opens on Home: a tile per view -- `:repos`, `:projects`, `:runs`,
`:backlog` and `:vms` -- each with a live count. `enter` on a tile opens the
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

| Key | Means | Repos | Projects | Runs | Backlog | VMs |
|---|---|---|---|---|---|---|
| `enter` | open | details | details | attach | details | shell, as `s` |
| `n` | new | a task on it | a task on it | a run | a task | a VM (the create form) |
| `a` | agent | on a box (asks which) | on a box, every repository | | | on the VM |
| `s` | shell | | | | | `onctl ssh` |
| `u` | use | make it the active repo | make it the active project | | | |
| `p` | pause / resume | | | | | pause a running VM (asks), resume a paused one |
| `m` | merge | | | | a ready PR (asks) | |
| `r` | redo | | | | ask for changes on its PR | |
| `P` | push + PR | | | push, `gh pr create` | | |
| `o` | open PR | | | in the browser | in the browser | |
| `y` | JSON | raw | raw | | raw | raw |
| `ctrl-d` | delete | | | the run's box (asks) | cancel the task (asks) | destroy (asks) |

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

`:` opens a command prompt, with `tab` completion: `:pro` becomes
`:projects`, `tab` again `:provider`, and round (`shift-tab` back); the
candidates show at the bottom right. `:repos`, `:projects`, `:runs`,
`:backlog` and `:vms` switch view; words after one filter it (`:vms web`).
`:provider` opens the list of providers to switch to; `:provider hetzner`
switches without it. `:help` and `:q` are the rest.

The provider's images and sizes, the ones `--image` and `--type` take, are
`onctl images` and `onctl sizes`; the create form (`n`) offers them too.

- `:repos` lists the GitHub repositories `gh`'s account can reach, newest
  push first; `enter` shows one's details. `a` runs
  `onctl agent --repo owner/name`: a box on this provider with the
  repository cloned and the agent attached. It asks which box first: `n`, a
  new one (`<name>-<word>-<word>-<id>`), so two pieces of work on a
  repository never share a box, kept when the agent exits for `:vms` to
  pause or destroy; or `r`, the repository's own box, `claude-<name>`, which
  later `a`s come back to. `u` makes it the active repo, the one `n` on
  `:runs` and `:backlog` works on; `n` queues a task on it.

![The GitHub repos view](/img/tui/repos.png)

- `:projects` lists your projects: the repositories named `<name>-project`
  that `gh`'s account can reach, each confirmed by its `project.yaml` (see
  [Working on a project](./agent#working-on-a-project)). `enter` shows its
  repositories and which notes are out of date: code under them changed
  since they were checked, or there are none yet. `u` makes it the active
  project, marked `●` and shown on the header (`onctl project use` sets the
  same), and `:backlog` the project's backlog; `u` on it again makes none
  active. `a` starts the agent on a box with all of the project's
  repositories cloned, asking for a new box or the project's own,
  `claude-<name>-project`. `n` queues a task on the project's backlog,
  active or not, asking which of its repositories first.
  The tui dispatches the backlog of every project made active on this
  machine, not only the active one, so switching leaves the other's moving.
  BACKLOG counts each project's open tasks (running, needing you, ready to
  merge) and says who dispatches it; `x` stops dispatching a project here
  (remembered; runs already on boxes carry on), and `x` again resumes it.

- `:backlog` is `onctl backlog`: the open items of every repository, in the
  order dispatch takes them, with each one's state, current run, pull
  request and note. `n` asks for a task on the active repo (or picks one in
  `:repos` first); `enter` shows an item with its runs, `m` merges a ready
  one at the commit CI passed on (asking first), `r` asks for changes on its
  pull request, `ctrl-d` cancels it (asking first), and `o` opens its pull
  request. The tui runs `onctl backlog dispatch`'s passes itself, in the
  background, for as long as it's open on boxes -- unless another process
  already does (a dispatch in a terminal, another tui): then it watches, and
  takes over once that one stops. The title says which (`dispatching here`,
  `dispatching elsewhere`), `l` shows what the passes did, and what they do
  is flashed as they do it. They need Claude's login (`onctl agent login`)
  and the GitHub token runs keep on their boxes: `ONCTL_GITHUB_TOKEN`, else
  the one git pushes to github.com with (its credential helper's -- gh's,
  the macOS Keychain's, libsecret's, the store file's), so on macOS and
  Linux alike there's usually nothing to give. Without any, `:backlog` asks
  for it once (`t` asks again) and saves it in
  `~/.onctl/backlog/github-token` (mode 0600), for the next tui and
  dispatch. Quitting waits only for runs still being started; runs on boxes
  carry on. It's listed when it opens, after an action, on `R`, and every
  minute while it shows.
- `:provider` lists the clouds onctl knows, the current one marked; `enter`
  switches the tui to that one. `:provider hetzner` switches directly. The
  pick sticks: the next `onctl`, and every command without `-p` or
  `ONCTL_CLOUD` (`onctl ls`, `onctl ssh`, ...), uses it too. On a
  machine with no `.onctl` directory yet it first offers to run `onctl init`
  (not for `boxes`, which needs no config).
- `R` refreshes now. VMs refresh on their own every 15 seconds; repos are
  listed when their view opens and on `R`.
