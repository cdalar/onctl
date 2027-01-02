# Onctl

**A sandbox for coding agents: each one in a microVM of its own, on your own hardware.**

onctl gives Claude Code or OpenCode a fresh microVM with your repository on it, on your Linux host or your Mac, and gives you back a pull request. Behind its proxy the agent reaches only its repository and its LLM, and holds no credentials.

🌍 [onctl.sh](https://onctl.sh) · 📖 [Docs](https://onctl.sh/docs/agent) · ▶️ [Try the terminal UI in your browser](https://onctl.sh/play/)

[![build](https://github.com/cdalar/onctl/actions/workflows/build.yml/badge.svg)](https://github.com/cdalar/onctl/actions/workflows/build.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/cdalar/onctl/badge)](https://scorecard.dev/viewer/?uri=github.com/cdalar/onctl)
[![OpenSSF Best Practices](https://www.bestpractices.dev/projects/10052/badge)](https://www.bestpractices.dev/projects/10052)
[![Lint](https://github.com/cdalar/onctl/actions/workflows/lint.yml/badge.svg)](https://github.com/cdalar/onctl/actions/workflows/lint.yml)
[![CodeQL](https://github.com/cdalar/onctl/actions/workflows/github-code-scanning/codeql/badge.svg)](https://github.com/cdalar/onctl/actions/workflows/github-code-scanning/codeql)
[![codecov](https://codecov.io/gh/cdalar/onctl/graph/badge.svg?token=7VU7H1II09)](https://codecov.io/gh/cdalar/onctl)
[![Github All Releases](https://img.shields.io/github/downloads/cdalar/onctl/total.svg)]()
![GitHub release (latest SemVer)](https://img.shields.io/github/v/release/cdalar/onctl?sort=semver)
<!-- [![Known Vulnerabilities](https://snyk.io/test/github/cdalar/onctl/main/badge.svg)](https://snyk.io/test/github/cdalar/onctl/main) -->

![The Board: tasks, the agents working on them, and their pull requests](docs/static/img/board.png)

## What the agent can't do

An agent that works on its own needs a shell, your code and credentials. On your laptop it gets everything else too. onctl puts it in a VM, and puts a proxy between that VM and the network.

```text
┌─ your host ───────────────────────────────────────┐
│  box (microVM)                  sandbox-proxy     │
│  Claude Code or OpenCode ─────▶ adds credentials ─┼─▶ the task's repository
│  no credentials                 the only way out ─┼─▶ its LLM
│                                                   │ ✗ everything else
└───────────────────────────────────────────────────┘
```

- 🔒 **A kernel of its own.** Each agent runs in a microVM: Firecracker (`fc`) or Cloud Hypervisor (`ch`) on Linux, Apple container (`ac`) on a Mac. Its shell and file tools are in there, so it needs no permission prompts and can't touch your machine.
- 🌐 **Only the network you allow.** With `--egress proxy` (`fc`), the VM reaches one address: the proxy on its host. That lets through the task's repository and its LLM, and refuses the rest.
- 🔑 **No credentials inside.** The Git token and the LLM key stay on the host. The proxy adds them to the requests it lets through, so a prompt injection finds nothing in the VM to steal.
- 📜 **A log the agent can't edit.** The proxy records every request and every refusal, outside the VM. On the Board, `a` on a task's details shows its own lines, with denials in red.

The proxy is [sandbox-proxy](https://github.com/cdalar/sandbox-proxy), open source as onctl is. It is off until you turn it on: `--egress proxy`, `ONCTL_EGRESS=proxy`, or Network in the tui's Settings. A [harness](https://onctl.sh/docs/agent)'s rules are instructions to the agent; the VM and the proxy are the locks.

## Quick start

### On a Linux host

Needs x86_64 and KVM.

```bash
curl -fsSL https://onctl.sh/get.sh | bash
sudo onctl host install         # Firecracker, the VM image and the proxy
export ONCTL_CLOUD=fc ONCTL_EGRESS=proxy
onctl board add --repo owner/web "Fix the login redirect"
onctl board start 1             # an agent on a new box, working without you
onctl                           # the Board: what each agent is at, and its pull request
```

A host without internet gets all of it from one file, and uses your own Git server and LLM: see [On your own hardware, without internet](https://onctl.sh/docs/on-prem).

### On a Mac

Needs macOS 26 and [Apple container](https://github.com/apple/container). There is no proxy here: the agent is in a VM, with the network your Mac has.

```bash
curl -fsSL https://onctl.sh/get.sh | bash
container system start
cd my-project
onctl -p ac agent               # a session you're attached to
```

### Without a host

`onctl login`, then `onctl agent`, uses hosted microVMs from [boxctl.io](https://boxctl.io).

## Many agents at once

Run bare `onctl` for the Board, k9s-style: your tasks, the agent on each and what it is at, and whether its pull request is open or merged. `n` adds a task, `enter` takes you to its agent, `:vms` is your VMs and `?` is the help. See [TUI](https://onctl.sh/docs/tui), or [try it in your browser](https://onctl.sh/play/). The same from the shell:

```bash
onctl board add --repo owner/web "Fix the login redirect"
onctl board start 1
onctl board open 1              # attach; Ctrl-q leaves it working
```

A session idle for 10 minutes is paused with its memory (`fc`, `ch`), and resumes where it was.

## Install

```bash
curl -fsSL https://onctl.sh/get.sh | bash
```

This installs `onctl` to `~/.local/bin` with tab completion and the short name `on`; it needs no sudo. To update later, run `onctl update`. On Windows, run the same command in Git Bash, or download a zip from the [releases page](https://github.com/cdalar/onctl/releases). The [install docs](https://onctl.sh/docs/) cover the edge build and the installer's options.

## Concepts

| Word | Means | Where you meet it |
|---|---|---|
| **Project** | A group of repos: a `<name>-project` repo with `project.yaml`, and notes for agents | `onctl project`, `onctl agent --project` |
| **Repo** | A repository the agent works in | `n` on the Board in the tui, `onctl agent --repo` |
| **Task** | Something to do in one repo, ending in a pull request: a line in `~/.onctl/board.json`. It is `todo`, `active` (a box is on it) or `done` | the Board, `onctl board` |
| **Session** | An agent working on a box, which you can attach to and leave (`Ctrl-q`) while it works. Its conversation is kept on this machine and outlives the box | the Board (`enter` on a task), `onctl board open`, `onctl agent`, `onctl agent ls` |
| **Agent** | The program doing the work, Claude Code or OpenCode, and the LLM it talks to: Anthropic, or a server of your own | Settings in the tui, `onctl agent --agent`, `--llm-base-url` |
| **Harness** | The rules an agent works under on its box: a directory with a `CLAUDE.md` and settings. A task gets `pr-only` unless you say otherwise | `onctl harness`, `onctl agent --harness`, `h` on a task |
| **Box** | A VM, microVM or container on any provider | VMs in the tui, `onctl create`, `ls`, `destroy` |

A task's agent opens a pull request. Under `pr-only` only you merge it; under `pr-merge` the agent does, once its checks pass. The task is done when its agent says so, when its pull request is merged, or when you mark it, and a done task's box goes at once when all its work is pushed, 30 minutes later otherwise.

## Boxes without an agent

The same command makes a plain box, for whatever you need one for:

```bash
onctl init                      # writes onctl.yaml; set what your provider needs
onctl -p fc up -n test          # create
onctl -p fc ssh test            # log in
onctl -p fc destroy test
```

- **Your own machine:** Firecracker (`fc`) and Cloud Hypervisor (`ch`) on Linux, and Apple container (`ac`) on a Mac.
- **Hosted:** `boxes`, microVMs from [boxctl.io](https://boxctl.io), after `onctl login`.
- **Set up your way:** cloud-init files, scripts from [onctl-templates](https://github.com/cdalar/onctl-templates) (`onctl up -n k3s -a k3s/k3s-server.sh`), or your own.

[Getting started](https://onctl.sh/docs/getting-started) lists each provider and what it needs.

## Provider capabilities

`onctl capabilities` prints this table; the [docs](https://onctl.sh/docs/capabilities) explain each column.

<!-- capabilities:start -->
| Provider | `onctl pause` | `onctl images` | `onctl sizes` | `onctl restart` |
| --- | --- | --- | --- | --- |
| ac | ✅ | ✅ | — | — |
| boxes | ✅ | ✅ | ✅ | — |
| ch | ✅ | — | — | — |
| fc | ✅ | ✅ | — | ✅ |
<!-- capabilities:end -->

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for how to report issues and what a pull request needs, and [AGENTS.md](AGENTS.md) for working on onctl with AI coding agents. Agents running in parallel on this repo need separate git worktrees.
