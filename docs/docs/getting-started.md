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
each for `hetzner`, `aws`, `gcp`, `azure`, `ovh`, `fc`, `ch`, `ac` and `openshell`,
pre-filled with working defaults. Edit the values you want to change; CLI flags
(`onctl create --help`) still override whatever is in this file.
`gcp.project`, `azure.subscriptionId` and `ovh.serviceName` ship as
placeholders and must be set to use those providers.

## Pick a provider

Set `ONCTL_CLOUD`, or pass `-p`/`--provider` on any command:

```bash
export ONCTL_CLOUD=hetzner
# or, per command
onctl -p hetzner ls
```

| Provider | What it is | What it needs |
|---|---|---|
| `hetzner` | Hetzner Cloud | `HCLOUD_TOKEN` |
| `aws` | Amazon EC2 | the usual AWS credentials (`AWS_PROFILE`, or `AWS_ACCESS_KEY_ID` and friends) |
| `azure` | Azure VMs | an `az login`; `azure.subscriptionId` and a resource group (`--subscription-id`, `--resource-group`, or the `az` CLI's defaults) |
| `gcp` | Google Compute Engine | `gcloud` credentials (or `GOOGLE_CREDENTIALS`); `gcp.project`, or `--gcp-project`, falling back to `gcloud config get-value project` |
| `ovh` | OVH Public Cloud | a one-time consumer key from [api.ovh.com/createToken](https://api.ovh.com/createToken/), then `OVH_APPLICATION_KEY`, `OVH_APPLICATION_SECRET`, `OVH_CONSUMER_KEY`, and `ovh.serviceName` (or `--service-name`) |
| `boxes` | hosted microVMs from [boxctl.io](https://boxctl.io), no cloud account and no host to run | `onctl login` once: it opens your browser for approval (`ONCTL_BOXES_TOKEN` overrides the saved token, for CI); see [Hosted boxes](./boxes) |
| `fc` | local [Firecracker](https://firecracker-microvm.github.io) microVMs | Linux with KVM, the `firecracker` binary, a kernel and rootfs image (`fc.kernelImage`, `fc.rootfsImage`) |
| `ch` | local [Cloud Hypervisor](https://github.com/cloud-hypervisor/cloud-hypervisor) microVMs | Linux with KVM, the `cloud-hypervisor` binary, a kernel and rootfs image (`ch.kernelImage`, `ch.rootfsImage`); no pause/resume yet |
| `ac` | local sandboxes on a Mac with [Apple container](https://github.com/apple/container): each a lightweight Linux VM on Virtualization.framework | macOS 26+, the `container` CLI and `container system start`; any OCI image via `--image` (default `ubuntu:24.04`), sshd set up on first boot; `pause`/`resume` are `container stop`/`start` |
| `openshell` | sandboxes on an [NVIDIA OpenShell](https://github.com/NVIDIA/OpenShell) gateway, with its policy enforced (outbound connections denied by default) | a gateway registered with the `openshell` CLI (`openshell gateway add`; the `openshell` template in [onctl-templates](https://github.com/cdalar/onctl-templates) sets one up on a VM); sandboxes are unprivileged, so software comes from `--image`, not `-a`; `pause`/`resume` stop and start the sandbox |
| `static` | servers onctl didn't create, registered with `onctl import` | ssh access to them |

:::note
With `ONCTL_CLOUD` unset and no `-p`, onctl uses the provider you last
picked in the [tui](tui.md) (saved in `~/.onctl/tui-provider`). Before
you've picked one, it uses the first provider whose credentials it finds in
the environment, in this order: aws, azure, gcp, hetzner, ovh. The local and
hosted providers (`fc`, `ch`, `ac`, `boxes`, `openshell`, `static`) have to
be named or picked. `onctl agent` is the exception: with nothing set it
uses `boxes`.
:::

### fc and ch without a Linux box

No bare-metal Linux with KVM? Create a GCP VM with nested virtualization
(`gcp.vm.nestedVirtualization: true`) and set it up as a Firecracker host:

```bash
onctl -p gcp create -n fc-host -a firecracker/firecracker-host-setup.sh
onctl ssh fc-host   # then, on it: ONCTL_CLOUD=fc onctl create -n my-microvm
```

`ch` also boots **Windows guests** with `--ch-os windows` (UEFI); see
[TESTING-ch-windows.md](https://github.com/cdalar/onctl/blob/main/TESTING-ch-windows.md)
for preparing the base image. It hasn't been tried on real hardware yet.

### An OpenShell gateway on a Mac

onctl only talks to the gateway: whether a sandbox is a container or a
microVM is the gateway's compute driver, set in its own config. With the
Homebrew gateway (`brew services start openshell`) that's
`/opt/homebrew/var/openshell/gateway.toml`; restart it after a change with
`brew services restart openshell`. Pick one of the two drivers below.

**Docker** (Docker Desktop running). Out of the box every sandbox ends in
`Error`: its supervisor calls the gateway back at `127.0.0.1` over host
networking, which on Docker Desktop is the Linux VM's, not the Mac's.
Point it at the bridge instead:

```toml
[openshell.gateway]
guest_tls_ca = "/opt/homebrew/var/openshell/tls/ca.crt"

[openshell.drivers.docker]
supervisor_network_mode = "bridge"
grpc_endpoint = "https://host.docker.internal:17670"
```

`guest_tls_ca` belongs under `[openshell.gateway]`; under the driver's
table the gateway refuses to start.

**MicroVMs** (libkrun on Hypervisor.framework, a kernel per sandbox, no
Docker). Needs `brew install e2fsprogs`, which builds each VM's disk:

```toml
[openshell.gateway]
guest_tls_ca = "/opt/homebrew/var/openshell/tls/ca.crt"
compute_driver = "vm"

[openshell.drivers.vm]
driver_dir = "/opt/homebrew/opt/openshell/libexec"
state_dir = "/opt/homebrew/var/openshell/vm-driver"
grpc_endpoint = "https://127.0.0.1:17670"
default_image = "nvcr.io/nvidia/base/ubuntu:24.04"
```

A sandbox gets the driver's size (2 vCPUs, 2 GB by default): onctl doesn't
ask for one.

:::caution
Switching drivers drops the sandboxes the old one was running from the
gateway, though their containers or VMs stay behind. Destroy them first.
:::

## Create a VM

```
❯ onctl create -n onctl-test
Using: hetzner
Creating SSHKey: onctl-xxx...
SSH Key already exists (onctl-xxx)
Starting server...
Server IP: x.x.x.x
Vm started.
```

`up` and `start` are aliases. The useful flags:

| | |
|---|---|
| `-n`, `--name` | the VM's name (a random one otherwise) |
| `--type` | its size; `onctl sizes` lists what the provider offers, with prices |
| `--image` | its OS image; `onctl images` lists them (on `ac`, any OCI image) |
| `--location` | region (Hetzner default `fsn1`) |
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
[images.onctl.sh](https://github.com/boxctl-io/boxctl-images), with the URL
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
Using: hetzner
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
onctl pause my-vm        # snapshot the disk, keep the IP, delete the server: no compute cost
onctl resume my-vm       # recreate it from the snapshot, IP re-attached where the provider allows
onctl destroy my-vm      # gone, after asking (-f skips the question)
onctl restart my-vm      # fc only: cold-boot it from its own disk, optionally --kernel-image a new kernel
onctl restart --dead     # fc only: every VM whose process died, as after a host reboot
```

To have an fc host start its VMs again whenever it boots, turn on
"Start at boot" in the [tui](tui.md)'s Settings (`,`).

`pause --hot` snapshots without shutting down first (faster, crash-consistent).
On `ac`, pause and resume stop and start the container, and on `openshell`
the sandbox. On `ch`, as on `fc`, a paused VM keeps its memory in a snapshot
on the disk, and goes on where it was.

## The rest

- **[Terminal UI](./tui)**: bare `onctl` is all of the above as a k9s-style
  view, one key set on every table: `n` new, `a` agent, `s` shell,
  `p` pause/resume, `ctrl-d` delete; `:repos`, `:board`, `:provider`.
- **[A coding agent on a box](./agent)**: `onctl agent` runs a coding agent
  (Claude Code, or OpenCode) on a box with your project on it.
- **[Hosted boxes](./boxes)**: `onctl login`, and the commands only hosted
  boxes have: `onctl exec` and `onctl expose`. `onctl cp` copies
  files to and from a box.
- **Import a server onctl didn't create**, a Hetzner auction box say, so
  `ls` and `ssh` work on it too: `onctl import NAME --ip 1.2.3.4 --user root
  --key ~/.ssh/key`, then `onctl -p static ssh NAME`. It's written to
  `~/.ssh/onctl_config`, so plain `ssh NAME` works as well. `destroy` on an
  imported host only forgets it locally.
- **Actions**: `onctl action NAME` downloads and runs a binary from the
  `cdalar/onctl-action-NAME` repository (`--github-owner` for another), with
  `-j params.json` on its stdin.
- **Stacks**: `onctl stack create -f stack.yaml` creates several VMs from one
  file; see [Templates](templates.md#stacks-several-vms-in-one-file).
