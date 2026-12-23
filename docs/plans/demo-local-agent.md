# Demo: a feature for onctl, from the tui to the edge build

Status: plan, 2026-12-23. Not rehearsed yet; the times are guesses.

**What it shows:** a developer opens `onctl`, gives an agent a feature for
onctl itself, and ends with that feature running in their own `onctl`. The
agent works in a box on the developer's machine, not in their checkout. About
12 minutes, 5 of them the agent's.

It is the developer's version of [the on-prem demo](../DEMO.md): same product,
but started from the tui, on GitHub, with Claude Code.

## Choices

| | | Why |
| :-- | :-- | :-- |
| Provider | `ac` on the Mac (`fc` on a Linux host) | "local" means the box is on your machine: no cloud account, no cost |
| Agent | Claude Code, with the saved token | no `/login` in front of the audience |
| Repository | `cdalar/onctl` | the audience sees the tool change itself |
| Feature | `onctl board ls --state <todo\|working\|done>` | small, has a test, and you see it in the terminal at the end |
| "Deployed" | the edge build of `main`, installed with `onctl update --edge` | every merge publishes one; a `v*` release is a separate decision and not part of the demo |

The feature has to be one nobody has built. If it gets built before the demo,
pick another of the same size: one flag, one test, one line of docs.

## The day before

1. `container system start`, then `onctl -p ac agent --repo cdalar/onctl` once
   and exit, so the `claude-agent` image is on the disk. Destroy that box.
2. `onctl agent login`, so new boxes need no login.
3. `gh auth status`: the account must be able to push to `cdalar/onctl` and
   merge there.
4. In the tui: `:provider ac`, and check the header says Claude Code.
5. Clear the Board of old tasks (`ctrl-d`), so the demo's task is the only row.
6. Note the version: `onctl version`.
7. On `fc`, do all of this as root (`sudo -i`, then `onctl`), and the demo
   too. A Firecracker box needs root for its network devices and for
   `/opt/fc`. Root has its own `~/.onctl`, so its own Board, Claude login
   and `gh` login: steps 2, 3 and 5 are root's.
8. On `fc`, put the kernel and a root filesystem where onctl looks for them
   (`onctl images -p fc` has the URLs). `claude-agent-go` has Claude Code and
   Go in it:

   ```bash
   mkdir -p /opt/fc/images && cd /opt/fc/images
   url() { onctl images -p fc | awk -v n="$1" '$1 == n { print $NF }'; }
   curl -fsSL "$(url boxctl-kernel)" | zstd -d -o vmlinux
   curl -fsSL "$(url claude-agent-go)" | zstd -d -o rootfs.ext4
   ```

9. **Rehearse once, start to end.** Keep that pull request open and its box:
   they are the fallback. Close the pull request after the demo.

## The demo

One terminal. A browser on the repository's pull requests.

### 1. Open onctl (30 seconds)

```bash
onctl board ls --state todo    # unknown flag: the feature isn't there
onctl
```

Home: three tiles, Repos, Board, VMs. **Say:** the header shows where boxes
are made and which agent runs on them.

### 2. Write the task (1 minute)

`enter` on Board, `n`, pick `cdalar/onctl` in Repos with `enter`, then type:

> Add a `--state` flag to `onctl board ls` (and bare `onctl board`) that shows
> only the tasks in that state: todo, working or done. Another value is an
> error that names the three. Add tests, and a line in docs/docs/agent.md.
> Run `make test` and `make lint`, then open a pull request.

The Board has one row, `todo`. **Say:** a task is a repository and a
sentence, in one file on this machine. Nothing has started.

### 3. Start the agent (30 seconds)

`enter` on the task. onctl makes a box, clones the repository onto a new
`onctl/...` branch, starts Claude with the task as its first message, and
attaches.

**Say:** this is a new machine. My checkout isn't on it, and neither are my
ssh keys or my other repositories.

### 4. Watch, and leave (4 to 5 minutes)

Stay attached for the first minute: it reads `AGENTS.md` and `cmd/board.go`.
Then `ctrl-b q` to detach. The Board says `working`.

While it works, show that it is elsewhere:

- `:vms`, `x`: the box, under AI SESSIONS.
- Quit the tui, `git status` in your own checkout: nothing changed.
- `onctl` again, `:board`, `enter`: back with the agent, where it is now.

**Stay attached from here.** The box borrows your GitHub login only while
you are attached, and the agent needs it to push.

### 5. The pull request (2 minutes)

The agent pushes and opens a pull request. Detach; the Board row now has
the PR. `o` opens it in the browser.

Show the diff: the flag, the test, the docs line. Show the checks running.
**Say:** it is a pull request like any other. The same checks, the same
review, and I merge it, not the agent.

If you want a change, `enter` on the task and say so; it goes onto the same
pull request.

### 6. Merge (2 to 3 minutes, waiting for checks)

When the four required checks are green, merge in the browser. While
waiting, take questions, or show `onctl agent ls`.

### 7. Deployed (2 minutes)

The merge starts the `edge` workflow, which builds `main` and replaces the
edge release. When it is done:

```bash
onctl update --edge
onctl version                  # the merge's commit
onctl board ls --state working # the feature, in the onctl that built it
```

### 8. Tidy up (30 seconds)

```bash
onctl board done 1
```

Then `:vms`, `ctrl-d` on the box. **Say:** the box is gone, the work is in
`main`.

## If something goes wrong

| What you see | What to do |
| :-- | :-- |
| The task goes back to `todo` | The Board row says why. Usually the container system isn't started: `container system start`, then `enter` again. |
| `mkdir /opt/fc: permission denied` | On `fc`, onctl was started as a normal user. Start it as root. The task you added is on your own Board, not root's: add it again. |
| `open /opt/fc/images/rootfs.ext4: no such file` | The `fc` host has no images yet: the day before's step 8. |
| `Hostname ... already exists on the network` | An old box left its name behind. Kill `container-network-vmnet`, start the container system, `enter` again. |
| The agent asks a question | The Board says `waiting for you`. `enter`, answer it. This is worth showing, not hiding. |
| The push fails with no login | You were detached. `enter` to attach, and tell it to push again. |
| A check fails | `enter`, paste the failing line, let it fix it. If time is short, show the rehearsal's pull request. |
| The checks or the edge build are slow | Show the rehearsal's merged state: `onctl update --edge=<commit>` installs that commit's build. |
| The agent builds something else | Take the task off the Board, show the rehearsal's pull request and box. |

## What the demo shows is missing

These are steps where the developer leaves onctl. They are how the product is
today, and the demo should say so rather than hide them.

- **Merge is in the browser.** The Board opens the pull request and stops
  there, by design ([board-simple.md](board-simple.md)).
- **Nothing says the edge build is ready.** You watch the workflow, or try
  `onctl update --edge` until the commit matches.
- **`done` is command line only**, and the box is destroyed by hand in `:vms`.
- **Detached, the agent can't push**, unless the box was made with
  `--github store`, which the Board doesn't offer.
- **On `fc`, onctl has to run as root**, and says so only as a failed
  `mkdir`, after the task was written. Found on 2026-12-23, on the first try.
- **A new `fc` host has no images, and nothing gets them for you.** A
  task's box uses `fc.rootfsImage`, a file that isn't there, though the
  image it needs is published. Found on 2026-12-23, on the second try.
- **A box on `ac` is never paused when idle**; that is `fc` and `ch` only.

Fixing any of these is a separate plan. The first two are the ones an
audience will notice.

## To find out in the rehearsal

- Whether a Board task starts on `ac` as it does on `fc` (the Board has been
  used on `fc`).
- The real times: box start on `ac`, the agent's run, the checks, the edge
  build.
- Whether the agent runs `make lint` in the box, or the image lacks
  `golangci-lint`. If it does, take that out of the task and let the check do it.
- Whether the task's sentence is enough, or it must say more, as the on-prem
  demo's had to say how to run the tests.
