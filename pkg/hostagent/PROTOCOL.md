# Host agent protocol

The contract between `onctl host-agent` (this package) and a control plane.
Two control planes implement the server side, each in its own code:

| Control plane | Server code | Hosts |
|---|---|---|
| boxctl | `boxctl-io/boxctl` `server/internal/vm/agent.go` | aimax |
| onctl-runners | `cdalar/onctl-runners` `controller/hostagent.go` | fc-hel1-01 |

A change here is a change to both. Add new behaviour behind a capability (see
below), so a server only uses it once the host says it can.

## Transport

HTTPS. Every request carries `Authorization: Bearer <AGENT_TOKEN>`. The
server keeps only the token's sha256. `{name}` is the host's `HOST_NAME`.

| Request | Body | Reply |
|---|---|---|
| `POST /hosts/{name}/register` | `Facts` | `204`. Anything else: retry every 5s |
| `POST /hosts/{name}/heartbeat` | `Facts` | ignored. Sent every `HEARTBEAT_INTERVAL_SECONDS` (15) |
| `POST /hosts/{name}/vms-report` | the VMs, as `onctl ls -o json` prints them | ignored. Sent every `VMS_REPORT_INTERVAL_SECONDS` (5) and after every job. `0` never sends it |
| `GET /hosts/{name}/jobs/next` | none | `200` with a `Job`, or `204` when none is waiting. A long-poll; it also counts as contact |
| `POST /hosts/{name}/jobs/{id}/result` | `Result` | `{"abandoned": bool}` (optional) |

## Facts

The host describes itself: memory, swap, CPU threads, load, uptime, state-dir
disk, KVM, its working providers, labels, images, image generations and
`capabilities`. See `Facts` in `facts.go` for the JSON. A server that doesn't
use some fields ignores them; onctl-runners reads only `version`.

## Jobs

A `Job` is one of two kinds:

- **Command line**: `bin`, `args`, `env`, `cpuset`. The agent runs it, pinned
  with `taskset -c` when `cpuset` is set. Its `Result` is the combined
  stdout and stderr as `output` (base64), and `error` = `"exit status N"`
  when it failed. Every agent takes these.
- **Typed**: `op` with that op's fields (`provider`, `name`, `vm`, `template`,
  `vars`, `command`, `hot`, `kernel_image`), run through `pkg/box`. The
  `Result` adds `vm` (create, resume, restart), `vms` (list) and `exit_code`
  (exec). Only sent to a host whose facts list `typed-jobs`. The ops are the
  `Op*` constants in `typed.go`.

Jobs for the same VM run in the order claimed: for a command line, the VM
named by `create -n`, or the first argument of `destroy`, `pause`, `resume`,
`restart` and `ssh`; for a typed job, `name` or `vm.Name`. Other jobs run
side by side, at most `MAX_CONCURRENT_JOBS` (4) at once. A job that has
started always finishes and reports, even if the agent is stopping.

## Abandoned jobs

If the result's reply says `{"abandoned": true}`, the server has stopped
waiting for that job. When the job was a create that succeeded, the agent
destroys the VM it made, because nobody tracks it.

- **boxctl** says so only for a job it handed out and then gave up on. After
  a restart it marks nothing, so a deploy in the middle of a create doesn't
  destroy the box.
- **onctl-runners** also says so for a job ID it doesn't know. Its runner VMs
  are disposable.

## Capabilities

| Capability | Meaning |
|---|---|
| `typed-jobs` | takes typed jobs |
| `image-generations` | keeps the version of an image it replaces (`image_generations`) |
| `ingress` | runs boxctl's ingress sync (`boxctl-frpc` and `boxctl-ingress-sync.sh` installed) |
| `disk-grow` | grows a VM's disk (`boxctl-grow-disk.sh` installed) |

## How each control plane uses it

| | boxctl | onctl-runners |
|---|---|---|
| Facts | scheduling and `GET /hosts` | version only |
| VM report | required (its VM list comes from it) | not implemented: `VMS_REPORT_INTERVAL_SECONDS=0` in the unit |
| Jobs | typed when `typed-jobs`, else command lines; also scripts (ingress sync, disk grow, image fetch) | command lines: `onctl create -a /root/github-runner-jit.sh -e ...`, `onctl destroy -f`, with `ONCTL_CLOUD=fc` in `env` |
| Unit | `boxctl-hostd.service` | `onctl-host-agent.service` |
| onctl on the host | edge | latest release |
