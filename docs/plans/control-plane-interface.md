# Step 3: the control plane interface

Status: decided (see the end); being built. Step 3 of [control-plane.md](control-plane.md):
one Go interface, `pkg/controlplane`, with a local implementation in the
same process and a remote one over the server, which the CLI and tui use
instead of reaching boxes directly.

## What's there (compared 2026-11-29)

Checked at onctl `a4f5752` (v0.1.38), boxctl-cli `889502b` and the
boxctl server at `f572ac1`.

- **Boxes are already local or remote.** `pkg/box.Client` does
  everything to a box over any provider, and `-p boxes` (after
  `onctl login`) is the server's `/api/vms`. The CLI and the tui go
  through `boxClient()`. For the box lifecycle the plan's "Local over
  pkg/box, Remote over /api/vms" exists, as a provider.
- **What the server has beyond a provider doesn't fit one.** Labels, the
  idle TTL, keep, backups, ingress, usage and run status are the
  server's; a cloud provider has no counterpart. boxctl-cli's server
  client (`internal/client`, 26 API calls, about 1,100 lines) has them
  all. onctl's (`internal/providerboxes`, 11) is a port of an older
  copy, with no labels and no run status. Step 5, the boxctl CLI as a
  thin wrapper of onctl, needs the full one in onctl.
- **Runs are found two ways.**
  - onctl (`pkg/run/runs.go`, the tui's `:runs`): polls each box over
    ssh for herdr's agent status, the project and the PR. On a provider
    other than boxes only the boxes in `~/.onctl/agents.json` (those
    `onctl claude` started) are polled.
  - boxctl-cli (`claude ls`, `runs`, the tui's Board): the server's
    labels on each box (`boxctl.run`, `.project`, `.branch`, `.pr`,
    `.issue`, the model) and the status the box reports to its host
    over vsock (`run_status`). No ssh, so it works on a paused box.
- **There are no tasks yet.** Step 4 makes them the forge's issues, with
  no store of their own (decision 4).
- **`pkg/run.Boxes`** (Open, Destroy, List) is already a local/remote
  interface for what one run needs: `vm.Boxes` (any provider),
  `ServiceBoxes` (the server) and boxctl-cli's `claudeBoxes`.

## Proposal

1. **`pkg/controlplane` has Boxes and Runs now; Tasks come with step 4.**
   Tasks are forge issues, so their interface is written with
   `pkg/forge`, not ahead of it.

2. **Boxes** is what a CLI shows and does: List, Get, Create (with
   labels), Destroy, Pause, Resume, Exec, and a `run.Boxes` for a run.
   What only one side has is an optional interface, found by type
   assertion as `pkg/cloud` does for providers: labels, idle TTL and
   keep, backups, ingress.
   - **Local** wraps `pkg/box.Client`, any provider.
   - **Remote** wraps the server client.

3. **Runs** lists runs with their status, one source per side:
   - **Local**: today's ssh polling and registry.
   - **Remote**: the server's labels and `run_status`.

   A run on a remote box is never ssh-polled, and a local box needs no
   labels. Both give the same `Run` (box, repositories, branch, kind,
   status, PR), so the tui's `:runs` and boxctl's Board can show either.

4. **The server client moves into onctl as `pkg/boxesapi`**, exported:
   boxctl-cli's full client in place of `internal/providerboxes`.
   boxctl-cli imports it and its `internal/client` goes. The boxes
   provider and `ServiceBoxes` use it too.

5. **Choosing the side:** remote when `-p boxes` (logged in with
   `onctl login`), local otherwise, as the provider is chosen today. No
   new flag.

## Steps

Each one PR in onctl, then one in boxctl-cli where it applies.

1. `pkg/boxesapi`: boxctl-cli's client moved into onctl; `providerboxes`
   callers switched over. boxctl-cli imports it.
2. `pkg/controlplane` Boxes, Local and Remote; `onctl ls`, `create`,
   `destroy`, `pause`, `resume` and the tui's box views use it.
3. Runs, Local and Remote; the tui's `:runs` uses it, and boxctl-cli's
   `runs` and `claude ls`.

## Decided (2026-11-29)

- Tasks come with step 4, designed with `pkg/forge`; step 3 has Boxes
  and Runs.
- One run-status source per side: ssh polling for local boxes, the
  server's labels and `run_status` for remote ones. Building it showed
  that only an unattended run's box reports a status: an attended run
  (Claude in herdr, as `:runs` starts them) reports none, so on the
  server a running box that reports nothing is still asked over ssh.
  Everything else -- which boxes hold runs, paused ones, unattended
  runs' status -- comes from the server. It goes once attended runs
  report herdr's status too, which is box-side work. onctl's boxes runs
  carry the labels for this since #1414.
- Step 3.2 (Boxes) waits until step 5 needs it: onctl's box commands
  already reach both sides through `pkg/box`, so an interface in front of
  them would change nothing yet. Runs (3.3) came first.
- The server client is `pkg/boxesapi`, exported, and boxctl-cli imports
  it.
