# Onctl

`onctl` is a tool to manage virtual machines in multi-cloud. 

Check 🌍 https://onctl.sh for detailed documentation

[![build](https://github.com/cdalar/onctl/actions/workflows/build.yml/badge.svg)](https://github.com/cdalar/onctl/actions/workflows/build.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/cdalar/onctl/badge)](https://scorecard.dev/viewer/?uri=github.com/cdalar/onctl)
[![OpenSSF Best Practices](https://www.bestpractices.dev/projects/10052/badge)](https://www.bestpractices.dev/projects/10052)
[![Lint](https://github.com/cdalar/onctl/actions/workflows/lint.yml/badge.svg)](https://github.com/cdalar/onctl/actions/workflows/lint.yml)
[![CodeQL](https://github.com/cdalar/onctl/actions/workflows/github-code-scanning/codeql/badge.svg)](https://github.com/cdalar/onctl/actions/workflows/github-code-scanning/codeql)
[![codecov](https://codecov.io/gh/cdalar/onctl/graph/badge.svg?token=7VU7H1II09)](https://codecov.io/gh/cdalar/onctl)
[![Github All Releases](https://img.shields.io/github/downloads/cdalar/onctl/total.svg)]()
![GitHub release (latest SemVer)](https://img.shields.io/github/v/release/cdalar/onctl?sort=semver)
<!-- [![Known Vulnerabilities](https://snyk.io/test/github/cdalar/onctl/main/badge.svg)](https://snyk.io/test/github/cdalar/onctl/main) -->

## What onctl brings 

- 🌍 Simple intuitive CLI to run VMs in seconds.  
- ⛅️ Supports multi cloud providers (aws, azure, gcp, hetzner, ovh, more coming soon...)
- 📦 Hosted microVMs with the `boxes` provider: no cloud account, no host to run -- `onctl login` once (it opens your browser for approval at [boxctl.io](https://boxctl.io)), then `onctl create -p boxes`. Boxes have no public address; `onctl ssh` (and plain ssh via `onctl ssh-proxy`) reach them through the service. `onctl exec` runs one command in a new box and deletes it, `onctl cp` copies files, `onctl expose` gives a port a public URL. See [Hosted boxes](https://onctl.sh/docs/boxes).
- 🤖 `onctl agent`: run a coding agent -- Claude Code, or OpenCode -- on a box instead of your laptop -- a hosted box, or your own VM on any provider (`onctl -p hetzner agent`; on a Mac, `onctl -p ac agent` runs it in an Apple container from the prebuilt claude-agent image) -- a fresh box per run with your project cloned (or copied) there, its work fetched back as `box/*` and the box deleted when Claude exits (`--keep` for a long-lived project box; `--repo owner/name` clones a GitHub repository with no local copy), Claude in herdr so it keeps going when you detach, several workspaces at once (`--workspace`), and the work back as git (`onctl agent fetch`/`push`). `--task`, `--issue` and `--pr` start a run with nobody attached that ends in a pull request; `onctl agent status`, `logs` and `evidence` follow it. `--harness`, `--model` and `--effort` set the run's rules, model and effort. `--llm-base-url` uses an LLM server of your own (vLLM, llama-server) instead of Anthropic's API, and `--agent opencode` runs OpenCode on it.
- 🔥 Run local microVMs with the `fc` (Firecracker) provider (Linux + KVM, no cloud account needed). No bare-metal Linux box? Create a nested-virtualization-enabled GCP VM (`gcp.vm.nestedVirtualization: true`) with `onctl create -n fc-host -a firecracker/firecracker-host-setup.sh`, then SSH in and run `ONCTL_CLOUD=fc onctl create -n my-microvm`.
- 🍎 Run local sandboxes on a Mac with the `ac` ([Apple container](https://github.com/apple/container)) provider: each one is a lightweight Linux VM on Virtualization.framework (macOS 26+, no cloud account needed). Install the `container` CLI, run `container system start`, then `ONCTL_CLOUD=ac onctl create -n my-sandbox` (any OCI image via `--image`; sshd is set up on first boot). `pause`/`resume` map to `container stop`/`start`.
- 🛡️ Run policy-enforced sandboxes on an [NVIDIA OpenShell](https://github.com/NVIDIA/OpenShell) gateway with the `openshell` provider: outbound connections are denied by default and credentials stay out of the sandbox. Set up a gateway on any VM with `onctl create --image ubuntu-24.04 -a openshell/openshell.sh`, register it with `openshell gateway add` (the template prints how), then `onctl create -p openshell -n my-sandbox`. Sandboxes are unprivileged, so their software comes from `--image`, not `-a`.
- 🐮 Run local microVMs with the `ch` ([Cloud Hypervisor](https://github.com/cloud-hypervisor/cloud-hypervisor)) provider — same idea as `fc` (Linux + KVM, no cloud account needed), no pause/resume support yet. Point `ch.kernelImage`/`ch.rootfsImage` at a kernel + rootfs image and run `ONCTL_CLOUD=ch onctl create -n my-microvm`. Also supports **Windows guests** via `--ch-os windows` (UEFI boot) — see [TESTING-ch-windows.md](TESTING-ch-windows.md) for base-image prep; unverified against real hardware.
- 🌐 Try the terminal UI in your browser, nothing installed: [onctl.sh/play](https://onctl.sh/play/) runs onctl compiled to WebAssembly, on demo VMs or your Hetzner Cloud servers.
- 🚀 Sets your public key and Gives you SSH access with `onctl ssh <vm-name>`
- ✨ Cloud-init support. Set your own cloud-init file `onctl up -n qwe --cloud-init <cloud.init.file>`
- 🤖 Use ready to use templates to configure your vm. Check [onctl-templates](https://github.com/cdalar/onctl-templates) `onctl up -n qwe -a k3s/k3s-server.sh`
- 🗂️ Use your custom local or http accessible scripts to configure your vm. `onctl ssh qwe -a <my_local_script.sh>`
- 📥 Import a server onctl didn't create (e.g. a Hetzner auction/dedicated box) so you can `ssh`/`ls` it too: `onctl import <name> --ip <ip>`
  
## Quick Start

initialize project. this will create a `.onctl` directory. check configuration file and set as needed.
```
❯ onctl init
onctl environment initialized
```

export `ONCTL_CLOUD` to set Cloud Provider (or pass `-p <provider>` to any command). 
```
❯ export ONCTL_CLOUD=hetzner
```

Be sure that credentials for that specific cloud provider is already set. 
If you already use cloud provider CLI. They're already . ex. `az`, `aws`, `hcloud`
```
❯ echo $HCLOUD_TOKEN
```

Create VM.
```
❯ onctl up -n onctl-test
Using: hetzner
Creating SSHKey: onctl-42da32a9...
SSH Key already exists (onctl-42da32a9)
Starting server...
Server IP: 168.119.58.112
Vm started.
```

Ssh into VM.
```
❯ onctl ssh onctl-test
Using: hetzner
Welcome to Ubuntu 22.04.3 LTS (GNU/Linux 5.15.0-89-generic x86_64)
.
.
.
root@onctl-test:~# 
```

Or browse and manage your VMs and agents in a k9s-style terminal UI: bare `onctl`. It opens on Home, a tile each for your repos (grouped by project), the Board (tasks and the agent sessions on them: needs you, ready, working, queued), and your VMs; `esc` from any of them comes back, and `,` opens Settings (provider, agent, model, network) from anywhere. A key means the same on every table: `n` new, `a` agent, `s` shell, `p` pause/resume, `ctrl-d` delete, `enter` opens. On the VMs `n` creates one and `a` runs a coding agent on it (`onctl agent`); on `:repos`, `a` starts one on a box with the repository cloned (`onctl agent --repo`). `:provider` switches clouds, `?` lists every key.
```
❯ onctl
```

## Import an existing server

Already have a server onctl didn't create — a Hetzner auction/dedicated box (these live on Hetzner's Robot API, a different product from Hetzner Cloud, so the `hetzner` provider can never see them), or any other reachable host? Register it so `ssh`/`ls` work against it too:
```
❯ onctl import myauctionbox --ip 1.2.3.4 --user root --key ~/.ssh/auction_key
✔ Imported "myauctionbox" (1.2.3.4)
Use it with: onctl --provider static ssh myauctionbox

❯ onctl --provider static ls
❯ onctl --provider static ssh myauctionbox
```
Imported hosts only support `ssh`/`ls`/`destroy` — `destroy` just forgets the host locally, it never touches the real machine, since onctl didn't create it and has no lifecycle API for it.

## Concepts: projects, tasks, sessions, boxes

`onctl agent`, `onctl backlog` and the tui use these words (see `docs/plans/shared-vocabulary.md`):

![A project holds tasks; a task is picked up in a session; an agent runs in each session, which works in a repo checked out on a box; a session may open a pull request, and merging it closes the task](docs/media/concepts.svg)

| Word | Means | Where you meet it |
|---|---|---|
| **Project** | A group of repos: a `<name>-project` repo with `project.yaml`, notes for agents and its tasks | Repos in the tui, `onctl project` |
| **Repo** | A repository the agent works in | Repos in the tui, `onctl agent --repo` |
| **Task** | Something to do, ending in one pull request, in one repo: an issue, or a line in `~/.onctl/backlog.json` | the Board, `onctl backlog add` |
| **Session** | An agent working on a box, which you can attach to | the Board, `onctl agent`, `onctl agent ls` |
| **Agent** | The program doing the work, Claude Code or OpenCode, and the model it talks to | Settings in the tui, `onctl agent --agent` |
| **Box** | A VM, microVM or container on any provider | VMs in the tui, `onctl create`, `ls`, `destroy` |

A session may open a pull request. Nothing merges it but you, and merging it finishes the task. `onctl agent` runs on a box from any provider.

## Provider capabilities

What each provider can do. `onctl capabilities` prints the same table, and `onctl capabilities <provider>` shows one provider in detail; the [docs](https://onctl.sh/docs/capabilities) explain each column.

<!-- capabilities:start -->
| Provider | `onctl pause` | `onctl images` | `onctl sizes` | `onctl restart` |
| --- | --- | --- | --- | --- |
| ac | ✅ | — | — | — |
| aws | ✅ | — | — | — |
| azure | ✅ | — | — | — |
| boxes | ✅ | ✅ | ✅ | — |
| ch | — | — | — | — |
| fc | ✅ | ✅ | — | ✅ |
| gcp | ✅ | — | ✅ | — |
| hetzner | ✅ | ✅ | ✅ | — |
| openshell | ✅ | — | — | — |
| ovh | ✅ | — | ✅ | — |
| static | — | — | — | — |
<!-- capabilities:end -->

## Installation

### macOS and Linux

```bash
curl -fsSL https://onctl.sh/get.sh | bash
```

The installer downloads the release for your OS and architecture, verifies it against the release checksums, installs `onctl` to `~/.local/bin` (override with `ONCTL_INSTALL_DIR`), and adds that directory to your PATH in `~/.bashrc`, `~/.zshrc` or fish's config if it isn't there already. No sudo. Open a new terminal afterwards. To install a specific version, set `ONCTL_VERSION=v0.1.34`. On Windows, run the same command in Git Bash, or grab `onctl-windows-amd64.zip` (or `-arm64.zip`) from the [releases page](https://github.com/cdalar/onctl/releases).

#### Updating

```bash
onctl update
```

Replaces the installed binary with the latest release when that is newer, verified against the release checksums as the installer does. It never installs a prerelease or the edge build.

onctl also checks for a newer release once a day and mentions it on stderr when you're at a terminal. Set `ONCTL_NO_UPDATE_NOTIFIER=1` to turn that off.

#### Edge build (latest `main`, Linux, macOS and Windows)

To install or update to the `edge` build, a binary rebuilt from the tip of `main` on every push:

```bash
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

```
❯ onctl --help
onctl is a tool to manage cross platform resources in cloud

Usage:
  onctl [flags]
  onctl [command]

Examples:
  # Browse and manage your VMs in the k9s-style terminal UI
  onctl

  # List all VMs
  onctl ls

  # Create a VM with docker installed
  onctl create -n test -a docker/docker.sh

  # SSH into a VM
  onctl ssh test

  # Destroy a VM
  onctl destroy test

Available Commands:
  action         Execute a custom action from GitHub
  agent          Run a coding agent on a box, with this project on it
  backlog        Tasks, each to end in one pull request
  capabilities   Show what each provider can do
  completion     Generate the autocompletion script for the specified shell
  cp             Copy files between a box and this machine
  create         Create a VM
  deploy         Deploy a Docker image to a remote VM
  destroy        Destroy VM(s)
  exec           Run a command in a fresh, disposable box and print the result as JSON
  expose         Give a port inside a box a public HTTPS URL
  harness        List the harnesses `onctl agent --harness` can use
  help           Help about any command
  host-agent     Run this machine as a box host for a control plane (boxctl, onctl-runners)
  images         List available OS images for the current cloud provider
  import         Import an existing server so it can be managed with ssh/ls
  init           init onctl environment
  login          Log in to hosted boxes (-p boxes) through your browser, or with a personal token
  logout         Forget the saved boxes token
  ls             List VMs
  offline-bundle Set up a KVM host that has no internet access
  pause          Snapshot and delete a VM to stop compute cost (keeps its IP)
  port-forward   Forward local ports to ports on a VM, over ssh
  project        List projects and pick the active one
  restart        Cold-boot a VM again from its own disk, optionally on a new kernel (fc)
  resume         Recreate a paused VM from its snapshot
  sizes          List the VM sizes the current provider offers (what --type takes)
  ssh            Spawn an SSH connection to a VM
  ssh-proxy      Relay stdin/stdout to a VM's port through the provider (for ssh's ProxyCommand)
  stack          Create, show and destroy several VMs from one file
  templates      Manage onctl templates
  unexpose       Take a box's public URL down
  version        Print the version number of onctl

Flags:
  -c, --config string                             Path to onctl.yaml configuration file (overrides the .onctl directory lookup)
  -h, --help                                     help for onctl
      --gcp-project gcloud config get-value project   GCP: project ID (falls back to gcloud config get-value project when the onctl.yaml placeholder is present)
  -p, --provider string                           cloud provider: aws, hetzner, azure, gcp, ovh, fc, ch, ac, static, boxes, openshell (overrides ONCTL_CLOUD)
      --resource-group string                     Azure: resource group (required for the azure provider; falls back to the az CLI's configured default group, if any)
      --service-name string                       OVH: Public Cloud project service name (required for the ovh provider)
      --subscription-id az account show           Azure: subscription ID (required for the azure provider; falls back to az account show)

Use "onctl [command] --help" for more information about a command.
```

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for how to report issues and what a pull request needs.

For development guidelines — especially when using AI coding agents (opencode, Claude, etc.) — see [AGENTS.md](AGENTS.md).

**Important:** When running multiple AI agents in parallel on this repo, you must use separate git worktrees (or clones) for isolation. See the "Coordinating multiple agents..." section in AGENTS.md.
