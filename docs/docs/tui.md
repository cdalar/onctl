---
sidebar_position: 3
---
# Terminal UI

`onctl tui` is your VM list as a live, full-screen view laid out like
[k9s](https://k9scli.io): a header with the provider, VM counts and the
current view's hotkeys, one table, and a crumbs line. It refreshes every 15
seconds, and every action in it runs the matching `onctl` command.

```bash
onctl                    # the home screen: the VMs and the agents; onctl --help for the commands
onctl tui                # the VMs side (the current provider: -p, ONCTL_CLOUD, or the one last picked; without one, pick from the providers list)
onctl tui -p hetzner
```

## Two sides: VMs and agents

Bare `onctl` opens on a home screen with two tiles: the
**VMs** (`:vms`, `:images`, `:sizes`, `:providers`) and the **agents**
(`:runs`, `:backlog`, `:projects`, `:repos`), each with a live summary. `enter` opens a side's own home,
a tile per view with its count; `enter` on a tile opens the view. `esc` from a
view goes back to its side's home, and `esc` there goes up to the split
(`:home` from anywhere). `ctrl-t` switches sides from anywhere, and each side
stays where you left it. A view of the other side at the `:` prompt (`:runs`
from the VMs) switches to that side. Nothing on the agents side is polled
until `:runs` is opened, so a session that only looks at VMs never connects to
a box.

![onctl tui: the VMs view](/img/tui/vms.png)

The screenshots on this page are the real view rendered against sample
Hetzner data, so the keys, columns and colours are what the command draws.

## Moving around

`j`/`k` or the arrows move the cursor, `g`/`G` jump to the top and bottom,
`ctrl-f`/`ctrl-b` page. `shift` + a column's letter sorts by that column, and
again the other way. `esc` goes back a page; `ctrl-c` or `:q` quits.

`?` lists every key for the view you're in:

![The help page](/img/tui/help.png)

## Filtering

`/` opens a filter prompt; the rows narrow as you type, and `esc` clears it.
In the VMs view, `0`, `1` and `2` show all VMs, the running ones or the
paused ones (the two sections of `onctl ls`).

![Filtering the VMs view](/img/tui/filter.png)

## Working on a VM

With the cursor on a VM:

| | |
|---|---|
| `s` | open a terminal on it (`onctl ssh`) |
| `a` | run Claude Code on it (`onctl claude --box <vm>`, see [Claude Code on a box](./claude)) |
| `d` or `enter` | describe it; `y` for its JSON |
| `c` | create a VM: a form asks name, image and type, then runs `onctl create` |
| `p` | pause it (`onctl pause`), after asking |
| `r` | resume it (`onctl resume`) |
| `t` | restart it from its own disk (`onctl restart`), after asking; `fc` only |
| `ctrl-d` | destroy it (`onctl destroy`), after asking |

![Describing a VM](/img/tui/describe.png)

Destroy asks first:

![The destroy confirmation](/img/tui/destroy.png)

## Views

`:` opens a command prompt, with `tab` completion: `:pro` becomes
`:projects`, `tab` again `:providers`, and round (`shift-tab` back); the
candidates show at the bottom right. `:pj` is `:projects`, `:pv` `:providers`. `:vms`, `:images`, `:sizes`, `:runs`, `:backlog`, `:projects` and `:repos` switch view;
`:vms web` switches and filters in one go. `:home` is the split, `:agents` the
agents' home.

- `:images` lists the provider's OS images, the ones `--image` takes. `c` on
  a row creates a VM from it. On `fc`, `b` builds one from a Dockerfile or a
  container image: a form asks where it comes from and its name, then runs
  [`onctl images build`](./getting-started#build-a-firecracker-image).
- `:sizes` lists the sizes `--type` takes, with vCPUs, memory, disk and,
  where the provider publishes them, prices. `c` on a row creates a VM of
  that size.

![The sizes view](/img/tui/sizes.png)

- `:repos` lists the GitHub repositories `gh`'s account can reach, newest
  push first. `enter` on one runs `onctl claude --repo owner/name`: a box on
  this provider with the repository cloned and Claude Code attached. It asks
  which box first: `n`, a new one (`<name>-<word>-<word>-<id>`), so two
  pieces of work on a repository never share a box, kept when Claude exits
  for `:vms` to pause or destroy; or `r`, the repository's own box,
  `claude-<name>`, which later enters come back to.

![The GitHub repos view](/img/tui/repos.png)

- `:projects` lists your projects: the repositories named `<name>-project`
  that `gh`'s account can reach, each confirmed by its `project.yaml` (see
  [Working on a project](./claude#working-on-a-project)). `enter` makes one
  the active project, marked `●` and shown on the header (`onctl project use`
  sets the same); `enter` on it again makes none active. With a project
  active, `:repos` lists only its repositories, and `0` there shows all of
  them, and `:backlog` is the project's backlog. `a` starts Claude on a box
  with all of the project's repositories cloned, asking for a new box or the
  project's own, `claude-<name>-project`.
  The tui dispatches the backlog of every project made active on this
  machine, not only the active one, so switching leaves the other's moving.
  BACKLOG counts each project's open tasks (running, needing you, ready to
  merge) and says who dispatches it; `x` stops dispatching a project here
  (remembered; runs already on boxes carry on), and `x` again resumes it.
  `r` is a run and `b` a backlog task on the project, asking which of its
  repositories first: a run gets the project's notes on its box, and a task
  goes on that project's backlog, active or not. `d` shows its repositories
  and which notes are out of date: code under them changed since they were
  checked, or there are none yet.

- `:backlog` is `onctl backlog`: the open items in the order dispatch takes
  them, with each one's state, current run, pull request and note. `n` picks a
  repository in `:repos` and asks for a task to queue; `enter` shows an item
  with its runs, `m` merges a ready one at the commit CI passed on (asking
  first), `c` asks for changes on its pull request, `x` cancels it (asking
  first), `r` retries one that needs you, and `o` opens its pull request. The
  tui runs `onctl backlog dispatch`'s passes itself, in the background, for as
  long as it's open on boxes -- unless another process already does (a
  dispatch in a terminal, another tui): then it watches, and takes over once
  that one stops. The title says which (`dispatching here`, `dispatching
  elsewhere`), `l` shows what the passes did, and what they do is flashed as
  they do it. They need Claude's login (`onctl claude login`) and the GitHub
  token runs keep on their boxes: `ONCTL_GITHUB_TOKEN`, else the one git
  pushes to github.com with (its credential helper's -- gh's, the macOS
  Keychain's, libsecret's, the store file's), so on macOS and Linux alike
  there's usually nothing to give. Without any, `:backlog` asks for it once
  (`t` asks again) and saves it in `~/.onctl/backlog/github-token` (mode
  0600), for the next tui and dispatch.
  Quitting waits only for runs still being started; runs on boxes carry on.
  It's listed when it opens, after an action, on `R`, and every minute while
  it shows.
- `:provider` lists the clouds onctl knows, the current one marked; `enter`
  switches the tui to that one. `:provider hetzner` switches directly. The
  pick sticks: the next `onctl`, and every command without `-p` or
  `ONCTL_CLOUD` (`onctl ls`, `onctl ssh`, ...), uses it too. On a
  machine with no `.onctl` directory yet it first offers to run `onctl init`
  (not for `boxes`, which needs no config).
- `:create`, `:ssh <vm>` and `:claude [vm]` are the key actions as commands.
- `R` refreshes now. VMs refresh on their own every 15 seconds; images,
  sizes and repos are listed when their view opens and on `R`.

## Every key

```
:vms :images :sizes :runs :backlog :projects :repos   switch view (also :home, :agents, :q, :help, :create)
ctrl-t       switch between the VMs and the agents
esc          back; on a side's home, up to the split
:provider [name]      switch cloud provider (a list to pick from without a name)
:claude [vm]          run Claude Code on a VM (onctl claude --box vm; the project's box without one)
/text        filter the rows; esc clears
j/k, arrows  move; g/G top/bottom; shift+letter sorts by that column
enter, d     describe the VM; y its JSON
s            open a terminal on the VM (onctl ssh)
a            run Claude Code on the VM (onctl claude --box vm)
enter        in :repos (your GitHub repos, newest push first, from gh), start Claude
             on a box of this provider with the repo cloned (onctl claude --repo)
in :backlog  n new task, enter details, m merge, c ask for changes, x cancel,
             r retry, o open the PR, l what dispatch did, t the GitHub token
             (the tui runs dispatch's passes while it's open on boxes)
c            create a VM (name, image and type are asked; runs onctl create)
b            in :images, build one from a Dockerfile or a container image (fc only;
             runs onctl images build)
p / r        pause (asks first) / resume
t            restart the VM from its disk (fc only; asks first)
ctrl-d       destroy the VM (asks first)
0 / 1 / 2    all VMs / running only / paused only
esc          back; ctrl-c or :q quits
```
