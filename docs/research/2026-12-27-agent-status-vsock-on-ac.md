# Can an Apple container tell the Board its status over vsock?

Date: 2026-12-27. Question: does the agent-status stream over vsock,
built for `-p fc` (#1710, [agent-status-push.md](../plans/agent-status-push.md)),
work on `-p ac`, the Apple container provider?

**Answer: no, and it can't with Apple's `container` CLI as it is.** The
box side would work; the host has no way to reach the box's vsock port.
onctl already knows this in effect: it wires the stream only for the
Firecracker provider, so on ac the Board asks over ssh, as on every
provider but fc. `TestStatusStreamsOnlyOnFirecracker` (`cmd/runs_test.go`)
pins that down.

## How it was checked

Not on a Mac: this was read, not run. Sources:

- onctl at `5184e53`: `pkg/run/agentstatus.go`, `cmd/runs.go`,
  `pkg/controlplane/streams.go`, `pkg/cloud/fc.go`, `pkg/cloud/ac.go`.
- [apple/container](https://github.com/apple/container) at `bdd226e`
  (2026-12-23) and [apple/containerization](https://github.com/apple/containerization),
  main, both cloned and grepped for `vsock` and `dial`.
- `images/claude-agent/Dockerfile` in boxctl-io/boxctl-images, the image
  an ac box is made from.

## How the stream works on fc

1. Setting a session up runs `AgentStatusSetupScript` and then
   `StatusListenScript` on the box. The latter starts
   `socat VSOCK-LISTEN:1025,fork EXEC:onctl-status-watch` if the box
   has `socat` and a virtio device `0x0013` (virtio-vsock) in
   `/sys/bus/virtio/devices`.
2. The Board, on `-p fc`, keeps one `controlplane.Streams` entry per box.
   To open a stream it calls `ProviderFC.DialGuest`, which connects to
   the microVM's host-side vsock Unix socket and sends `CONNECT 1025`.
3. The box answers with `StatusScript`'s output, again within a second
   of a change and every 15 seconds regardless.

Step 2 is the part that needs the host to reach into the guest.

## What an Apple container has

| Piece | On ac | Evidence |
|---|---|---|
| virtio-vsock device in the VM | yes | Containerization's `Vminitd.port = 1024`: vminitd itself is reached over vsock. Ports from `0x1000_0000` up are handed out per container (`VsockPortAllocator`). |
| `/sys` visible in the container | yes | `LinuxContainer.swift` mounts `sysfs` at `/sys` by default, so the `0x0013` check passes. |
| `socat` | yes | the claude-agent Dockerfile installs it (for `boxctl-status`'s vsock use, the other way). |
| A host-side way to dial a guest port | **no, not from a CLI** | see below. |

So `StatusListenScript` would start the listener on 1025 inside an
Apple container, and nothing would ever connect to it. Harmless: one
idle `socat`. Port 1025 collides with nothing of Apple's (1024 and the
`0x1000_0000` range).

## Why the host can't get in

- The `container` CLI (`Sources/ContainerCommands`) has `exec`, `logs`,
  `cp`, `inspect`, ... and no command that dials a guest vsock port.
- The API server does have the route. `XPCRoute.containerDial` is served
  by `ContainersHarness.dial`, and `ContainerClient.dial(id:port:)`
  returns a `FileHandle` for it. Its only caller is `container build`,
  which dials buildkit inside the builder VM on port 8088
  (`BuildOptions+LinuxBuild.swift`).
- That client is Swift talking XPC to `com.apple.container.apiserver`.
  Nothing a Go program can open as a socket or a pipe.

Network is no substitute either: the stream's point is to need no ssh
and no port on the box, and a TCP listener on the container's IP would
be just another port to secure.

## What it would take

A small Swift helper, or a `container` plugin (Apple's plugin system in
`Sources/ContainerPlugin` is for exactly this kind of CLI extension),
that calls `ContainerClient.dial(id:port:)` and bridges the returned
file descriptor to stdio or a Unix socket. onctl's ac provider would then
get a `DialGuest` of its own, running that helper, and `statusStreams()`
in `cmd/runs.go` would return a `Streams` for ac too.

Until then: on ac the Board asks over ssh every tick, as before. Not
built here; recorded in the plan's "Not now".

## Side note on the test suite here

Two tests fail on the box this was checked from, with or without this
change, for reasons of the box rather than the code:
`TestPopulateOnctlEnv_ErrorWritingFile` (runs as root, which ignores a
read-only directory) and `pkg/run`'s `TestProjectCheck` (herdr is
installed on the box).
