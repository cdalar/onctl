# pkg/run: the run itself

The last part of `pkg/run` (control-plane plan, step 4, decision 8): the
code that takes a project here to a running agent on a box. Today it's
`runClaude` and the functions it calls in onctl's `cmd`, and a larger,
diverged copy in boxctl-cli's `cmd`. This plan proposes its API, so both
CLIs can call one package. Merged so far (#1373 to #1380): everything
that already took its inputs as parameters.

## What's left in cmd

| onctl `cmd` | What it does | Reads |
|---|---|---|
| `runClaude` (161 lines) | the whole run, in order | ~20 `--flag` globals |
| `openClaudeBox` | finds or makes the box, checks the project there | `--box`, the provider |
| `connectClaudeBox` / `ensureClaudeBox` | a boxes box: resume or create, idle TTL, authorize onctl's key | the boxes API client |
| `connectClaudeVM` / `ensureClaudeVM` | any other provider: create or resume a VM, wait for ssh, let root in | `cmd`'s global `provider`, viper |
| `startSession`, `sessionRunning`, `useBoxMux` | the multiplexer session | the global `mux` |
| `saveBoxWork`, `discardBox`, `end` | an ephemeral run: fetch its work, delete its box | `--keep`, `--detach` |
| `runRepo` | `--repo`: clone a GitHub repository on a new box | `--repo`, `--github` |

The problem isn't size, it's inputs. Every one of these reads the
command's flags or `cmd`'s selected provider directly, so none can be
called from another program.

## How boxctl-cli's copy differs

boxctl-cli has gone further, and the package should start from its
shape, not onctl's:

- **Agents.** `boxAgent` (name, installer, binary, default multiplexer,
  prompt flag): Claude today, others later. Box names are
  `<agent>-<project slug>`.
- **Harnesses and models.** Managed rules and config applied to the box
  before the session (`claudeharness.go`, `claudemodel.go`).
- **A split run.** `openSession` (box and project), `prepareSession`
  (worktree, identity, config, token) and `startSession`, with the
  agent's own setup running in parallel with the project copy
  (`alongside`).
- **Project check.** It names the other project a box holds
  (`"other <dir>"`), and knows box-only projects (`--repo` clones in
  `/root`).
- **Image choice.** Picked from the project's stack (`imageFor`).
- **Boxes only.** There's no VM path. onctl's is the only one.

## Proposal

### Where a box comes from: `Boxes`

```go
// Boxes is where a run's box comes from: the boxes service, or any
// provider through pkg/box.
type Boxes interface {
	// Open finds name, resuming it if it's paused, or makes it when create
	// is set, and returns root ssh to it with created reporting whether it
	// was made now.
	Open(ctx context.Context, name string, spec BoxSpec, create bool) (ssh *SSH, created bool, err error)
	Destroy(ctx context.Context, name string) error
	List(ctx context.Context) ([]BoxInfo, error) // name, state
}

type BoxSpec struct {
	Image, Size string
	IdleTTL     time.Duration // boxes only; 0 keeps the service's
}

func ServiceBoxes(apiURL, token string, readyTimeout time.Duration) Boxes  // ssh-proxy, EnsureKey/AuthorizeKey
// in pkg/run/vm: pkg/box Create/Resume, WaitForSSH, RootLoginScript
type vm.Boxes struct{ Client *box.Client; User, PublicKey, PrivateKey string; ... }
```

`ServiceBoxes` takes the API's URL and token, not a client: the client
is `internal/providerboxes`, which boxctl-cli can't import. A VM's `Boxes` is in `pkg/run/vm`, not `pkg/run`: it
needs `pkg/box`, which links every provider's SDK, and boxctl-cli only
talks to the service (#1387; a test keeps `pkg/run` free of them). This replaces
`onBoxes()` and `cmd`'s global `provider`. The CLI picks
one from `-p`, and boxctl-cli always uses `ServiceBoxes`.

### What a run is: `Options`

```go
type Options struct {
	Dir      string // the project here ("" with Repo)
	Repo     string // owner/name to clone on the box instead (--repo)
	Box      string // "" for BoxName(Dir)
	Spec     BoxSpec
	Workspace, Branch string
	Agent    *Agent       // from boxctl-cli's boxAgent; Claude by default
	Mux      Multiplexer  // nil: the box's, else herdr
	GitHub   GitHubMode   // Forward, Store, Off
	GitHubToken func() (string, error) // for Store: the CLI's prompt or env
	Env, APIKey string    // the agent's credentials, from the CLI's --claude-auth
	Handoff  string       // a session to resume (its transcript is copied)
	Prompt   string
	Args     []string     // passed to the agent
	Detach, Ephemeral bool
	Progress io.Writer    // the lines the CLI prints today
	Terminal cloud.Stdio  // for the attach
}
```

### The run: three steps, as boxctl-cli has them

```go
func Open(ctx context.Context, b Boxes, o Options) (*Session, error) // box, project, multiplexer
func (s *Session) Prepare(ctx context.Context) error                  // worktree, config, identity, token, handoff
func (s *Session) Start(ctx context.Context) error                    // start or attach; returns when detached or the agent exits
func (s *Session) End()                                               // ephemeral: fetch its work, then destroy the box
```

As built (#1385), `Options` also has `Create` (fetch, push and ls don't
make a box), `MuxSet` and `GitHubSet` (onctl treats an explicit flag
differently), `GitHubLog`, and the CLI's command names for hints:
`Command`, `Destroy`, `AttachHint`, `LoginHint`.

`runClaude` becomes flag parsing into `Options`, then
`Open`/`Prepare`/`Start`/`End`. boxctl-cli runs its harness between
`Prepare` and `Start` until harnesses move too.

### Stays in the CLIs

- Flags, their defaults and validation messages.
- Policy that differs per CLI:
  - onctl: `goImage` and `vmClaudeImage`
  - boxctl-cli: `imageFor`
  Each passes the result in `Spec`.
- Prompts: the `--github store` token, `onctl claude login`.
- `--claude-auth`: the CLI turns it into `Env` and `APIKey`.
- Hints that name commands (`onctl claude --box …`, `boxctl …`).

## Steps

1. `Boxes` with `ServiceBoxes` and `VMBoxes`, moving `connectClaudeBox`,
   `ensureClaudeBox`, `connectClaudeVM`, `ensureClaudeVM`,
   `resumeClaudeVM` and `waitSSH`. `openClaudeBox` calls it.
2. `Agent`, from boxctl-cli's `boxAgent`, with Claude as the only one.
   The setup script takes the agent.
3. `Options`, `Session`, `Open`/`Prepare`/`Start`/`End`. `runClaude` and
   `runRepo` call them, and the ephemeral flow moves in.
4. boxctl-cli imports `pkg/run` and drops its copies, one file at a
   time. It brings its differences into the package first (the
   project check's `other`, box-only projects, parallel setup), each as
   an onctl PR.

Each step is one PR with no behaviour change, checked the same way as
#1373 to #1380: the test count, unchanged script strings, and lint.

## Decided

- **The default multiplexer is herdr**, as boxctl-cli's is (#1382).
  `Options.Mux` nil means the box's, else herdr.
- **Agents and harnesses live in `pkg/run`**, not a separate
  `pkg/agent`, until a second agent exists.
- **`VMBoxes` lets root in on every provider**, as onctl does now: the
  box-side scripts all assume root.

## Status (2026-11-29): done

All four steps are merged, and onctl v0.1.38 has them.

- onctl: #1383–#1397, #1400, #1406–#1410. The last three added what
  boxctl-cli's run needed: `Options.Configure` (its harness),
  `Options.NewSession` (its model), `Session.Created`, several
  repositories side by side in `/root/workspace` (`Options.Repos`), and
  a pull request's branch (`Options.BranchExists`).
- boxctl-cli: #210–#220. Every `boxctl claude` run, `fetch`, `push` and
  `ls` goes through `run.Session` on `claudeBoxes`, its own `Boxes`.
  Only the unattended `--task` runner starts on its own, on the
  session's box, as planned below.
- The three conflicts went as recommended: onctl's herdr stop,
  boxctl's tmux fallback with onctl's strict `--mux`, and a failed
  `--github store` is an error.

## Step 4 in detail (compared 2026-11-29)

Steps 1-3 are merged (#1383, #1384, #1385), and #1387 keeps the
provider SDKs out of `pkg/run`. Comparing boxctl-cli's `cmd` with
`pkg/run` function by function found three kinds of work.

**Parameters.** `pkg/run` hardcodes onctl's names where boxctl-cli has
its own:

- the key `~/.onctl/claude/id_ed25519` (boxctl's is shared with the
  Claude Code plugin, so its path must stay)
- the control sockets `~/.onctl/claude/cm-%C`
- the Keychain service `onctl-claude-oauth-token`
- the branch prefix `onctl/`
- the wip fallback identity `onctl`
- the ssh-proxy argv: boxctl's is `ssh-proxy --running [--api-url]`
- "onctl claude" in a few errors
- the session and box prefix `claude` / `claude-`, and herdr's
  `integration install claude`: boxctl takes these from the agent's name

The box-side paths (`/root/.boxctl`, `/run/boxctl`, `refs/boxctl/wip`)
are already the same.

**boxctl-cli behaviours to bring into `pkg/run`**, one onctl PR each:

- the copy's progress bar and size, `checkCopy` (a non-git directory
  needs `--force`; at most 1 GiB)
- the Claude config copy skipping `node_modules`/`.git` and following
  CLAUDE.md `@imports`
- `shellAfter`, the `--continue` retry
- herdr's onboarding off, and its fixed server launch redirect
- the setup script's `~/.bashrc` PATH line
- reconnecting after a dropped attach
- parallel setup (`alongside`)
- labels at create
- a box-only project with `--box`
- keeping an attended `--repo` box with unpushed work

**Stays in boxctl-cli:**

- run status: server labels and status.json over vsock, against onctl's
  ssh polling. The two designs don't swap.
- goals (`--task`/`--issue`), `--pr`, harnesses, model/effort,
  backlog, dashboard, the tui
- boxctl-cli implements `Boxes` with its own boxes client, for its
  labels.

**Conflicts to decide** (each side does it differently):

1. herdr's stop: boxctl stops the server whenever an attached session
   ends; onctl stops it only for an ephemeral run, and not when the box
   is kept.
2. The multiplexer on a box with no record: boxctl attaches to a tmux
   session if one is running; onctl uses the default. With `--mux`,
   boxctl refuses only when this workspace runs in the other
   multiplexer; onctl refuses when any session does.
3. A failed `--github store`: a warning in boxctl, and an error in onctl.
