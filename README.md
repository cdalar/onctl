# Onctl

`onctl` runs virtual machines on many clouds, and coding agents on them.

Documentation: 🌍 https://onctl.sh

[![build](https://github.com/cdalar/onctl/actions/workflows/build.yml/badge.svg)](https://github.com/cdalar/onctl/actions/workflows/build.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/cdalar/onctl/badge)](https://scorecard.dev/viewer/?uri=github.com/cdalar/onctl)
[![OpenSSF Best Practices](https://www.bestpractices.dev/projects/10052/badge)](https://www.bestpractices.dev/projects/10052)
[![Lint](https://github.com/cdalar/onctl/actions/workflows/lint.yml/badge.svg)](https://github.com/cdalar/onctl/actions/workflows/lint.yml)
[![CodeQL](https://github.com/cdalar/onctl/actions/workflows/github-code-scanning/codeql/badge.svg)](https://github.com/cdalar/onctl/actions/workflows/github-code-scanning/codeql)
[![codecov](https://codecov.io/gh/cdalar/onctl/graph/badge.svg?token=7VU7H1II09)](https://codecov.io/gh/cdalar/onctl)
[![Github All Releases](https://img.shields.io/github/downloads/cdalar/onctl/total.svg)]()
![GitHub release (latest SemVer)](https://img.shields.io/github/v/release/cdalar/onctl?sort=semver)
<!-- [![Known Vulnerabilities](https://snyk.io/test/github/cdalar/onctl/main/badge.svg)](https://snyk.io/test/github/cdalar/onctl/main) -->

## What onctl does

- 🌍 **VMs in seconds on many clouds**: aws, azure, gcp, hetzner, ovh. `onctl up`, `onctl ssh`, `onctl ls`, `onctl destroy`, with your SSH key set up for you.
- 📦 **Hosted boxes**: microVMs from [boxctl.io](https://boxctl.io), with no cloud account to set up. Run `onctl login` once, then `onctl create -p boxes`. See [Hosted boxes](https://onctl.sh/docs/boxes).
- 🤖 **Coding agents on a box**: `onctl agent` runs Claude Code or OpenCode on a fresh box with your repository on it, and gives you back the work as git or a pull request. See [Agent](https://onctl.sh/docs/agent).
- 🖥️ **A terminal UI**: run bare `onctl` to get a Board of tasks on your repos with the agents working on them, and your VMs, k9s-style. See [TUI](https://onctl.sh/docs/tui). To try it in a browser with nothing installed, go to [onctl.sh/play](https://onctl.sh/play/).
- 🔥 **Local sandboxes**: Firecracker (`fc`) and Cloud Hypervisor (`ch`) microVMs on Linux, Apple container (`ac`) on a Mac, and [NVIDIA OpenShell](https://github.com/NVIDIA/OpenShell) gateways (`openshell`).
- ✨ **Set up VMs your way**: cloud-init files, ready-made scripts from [onctl-templates](https://github.com/cdalar/onctl-templates) (`onctl up -n k3s -a k3s/k3s-server.sh`), or scripts of your own. `onctl import` adds servers onctl didn't create.

## Install

```bash
curl -fsSL https://onctl.sh/get.sh | bash
```

This installs `onctl` to `~/.local/bin` with tab completion and the short name `on`; it needs no sudo. To update later, run `onctl update`. On Windows, run the same command in Git Bash, or download a zip from the [releases page](https://github.com/cdalar/onctl/releases). The [install docs](https://onctl.sh/docs/) cover the edge build and the installer's options.

## Quick start

```bash
onctl init                      # creates .onctl/ with onctl.yaml; set what your provider needs
export ONCTL_CLOUD=hetzner      # or -p <provider> on any command; credentials as the provider's CLI uses them
onctl up -n test                # create a VM
onctl ssh test                  # and log in
onctl                           # the terminal UI
```

[Getting started](https://onctl.sh/docs/getting-started) lists each provider and what it needs.

## Concepts

| Word | Means | Where you meet it |
|---|---|---|
| **Project** | A group of repos: a `<name>-project` repo with `project.yaml`, and notes for agents | `onctl project`, `onctl agent --project` |
| **Repo** | A repository the agent works in | `n` on the Board in the tui, `onctl agent --repo` |
| **Task** | Something to do in one repo, ending in a pull request: a line in `~/.onctl/board.json` | the Board, `onctl board` |
| **Session** | An agent working on a box, which you can attach to | the Board (`enter` on a task), `onctl board open`, `onctl agent`, `onctl agent ls` |
| **Agent** | The program doing the work, Claude Code or OpenCode, and the model it talks to | Settings in the tui, `onctl agent --agent` |
| **Box** | A VM, microVM or container on any provider | VMs in the tui, `onctl create`, `ls`, `destroy` |


A session may open a pull request. Only you merge it, and merging it finishes the task.

## Provider capabilities

`onctl capabilities` prints this table; the [docs](https://onctl.sh/docs/capabilities) explain each column.

<!-- capabilities:start -->
| Provider | `onctl pause` | `onctl images` | `onctl sizes` | `onctl restart` |
| --- | --- | --- | --- | --- |
| ac | ✅ | — | — | — |
| aws | ✅ | — | — | — |
| azure | ✅ | — | — | — |
| boxes | ✅ | ✅ | ✅ | — |
| ch | ✅ | — | — | — |
| fc | ✅ | ✅ | — | ✅ |
| gcp | ✅ | — | ✅ | — |
| hetzner | ✅ | ✅ | ✅ | — |
| openshell | ✅ | — | — | — |
| ovh | ✅ | — | ✅ | — |
| static | — | — | — | — |
<!-- capabilities:end -->

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for how to report issues and what a pull request needs, and [AGENTS.md](AGENTS.md) for working on onctl with AI coding agents. Agents running in parallel on this repo need separate git worktrees.
