---
sidebar_position: 5
---
# On your own hardware, without internet

onctl's sandbox for coding agents runs on a Linux host of yours, with your own Git server
and your own LLM. Each agent works in a microVM of its own. With
`--egress proxy` the only way out of that VM is a proxy on the host, so the
code, the prompts and the credentials stay in your network.

```text
you ── onctl board start ───┐
                            ▼
┌─ your Linux host ─────────────────────────────────┐
│  box (microVM)                  sandbox-proxy     │
│  Claude Code or OpenCode ─────▶ adds credentials ─┼─▶ your Git server
│  no real credentials            the only way out ─┼─▶ your LLM
│                                                   │ ✗ everything else
└───────────────────────────────────────────────────┘
```

- **The agent never holds a credential.** The Git token stays on the host; the
  proxy adds it to the requests the run needs.
- **The box reaches only what the run needs**: its repository and the LLM.
  Anything else is refused and logged.
- **Everything is on record.** onctl's audit log has who ran what on which
  repository, Claude Code's commands and the pull request. The proxy's has every
  request a box made.

The proxy, [sandbox-proxy](https://github.com/cdalar/sandbox-proxy), is open
source, as onctl is.

## What you need

- A Linux host: x86_64, with KVM and systemd.
- The packages `iproute2 e2fsprogs nftables openssh-client git`.
- A Git server: Azure DevOps Server, or GitHub.
- An LLM server the host can reach.

This was tested end to end on hosts without internet: Ubuntu 24.04, and
AlmaLinux 9.9 (a rebuild of RHEL 9) with SELinux enforcing and firewalld on,
with Azure DevOps Server, OpenCode, and a model on llama-server and on vLLM.
RHEL itself and vLLM on an NVIDIA GPU haven't been tried yet: if you do, please
[tell us how it went](https://github.com/cdalar/onctl/issues).

## Install

One file has everything the host needs. Download it where there is internet
(about 770 MB) and copy it over:

```bash
curl -fLO https://images.onctl.sh/offline/latest/onctl-offline-x86_64.tar
curl -fLO https://images.onctl.sh/offline/latest/onctl-offline-x86_64.tar.sha256
sha256sum -c onctl-offline-x86_64.tar.sha256
```

Then on the host:

```bash
tar -xf onctl-offline-x86_64.tar onctl
sudo ./onctl host install onctl-offline-x86_64.tar
```

A bundle with onctl v0.1.46 or older inside says `offline-bundle install`
instead of `host install`.

To upgrade, install a newer bundle: your configuration is kept.

If your Git server or LLM has a certificate from your own CA, set
`upstream_ca` in `/etc/sandbox-proxy/config.yaml` and restart `sandbox-proxy`.

## Run an agent

As root on the host:

```bash
export ONCTL_ADO_PAT=...   # a token with the Code (read & write) scope
export ONCTL_AGENT=opencode ONCTL_EGRESS=proxy ONCTL_LLM_BASE_URL=http://<llm-host>:8080
onctl -p fc board add --repo https://<host>/<collection>/<project>/_git/<repo> \
  "Refuse discounts over 100 percent, and add tests for it"
onctl -p fc board start 1
```

It prints the box's name, and the agent works until there is a pull request.
Follow it on the Board (bare `onctl`), or with:

```bash
onctl -p fc agent status <box>
```

[A coding agent on a box](./agent) has the rest: sessions you attach to, the
flags, and setting them once in `onctl.yaml`.

## Keep a record

```yaml
# onctl.yaml
audit:
  file: /var/log/onctl/audit.jsonl
```

One JSON line per event ([the format](./agent#audit-log)). What each box asked
of the network is in `/var/log/sandbox-proxy/audit.jsonl`.

## Mirrors

- onctl itself, from a mirror of Docker Hub:
  [Install from a registry](./install-from-registry).
- Templates and VM images from a server of yours: `ONCTL_TEMPLATES_URL` and
  `ONCTL_FC_CATALOG_URL`, or `templates.url` and `fc.catalogURL` in
  `onctl.yaml`.
