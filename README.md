# Onctl

**Run coding agents on your own hardware, each in its own VM.**

onctl gives Claude Code or OpenCode a fresh VM with your repository on it, on your Linux host or your Mac, and gives you back a pull request. Point it at your own LLM and Git server, and nothing has to leave your network.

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

## Why

An agent that works on its own needs a shell, your code and credentials. On your laptop it gets everything else too. In a VM of its own:

- 🔒 **It can't touch your machine.** Its shell and its file tools are in the VM, with a kernel of its own.
- 🏃 **Many can work at once.** Each task gets a box and a branch, and they don't get in each other's way.
- 💤 **Idle ones make room.** On `fc` and `ch`, a session idle for 10 minutes is paused with its memory, and resumes in about 2 seconds where it was.
- 🏢 **It can stay in your network.** With `--egress proxy` (`fc`), a box reaches only its repository and your LLM, through a proxy on the host. The Git token never enters the box.

## Quick start

### On a Mac

Needs macOS 26 and [Apple container](https://github.com/apple/container).

```bash
curl -fsSL https://onctl.sh/get.sh | bash
container system start
cd my-project
onctl -p ac agent              # a session you're attached to
```

When you exit, the work is in your repository as `box/*` branches, and the box is gone.

### On a Linux host, also without internet

Needs x86_64 and KVM. One bundle installs onctl, Firecracker, the VM images and the proxy: see [On your own hardware](https://onctl.sh/docs/on-prem). Then, as root:

```bash
onctl -p fc agent --egress proxy --agent opencode \
  --llm-base-url http://<llm-host>:8080 \
  --repo https://<host>/<collection>/<project>/_git/<repo> \
  --task "Refuse discounts over 100 percent, and add tests for it"
```

It works unattended until there's a pull request.

### Without a host

`onctl login`, then `onctl agent`, uses hosted microVMs from [boxctl.io](https://boxctl.io).

## Many agents at once

Run bare `onctl` for the terminal UI, k9s-style: your repos, the Board and your VMs. A task on the Board is one line of text. `enter` starts an agent on it, or takes you back to the one at work, and the Board shows which ones wait for you. The same from the shell:

```bash
onctl board add --repo owner/web "Fix the login redirect"
onctl board open 1
onctl agent ls
```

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

## It's a VM tool too

The same command makes plain VMs, for whatever you need them for:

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
