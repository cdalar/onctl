---
sidebar_position: 2
---
# Getting Started

## Install

```bash
curl -fsSL https://onctl.sh/get.sh | bash
```

That installs the latest release to `~/.local/bin` and sets up tab completion;
the [Onctl](./) page has the details, the edge build and Windows.

## Initialize

`onctl init` is required before using onctl. It always ensures a global
`~/.onctl` directory exists, and, if run interactively, asks whether to also
create a project-local `.onctl` in the current directory (its settings override
the global ones). Either way you end up with a directory that looks like this:

```
❯ tree
.onctl
└── onctl.yaml

1 directory, 1 file
```

`onctl.yaml` is the single source of truth for every configurable parameter
for every provider: global settings (`vm`, `ssh`, `actions`), then a section
each for `fc`, `ch` and `ac`, pre-filled with working defaults. Edit the
values you want to change; CLI flags (`onctl create --help`) still override
whatever is in this file.

## Pick a provider

Set `ONCTL_CLOUD`, or pass `-p`/`--provider` on any command:

```bash
export ONCTL_CLOUD=fc
# or, per command
onctl -p fc ls
```

| Provider | What it is | What it needs |
|---|---|---|
| `boxes` | hosted microVMs from [boxctl.io](https://boxctl.io), no cloud account and no host to run | `onctl login` once: it opens your browser for approval (`ONCTL_BOXES_TOKEN` overrides the saved token, for CI); see [Hosted boxes](./boxes) |
| `fc` | local [Firecracker](https://firecracker-microvm.github.io) microVMs | Linux with KVM, the `firecracker` binary, a kernel and rootfs image (`fc.kernelImage`, `fc.rootfsImage`) |
| `ch` | local [Cloud Hypervisor](https://github.com/cloud-hypervisor/cloud-hypervisor) microVMs | Linux with KVM, the `cloud-hypervisor` binary, a kernel and rootfs image (`ch.kernelImage`, `ch.rootfsImage`); no pause/resume yet |
| `ac` | local sandboxes on a Mac with [Apple container](https://github.com/apple/container): each a lightweight Linux VM on Virtualization.framework | macOS 26+, the `container` CLI and `container system start`; any OCI image via `--image` (default `ubuntu:24.04`), sshd set up on first boot; `pause`/`resume` are `container stop`/`start` |

:::note
With `ONCTL_CLOUD` unset and no `-p`, onctl uses the provider you last
picked in the [tui](tui.md) (saved in `~/.onctl/tui-provider`). Before
you've picked one, a provider has to be named.
:::

`ch` also boots **Windows guests** with `--ch-os windows` (UEFI); see
[TESTING-ch-windows.md](https://github.com/cdalar/onctl/blob/main/TESTING-ch-windows.md)
for preparing the base image. It hasn't been tried on real hardware yet.

## Create a VM

```
❯ onctl -p fc create -n onctl-test
```

`up` and `start` are aliases. The useful flags:

| | |
|---|---|
| `-n`, `--name` | the VM's name (a random one otherwise) |
| `--type` | a hosted box's size; `onctl sizes -p boxes` lists them (`fc`, `ch` and `ac` take `--vcpu` and `--memory`) |
| `--image` | its OS image; `onctl images` lists them (on `ac`, any OCI image) |
| `-a`, `--apply-file` | bash script(s) to run on it once it's up, see [Templates](./templates) |
| `-i`, `--cloud-init` | a cloud-init file to boot it with |
| `-u`, `--upload` / `-d`, `--download` | files to copy up before the scripts, or down after |
| `-e`, `--vars` / `--dot-env` | environment variables for the scripts |
| `-k`, `--publicKey` | the public key to install (default `~/.ssh/id_rsa.pub`) |
| `-P`, `--ssh-port` / `--username` | how to reach it afterwards |
| `-f`, `--file` | all of the above from a YAML file |

Firecracker and Cloud Hypervisor VMs take their resources on the command line
too: `--vcpu`, `--memory` (MiB), `--rootfs-size`, `--kernel-image`,
`--rootfs-image`, and for `fc` a persistent `--cache-image` as a second
drive.

`onctl images -p fc` lists the root filesystems and the kernel published at
[images.onctl.sh](https://github.com/cdalar/onctl-images), with the URL
of each. A root filesystem goes by its name:

```bash
onctl -p fc create -n dev1 --image ubuntu-26.04
```

The first VM of an image downloads it to `<fc.stateDir>/images/<name>.ext4`,
and later VMs start from that file, also without internet access. It stays at
the version it was downloaded at; delete it to get the one published now. A
path to an ext4 file of your own works too.

The kernel isn't downloaded for you: get it once
(`curl -fsSL <url> | zstd -d -o <file>`) and pass the file to `--kernel-image`,
or put it at `fc.kernelImage`.

`fc` can also boot a container image already in the host's podman image store,
which works without internet access:

```bash
onctl create -p fc -n rhel1 --rootfs-image oci://localhost/rhel9-ssh
```

The first VM of an image builds an ext4 base image from it under
`<fc.stateDir>/images/<image ID>.ext4`, and later VMs reuse it. A rebuilt
image has a new ID and gets a new base image. onctl never pulls: bring the
image in with `podman load` or `podman pull` first, as the user onctl runs as
(root, on an fc host). The host needs `podman` and `mkfs.ext4`. The image boots
like any other rootfs, so it needs an init (systemd) and sshd enabled, for
example:

```dockerfile
FROM registry.access.redhat.com/ubi9/ubi-init
RUN dnf install -y openssh-server iproute && systemctl enable sshd && ssh-keygen -A
```

### Build a Firecracker image

`onctl images build` makes that image for you, from a Dockerfile, a directory
with one, or any container image:

```bash
onctl -p fc images build ./Dockerfile -n web
onctl -p fc images build nginx:1.29
onctl -p fc create -n web1 --image oci://localhost/onctl/web
```

Run it on the fc host, as root; it needs `podman`. It adds what a VM needs and
a container doesn't:

- systemd and an ssh server, when the image has none. That takes a Debian,
  Ubuntu or RHEL-like image; Alpine and distroless ones are refused.
- The image's own command (`ENTRYPOINT`, `CMD`, with its `ENV`, `USER` and
  `WORKDIR`) as the service `onctl-container`: `journalctl -u onctl-container`
  shows its output.
- The host's IPv4 DNS servers, so names resolve on a closed network too.

A microVM reaches only its host until the host routes for it (IP forwarding
and NAT, which onctl doesn't set up). Until then `apt install` in a VM fails:
put what it needs in the image.

Short names such as `node:22` come from Docker Hub unless the host's podman has
registries of its own configured. `onctl images -p fc` lists what you built. A
VM's disk is the image plus some 250 MB; `--rootfs-size` (or
`fc.rootfsSizeMib`) gives it more.

## Connect

```
❯ onctl ssh onctl-test
root@onctl-test:~#
```

`onctl ssh NAME -- COMMAND` runs one command instead of opening a shell.
`onctl ssh NAME -a script.sh` runs a script on an existing VM the way
`create -a` does on a new one, with the same `-u`/`-d`/`-e` flags. Boxes have
no public address; `onctl ssh` reaches them through the service, and plain
`ssh` can too with `onctl ssh-proxy` as its `ProxyCommand`.

To reach a port on the VM from here, like `ssh -L` but for any provider:

```bash
onctl port-forward my-vm 3000              # http://localhost:3000 is the VM's 3000
onctl pf my-vm 15432:5432 0:8080           # Postgres on 15432, the VM's 8080 on any free port
onctl pf my-vm 5432:db.internal:5432       # through the VM, to a host only it can reach
```

## List, pause, resume, destroy

```bash
onctl ls                 # running VMs, then paused ones; -o json|yaml|puppet|ansible
onctl pause my-vm        # stop it, keeping its disk (and on fc and ch its memory)
onctl resume my-vm       # bring it back where it was
onctl destroy my-vm      # gone, after asking (-f skips the question)
onctl restart my-vm      # fc only: cold-boot it from its own disk, optionally --kernel-image a new kernel
onctl restart --dead     # fc only: every VM whose process died, as after a host reboot
```

To have an fc host start its VMs again whenever it boots, turn on
"Start at boot" in the [tui](tui.md)'s Settings (`,`).

`pause --hot` snapshots without shutting down first (faster, crash-consistent).
On `ac`, pause and resume stop and start the container. On `ch`, as on `fc`, a paused VM keeps its memory in a snapshot
on the disk, and goes on where it was.

## The rest

- **[Terminal UI](./tui)**: bare `onctl` is all of the above as a k9s-style
  view, one key set on every table: `n` new, `a` agent, `s` shell,
  `p` pause/resume, `ctrl-d` delete; `:board`, `:vms`, `:provider`.
- **[A coding agent on a box](./agent)**: `onctl agent` runs a coding agent
  (Claude Code, or OpenCode) on a box with your project on it.
- **[Hosted boxes](./boxes)**: `onctl login`, and the commands only hosted
  boxes have: `onctl exec` and `onctl expose`. `onctl cp` copies
  files to and from a box.
- **Actions**: `onctl action NAME` downloads and runs a binary from the
  `cdalar/onctl-action-NAME` repository (`--github-owner` for another), with
  `-j params.json` on its stdin.
- **Stacks**: `onctl stack create -f stack.yaml` creates several VMs from one
  file; see [Templates](templates.md#stacks-several-vms-in-one-file).
