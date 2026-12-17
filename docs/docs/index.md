---
sidebar_position: 1
---
# Onctl

`onctl` is a tool to manage virtual machines in multi-cloud. 

Check 🌍 https://onctl.sh for detailed documentation

[![build](https://github.com/cdalar/onctl/actions/workflows/build.yml/badge.svg)](https://github.com/cdalar/onctl/actions/workflows/build.yml)
[![Lint](https://github.com/cdalar/onctl/actions/workflows/lint.yml/badge.svg)](https://github.com/cdalar/onctl/actions/workflows/lint.yml)
[![CodeQL](https://github.com/cdalar/onctl/actions/workflows/github-code-scanning/codeql/badge.svg)](https://github.com/cdalar/onctl/actions/workflows/github-code-scanning/codeql)
[![codecov](https://codecov.io/gh/cdalar/onctl/graph/badge.svg?token=7VU7H1II09)](https://codecov.io/gh/cdalar/onctl)
![Github All Releases](https://img.shields.io/github/downloads/cdalar/onctl/total.svg)
![GitHub release (latest SemVer)](https://img.shields.io/github/v/release/cdalar/onctl?sort=semver)
<!-- [![Known Vulnerabilities](https://snyk.io/test/github/cdalar/onctl/main/badge.svg)](https://snyk.io/test/github/cdalar/onctl/main) -->

## What onctl brings 

- 🌍 Simple intuitive CLI to run VMs in seconds.
- ⛅️ One CLI for aws, azure, gcp, hetzner and ovh, plus local microVMs with Firecracker (`fc`), Cloud Hypervisor (`ch`) and, on a Mac, Apple containers (`ac`) -- no cloud account needed for those three.
- 📦 Hosted microVMs with the `boxes` provider: no cloud account, no host to run. `onctl login` once, then `onctl create -p boxes`. See [Hosted boxes](./boxes).
- 🛡️ Policy-enforced sandboxes with the `openshell` provider: `onctl create -p openshell` makes a sandbox on an [NVIDIA OpenShell](https://github.com/NVIDIA/OpenShell) gateway registered with the `openshell` CLI, with outbound connections denied by default. The `openshell` template sets up a gateway on any VM.
- 🤖 `onctl agent`: run a coding agent (Claude Code, or OpenCode) on a box instead of your laptop, with your project on it, and get the work back as git branches. See [A coding agent on a box](./agent).
- 🖥️ `onctl`: your VMs and agents in a k9s-style terminal UI -- shell, Claude, create, pause, resume, destroy, GitHub repos. See [Terminal UI](./tui).
- 🚀 Sets your public key and gives you SSH access with `onctl ssh <vm-name>`; `onctl port-forward` brings the VM's ports here.
- ⏸️ `onctl pause` snapshots a VM and deletes the server so it costs nothing, keeping its IP; `onctl resume` brings it back.
- ✨ Cloud-init support: `onctl create -n qwe --cloud-init <cloud.init.file>`.
- 🤖 Ready-to-use templates to configure your VM, from [onctl-templates](https://github.com/cdalar/onctl-templates): `onctl create -n qwe -a k3s/k3s-server.sh`.
- 🗂️ Your own local or HTTP-accessible scripts, on a new VM or an existing one: `onctl ssh qwe -a <my_local_script.sh>`.
- 📥 Import a server onctl didn't create (a Hetzner auction box, say) so `ssh`/`ls` work on it too: `onctl import <name> --ip <ip>`.

## Quick Start

initialize project. this will create a `.onctl` directory. check configuration file and set as needed.
```bash
# initialize the onctl environment
❯ onctl init
onctl environment initialized
```

### macOS and Linux

```bash
# install the latest release
curl -fsSL https://onctl.sh/get.sh | bash
```

The installer downloads the release for your OS and architecture, verifies it against the release checksums, installs `onctl` to `~/.local/bin` (override with `ONCTL_INSTALL_DIR`), and adds that directory to your PATH in `~/.bashrc`, `~/.zshrc` or fish's config if it isn't there already. No sudo. Open a new terminal afterwards. To install a specific version, set `ONCTL_VERSION=v0.1.34`. On Windows, run the same command in Git Bash, or grab `onctl-windows-amd64.zip` (or `-arm64.zip`) from the [releases page](https://github.com/cdalar/onctl/releases).

#### Updating

```bash
onctl update
```

Replaces the installed binary with the latest release when that is newer, verified against the release checksums as the installer does. It never installs a prerelease or the edge build. onctl also checks for a newer release once a day and mentions it on stderr when you're at a terminal; set `ONCTL_NO_UPDATE_NOTIFIER=1` to turn that off.

#### From a Docker Hub mirror (no access to GitHub)

Releases from v0.1.43 on are also on Docker Hub, as the image
`cdalar/onctl`, for Linux, macOS and Windows on amd64 and arm64. Where
the network only reaches a mirror of Docker Hub, such as Artifactory,
install and update from there. The image only carries the binary; it
isn't for running onctl in a container.

Install, with docker or podman (`artifactory.example.com/docker-hub`
stands for your mirror):

```bash
image=artifactory.example.com/docker-hub/cdalar/onctl
id=$(docker create $image:latest)       # on a Mac: docker create --platform darwin/arm64 $image:latest
mkdir -p ~/.local/bin
docker cp $id:/onctl ~/.local/bin/onctl
docker rm $id
```

Update, without docker or podman (onctl v0.1.43 or newer):

```bash
export ONCTL_UPDATE_IMAGE=artifactory.example.com/docker-hub/cdalar/onctl   # in ~/.bashrc, say
onctl update
```

The daily check for a newer release then asks the mirror too. If the
mirror needs a login, `docker login` or `podman login` once: onctl uses
the credentials they store. A mirror can serve a `latest` it has cached
for some hours, so a new release may take that long to show up.

#### Edge build (latest `main`, Linux, macOS and Windows)

To install or update to the `edge` build, a binary rebuilt from the tip of `main` on every push:

```bash
# install the latest main (edge build)
curl -fsSL https://onctl.sh/get-edge.sh | bash
```

On Windows, run it in Git Bash, or download `onctl-windows-amd64.zip` (or `-arm64.zip`) from the [edge release](https://github.com/cdalar/onctl/releases/tag/edge).

#### Short name: `on`

The installer also adds `on` as a short name for `onctl`, a link beside
it, so `on ls` is `onctl ls`. Tab completion works for it too. If
something called `on` is already on your PATH, it is left alone and no
link is made. Not on Windows. To skip this, run the installer with `ONCTL_NO_ON=1`:

```bash
curl -fsSL https://onctl.sh/get.sh | ONCTL_NO_ON=1 bash
```

#### Tab completion

The install scripts also set up tab completion for your shell (bash,
zsh or fish): subcommands, flags, and the names of your own VMs, so
`onctl ssh my-b<TAB>` finishes the name for you. Open a new terminal
after installing to pick it up.

It works by writing a completion script to your shell's per-user
completion folder and, for bash and zsh, adding one line to `~/.bashrc`
or `~/.zshrc` that loads it. To skip this, run the installer with
`ONCTL_NO_COMPLETION=1`:

```bash
curl -fsSL https://onctl.sh/get.sh | ONCTL_NO_COMPLETION=1 bash
```

To set it up by hand instead:

```bash
echo 'source <(onctl completion bash)' >> ~/.bashrc   # bash
echo 'source <(onctl completion zsh)' >> ~/.zshrc     # zsh
onctl completion fish > ~/.config/fish/completions/onctl.fish
```

VM names are looked up live from your cloud provider, so completing them
needs an initialized `.onctl` directory and working credentials.

### Windows 

- in Git Bash, run the installer above: it installs `onctl.exe` the same way (without the `on` short name)
- or download `onctl-windows-amd64.zip` / `onctl-windows-arm64.zip` from the [releases page](https://github.com/cdalar/onctl/releases), unzip it and copy onctl.exe to a location in PATH

# Enjoy ✅

```bash
❯ onctl
onctl is a tool to manage cross platform resources in cloud

Usage:
  onctl [command]

Examples:
  # List all VMs
  onctl ls

  # Create a VM with docker installed
  onctl create -n test -a docker/docker.sh

  # SSH into a VM
  onctl ssh test

  # Destroy a VM
  onctl destroy test

Available Commands:
  action       Execute a custom action from GitHub
  agent        Run a coding agent on a box, with this project on it
  backlog      Tasks, each to end in one pull request
  capabilities Show what each provider can do
  completion   Generate the autocompletion script for the specified shell
  cp           Copy files between a box and this machine
  create       Create a VM
  deploy       Deploy a Docker image to a remote VM
  destroy      Destroy VM(s)
  exec         Run a command in a fresh, disposable box and print the result as JSON
  expose       Give a port inside a box a public HTTPS URL
  harness      List the harnesses `onctl agent --harness` can use
  help         Help about any command
  host-agent   Run this machine as a box host for a control plane (boxctl, onctl-runners)
  images       List available OS images for the current cloud provider
  import       Import an existing server so it can be managed with ssh/ls
  init         init onctl environment
  login        Log in to hosted boxes (-p boxes) through your browser, or with a personal token
  logout       Forget the saved boxes token
  ls           List VMs
  pause        Snapshot and delete a VM to stop compute cost (keeps its IP)
  port-forward Forward local ports to ports on a VM, over ssh
  restart      Cold-boot a VM again from its own disk, optionally on a new kernel (fc)
  resume       Recreate a paused VM from its snapshot
  runs         List every run, going and ended
  sizes        List the VM sizes the current provider offers (what --type takes)
  ssh          Spawn an SSH connection to a VM
  ssh-proxy    Relay stdin/stdout to a VM's port through the provider (for ssh's ProxyCommand)
  stack        Create, show and destroy several VMs from one file
  templates    Manage onctl templates
  tui          Browse and manage your VMs in a k9s-style terminal UI
  unexpose     Take a box's public URL down
  version      Print the version number of onctl

Flags:
  -c, --config string                             Path to onctl.yaml configuration file (overrides the .onctl directory lookup)
  -h, --help                                      help for onctl
      --gcp-project gcloud config get-value project   GCP: project ID (falls back to gcloud config get-value project when the onctl.yaml placeholder is present)
  -p, --provider string                           cloud provider: aws, hetzner, azure, gcp, ovh, fc, ch, ac, static, boxes, openshell (overrides ONCTL_CLOUD)
      --resource-group string                     Azure: resource group (required for the azure provider; falls back to the az CLI's configured default group, if any)
      --service-name string                       OVH: Public Cloud project service name (required for the ovh provider)
      --subscription-id az account show           Azure: subscription ID (required for the azure provider; falls back to az account show)

Use "onctl [command] --help" for more information about a command.
```
