# On-prem in one minute

*As of 2026-12-24. Details: [ONPREM_DISCOVERY.md](ONPREM_DISCOVERY.md).*

**Goal:** coding agents on your own KVM host, with your own Git server and LLM, and no internet.

**Status:** agent runs work end to end. A host without internet is set up from one file, runs are recorded in an audit log, and boxes come back with their network after a reboot. The demo is rehearsed ([DEMO.md](DEMO.md)). What is left is the demo on the pilot's own servers, and the web page.

## How a run works

```mermaid
flowchart LR
  you["You: onctl board start"] --> box
  subgraph host["Your KVM host"]
    box["Box (microVM)<br/>Claude Code or OpenCode<br/>no real credentials"] -->|only way out| proxy["sandbox-proxy<br/>adds the credentials"]
  end
  proxy --> git["Azure DevOps Server<br/>clone, push, open PR"]
  proxy --> llm["Local LLM"]
  proxy -. blocked .-x net["Everything else"]
```

## Where we are

```mermaid
flowchart LR
  w1["✅ 1. Azure DevOps"] --> w2["✅ 2. Local LLM"] --> w3["✅ 3. Air gap"] --> w4["🔨 4. Demo"] --> w5["⬜ 5. Web page"]
  classDef done fill:#1a7f37,color:#fff,stroke:#1a7f37
  class w1,w2,w3 done
```

| ✅ Works | ⬜ Missing |
| :-- | :-- |
| Task to pull request on Azure DevOps | Demo on the pilot's LLM |
| Claude Code or OpenCode on a local LLM | Web page |
| Credentials stay on the host | |
| Box reaches only what the run needs | |
| Offline install bundle (x86_64) | |
| Own URLs for templates and images | |
| DNS setting for boxes | |
| Audit log of runs | |
| Boxes come back after a host reboot, under the proxy too | |

**RHEL 9:** tested on AlmaLinux 9.9, a rebuild of it, with SELinux enforcing and firewalld on: install without internet, a task to a pull request, and boxes back after a reboot. RHEL itself hasn't been tried.

**Not tried yet:** vLLM on an NVIDIA GPU (tests used vLLM on an AMD one, llama-server, and Gemma 4 31B from OpenRouter).

## Install without internet

On a machine with internet, download the bundle (about 770 MB) and copy it over:

```bash
curl -fLO https://images.onctl.sh/offline/latest/onctl-offline-x86_64.tar
curl -fLO https://images.onctl.sh/offline/latest/onctl-offline-x86_64.tar.sha256
sha256sum -c onctl-offline-x86_64.tar.sha256
```

To make your own, with other images: `onctl host bundle --image <name>`.

On the host:

```bash
tar -xf onctl-offline-x86_64.tar onctl
sudo ./onctl host install onctl-offline-x86_64.tar
```

A bundle with onctl v0.1.46 or older inside says `offline-bundle install` instead of `host install`. A host that has internet access needs no bundle: `sudo onctl host install` downloads what it lacks. It also gives boxes the host's internet access (the `onctl-nat` service), unless firewalld is running; a host set up from a bundle keeps boxes to the egress proxy.

- **Is the host ready?** `sudo /usr/local/bin/onctl host check` goes through everything boxes and agents need (KVM, Firecracker, the kernel and image, the packages, the egress proxy and its firewall rule) and says what is missing and what to do. It changes nothing.
- **The host needs** x86_64, KVM, systemd, and the packages `iproute2 e2fsprogs nftables openssh-client git` from your own mirror (RHEL: `iproute e2fsprogs nftables openssh-clients git`).
- **RHEL?** `sudo` doesn't look in `/usr/local/bin` there: use `sudo /usr/local/bin/onctl`, or a root login shell (`su -`). If firewalld is running, the install gives the boxes' bridge its own zone, `onctl`, with only the egress proxy's port (3128) open. If you turn firewalld on later, run the install again.
- **Git server or LLM with a certificate from your own CA?** Set `upstream_ca` in `/etc/sandbox-proxy/config.yaml` and restart `sandbox-proxy`.
- **LLM on vLLM?** Start it with `--enable-auto-tool-choice` and the model's `--tool-call-parser` (for Gemma 4 `gemma4`, with `--reasoning-parser gemma4`), or the agent can't use its tools. Give it at least 32K of context (`--max-model-len 32768`).
- **To upgrade,** install a newer bundle. Your configuration is kept.
- **Only onctl itself, from a mirror of Docker Hub (Artifactory)?** Set `ONCTL_UPDATE_IMAGE=<mirror>/cdalar/onctl` and run `onctl update`. First install, logins and more: [Install from a registry](docs/install-from-registry.md).
- **Templates or images from your own server?** Set `ONCTL_TEMPLATES_URL` (a URL, or a directory with a copy of [onctl-templates](https://github.com/cdalar/onctl-templates)) and `ONCTL_FC_CATALOG_URL` (a mirror of the image catalog). Both have an onctl.yaml setting, `templates.url` and `fc.catalogURL`.
- **Boxes outside the proxy need your DNS servers?** Set `fc.network.nameservers` (IP addresses) in onctl.yaml. Boxes under `--egress proxy` don't need it.
- **Boxes back after a reboot?** Turn on Start at boot in Settings (`sudo onctl`, then `,`). It needs systemd 250 or newer to bring back the access of boxes under the proxy. A task that was running when the host went down isn't continued: start it again.
- **An audit log?** Set `audit.file: /var/log/onctl/audit.jsonl` in onctl.yaml: who started which task on which repository, and Claude Code's commands (not OpenCode's), one JSON line each ([format](docs/agent.md#audit-log)). What each box asked of the network is in `/var/log/sandbox-proxy/audit.jsonl`.

## Try it

```bash
export ONCTL_ADO_PAT=...
export ONCTL_AGENT=opencode ONCTL_EGRESS=proxy ONCTL_LLM_BASE_URL=http://<llm-host>:8080
onctl -p fc board add --repo https://<host>/<collection>/<project>/_git/<repo> "Fix the login bug"
onctl -p fc board start 1      # the agent works on a new box; it prints the box's name
onctl -p fc board open 1       # attach to watch it; Ctrl-q leaves it working
```

Run it as root on the host.

## Decided

The pilot is the CLI on one host. Egress control ([sandbox-proxy](https://github.com/cdalar/sandbox-proxy)) and the audit log on the host are open source.
