# On-prem in one minute

*As of 2026-12-13. Details: [ONPREM_DISCOVERY.md](ONPREM_DISCOVERY.md).*

**Goal:** coding agents on your own KVM host, with your own Git server and LLM, and no internet.

**Status:** agent runs work end to end. Installing without internet is the main gap. The plan for waves 3–5 still needs approval.

## How a run works

```mermaid
flowchart LR
  you["You: onctl claude --task"] --> box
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
  w1["✅ 1. Azure DevOps"] --> w2["✅ 2. Local LLM"] --> w3["⬜ 3. Air gap"] --> w4["⬜ 4. Demo"] --> w5["⬜ 5. Web page"]
  classDef done fill:#1a7f37,color:#fff,stroke:#1a7f37
  class w1,w2 done
```

| ✅ Works | ⬜ Missing |
| :-- | :-- |
| Task to pull request on Azure DevOps | Offline install bundle |
| Claude Code or OpenCode on a local LLM | Own URLs for templates and images |
| Credentials stay on the host | DNS setting for boxes |
| Box reaches only what the run needs | Audit log of runs |

**Not tried yet:** vLLM, the pilot's LLM server. Tests used llama-server.

## Try it

```bash
export ONCTL_ADO_PAT=...
onctl -p fc claude --egress proxy --agent opencode \
  --llm-base-url http://<llm-host>:8080 \
  --repo https://<host>/<collection>/<project>/_git/<repo> \
  --task "Fix the login bug"
```

Host without internet? Add `--agent-bin <opencode binary>`.

## To decide

1. Is the pilot the CLI on one host (recommended), or the control plane with its dashboard?
2. Are egress control and the audit log open source, or Enterprise?
