# Minimum sellable product: coding agents in microVMs, without internet

Status: proposed, 2026-12-22. Nothing is removed yet.

## The product

**Run coding agents on your own server, each in its own microVM, under your rules, with no internet.**

The buyer is a software team that may not send code outside: one KVM host, Azure DevOps Server, and an LLM server of their own. They get one file to install and a task that ends in a pull request.

It stands on two things:

- **Sandbox:** a Firecracker microVM per run. It reaches only its repository and the LLM, and holds no real credentials.
- **Harness:** the rules, instructions, skills and model a run gets, and the project's notes for agents.

Most of this already works: the [demo](../DEMO.md) ended in a correct fix and a pull request in 6 of 6 rehearsals on a host without internet. So the work is to **remove, fix and prove**, not to build.

**The rule for every feature:** if it isn't sandbox or harness, or can't work without internet, it goes.

## What stays

| Part | What it is |
|---|---|
| `onctl agent` | runs, `--task`, `ls`, `logs`, `status`, `fetch`, `push`, `evidence`, `--continue` |
| Screens | Home, Board (its `n` picks the repo: Repos is no screen of its own), the AI sessions, Settings |
| `onctl harness`, `onctl project` | rules and notes for agents (`project init` goes: it only works on GitHub) |
| Provider `fc` | Firecracker, with pause when idle and start after a reboot |
| Box commands | `create`, `ls`, `ssh`, `exec`, `cp`, `pause`, `resume`, `restart`, `destroy`, `images` |
| Egress proxy, audit log | what a box may reach, and who ran what |
| `onctl host` | `install` (also upgrades, from a bundle or the internet), `check`, `bundle` |
| Provider `ac` | to try it on a Mac. Not sold, not supported. |
| GitHub | to try it. Only Azure DevOps Server is supported. |

## What goes

| Part | Go lines, without tests |
|---|--:|
| Providers `aws`, `azure`, `gcp`, `hetzner`, `ovh`, `openshell`, `static` | 4,000 |
| Hosted boxes: provider `boxes`, `login`, `expose`, `sizes` | 3,100 |
| General VM tools: `stack`, `env`, `deploy`, `import`, `templates`, `port-forward`, `host-agent`, `capabilities`, `action` | 2,800 |
| Provider `ch` (Cloud Hypervisor, Windows guests) | 2,000 |
| The browser version (`web/`, `*_js.go`) | 800 |
| **Total** | **12,700 of 45,700 (28%)** |

Also gone: the Claude Code plugin (`claude-plugin/`), Windows builds, and creating plain VMs in the TUI. About 380 of the 830 Go packages compiled into onctl today belong to cloud SDKs, going by their names. A security review of the product then no longer has to cover them.

## Fix before selling

These are faults in what stays, not features.

| # | Problem | Fix |
|---|---|---|
| 1 | The bundle's proxy (v0.1.1) lets an agent force-push over a branch. | Release sandbox-proxy with the block already merged there (#14), and pin it in the bundle. |
| 2 | onctl calls out on its own: the update notice asks for new releases, and an unattended run asks GitHub for the newest harness, waiting up to 10 seconds. | Remove the update notice. Use the installed harnesses without asking. |
| 3 | Without `-p`, `onctl agent` uses hosted boxes. | Make `fc` the default on Linux, `ac` on a Mac. |
| 4 | The offline image contains Claude Code. With a local LLM nobody signs in to Anthropic, while [its terms](https://code.claude.com/docs/en/legal-and-compliance) for shipping it in a product expect every user to have their own login. | An image without it. OpenCode (MIT) is the only agent in the product. |
| 5 | A task cut off by a host reboot says `running` for ever. | Report it as failed. |
| 6 | The bundle has checksums but no signature, so a replaced file isn't noticed. | Sign it with the key that signs the releases. |
| 7 | The harness repository has no licence, and it is in the bundle. | Add one, and list the licences of everything in the bundle. |

## Prove before selling

1. **vLLM with the buyer's model.** Only llama-server and a hosted Gemma were tried.
2. **RHEL 9.** Only Debian and Ubuntu were tried.
3. **No calls out.** Record the host's traffic during an install and a run: nothing may go to an address outside the setup.
4. **Upgrade.** Install the new bundle over the old one with one box running and one paused. Both must still open.
5. **Harness on OpenCode.** Check that a harness's instructions, skills and agents reach it.

## What we must say honestly

- **Rules are advice to OpenCode, not a lock.** It doesn't enforce a harness's `managed-settings.json`. The locks are the proxy, and branch policies in Azure DevOps. The buyer has to turn those on.
- **The command log comes from the box,** where the agent is root. The proxy's log is the one it can't change.
- **Firecracker runs as root on the host, without its jailer.**
- **One host, used as root.** There are no user accounts or roles.

## Not in the first version

A web dashboard, several hosts, single sign-on, roles, work items as tasks, other Git servers, and ARM. If a buyer asks for one, write it down; build it when it blocks a sale.

Harnesses can't be fetched from Azure DevOps by name. No code is needed for now: `git clone` the harness repository into `~/.onctl/harness`, and each directory in it is a harness.

## Steps

Each is one pull request or a few, and leaves onctl working.

1. **Keep a way back.** Tag the last full release and branch `v0.1` from it, for security fixes only. Before anything is removed, hosts and Macs on the edge build move to that release, since edge follows `main`.
2. **Protect existing users.** Installed copies update to whatever GitHub marks as the latest release, and would leave cloud VMs running without a tool that sees them. So v0.2 isn't marked as latest: v0.1 keeps that mark, and the bundle's workflow, which takes the latest release today, names its version instead. v0.2 also names the v0.1 release when it meets a provider it no longer has.
3. **Fix 1 to 3.** The new default provider has to come before hosted boxes go.
4. **Remove,** one pull request each: the browser version and the plugin, the general VM tools, the cloud providers, `ch`, then hosted boxes. Hosted boxes are last because `onctl agent` is tied to them most.
5. **Fix 4 to 7,** and build the new bundle.
6. **Prove it:** the five checks above, on a fresh host.
7. **Documentation:** README and onctl.sh about this product only, and one page each for install, upgrade, removal and security.
8. **Release v0.2.0** and run the pilot.

## Ready to sell when

- A person who has never seen onctl installs it from the documentation alone, on a host without internet, and gets a pull request on the same day.
- 10 of 10 demo runs end in a pull request, on vLLM with the buyer's model, and at least 9 of the fixes are correct.
- All five checks pass on RHEL 9 and Ubuntu 24.04.
- The traffic record shows no calls out.

## What is sold

onctl stays open source (Apache-2.0). A buyer pays for a yearly subscription per host: signed bundles tested on their system, upgrades and security fixes, support, and help writing the harness for their repositories. A paid pilot on one host and one or two repositories comes first, and shows what the price should be.
