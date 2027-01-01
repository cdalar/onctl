# Agent sandbox landscape (December 2026)

Market scan of hosted microVM / agent-sandbox providers, for positioning onctl
boxes. Collected 2026-12-06 with Firecrawl (web search + page scrape).

> Every source below is published by a vendor that also ranks itself. Treat
> cold-start figures and feature claims as vendor claims and verify against the
> vendor's own docs and pricing pages before relying on them.

> Checked against the vendors' own pages on 2026-12-28: several rows are wrong
> or outdated. See [the corrections](2026-12-28-ai-sandbox-market.md#agent-sandbox-landscape-2026-12-06).

## Sources

| # | Source | Takeaway |
|---|---|---|
| 1 | [Vercel: Compare the seven best AI sandbox providers](https://vercel.com/i/ai-sandbox-providers) | Vercel Sandbox, E2B, Daytona, Modal, Cloudflare Sandboxes, Blaxel, Fly.io Sprites; one-to-one KB guides vs Upstash Box, Freestyle, Railway. Vercel-authored. |
| 2 | [Control Plane: Best code execution sandboxes (2026-10-26)](https://controlplane.com/blog/post/best-ai-agent-sandboxes-2026) | Frames the choice on five criteria: isolation boundary, startup/resume time, session limits, network reach, pricing model. Control Plane-authored. |
| 3 | [Upstash: 15 providers compared](https://upstash.com/blog/ai-agent-sandbox-providers-compared-2026) | Broadest matrix: isolation, persistence, agent tooling, deployment, cost. Upstash-authored (sells Box). Basis for the table below. |
| 4 | [Northflank: Best microVM sandboxes for coding agents](https://northflank.com/blog/best-microvm-sandboxes-for-ai-coding-agents) | Use-case picks: E2B for pause/resume with memory, Vercel for Firecracker + persistent fs, Fly Sprites for persistent workspaces, Docker Sandboxes for local microVMs. |
| 5 | [Fly.io: Where to run agent code](https://fly.io/learn/agent-sandbox-providers/) | Three product shapes: stateless code runner, persistent computer, fleet control plane. Notes Modal's 5-minute default lifetime and Cloudflare's wipe-on-stop. |

**Overall read:** Firecracker is the default isolation boundary; providers now
compete on what survives idle time (nothing / filesystem / filesystem + memory)
and on billing basis rather than raw boot time.

## Provider comparison

From [Upstash's comparison](https://upstash.com/blog/ai-agent-sandbox-providers-compared-2026)
(published 2026-09-17). Cold starts are vendor claims except Box, which Upstash
measured itself. Runloop omitted: winding down, customer support ended 2026-11-13.

| Provider | Isolation | Cold start | Billing | Idle cost | Session cap | Survives pause |
|---|---|---|---|---|---|---|
| Upstash Box | Hardened container | ~2.5s create, ~0.4s resume | Active CPU only (memory free) | $0.10/GB-mo storage | None | Files, env, git state |
| Daytona | Container (VM option) | <90ms | Wall-clock CPU + RAM | Disk only | None | Files (memory on VMs) |
| E2B | Firecracker | ~150ms | Wall-clock CPU + RAM | $0 | 1h Hobby / 24h Pro | Files + memory + processes |
| Vercel Sandbox | Firecracker | "Milliseconds" | Active CPU + memory | $0.08/GB-mo snapshots | 45m / 24h per session | Files (auto-snapshot/resume) |
| Modal | gVisor (VM option) | <1s | Wall-clock | No pause state | 24h | Nothing (snapshots only) |
| Cloudflare Sandbox | Firecracker (container inside) | 1–3s | Active CPU + memory | $0 + R2 | Stops on idle (max 6h timeout) | Nothing by default; snapshots beta |
| Blaxel | microVM | ~25ms resume | Memory GB-s while active | $0.20/GB-mo snapshots | None | Files + memory + processes |
| Namespace | microVM, own metal | 0.8s | Wall-clock units | $0.20/GB-mo storage | 3h / 5h / 24h | Files |
| Beam | gVisor/runc (microVM opt-in) | ~0.5s | Wall-clock CPU + RAM | Billed until TTL | None | Nothing; snapshots |
| Tensorlake | Firecracker / Cloud Hypervisor | "Few hundred ms" | Active CPU (20% min) + RAM + disk | $0.07/GB-mo snapshots | 2h / 24h / unlimited | Files + memory + processes |
| Northflank | Kata + Cloud Hypervisor | <1s | Wall-clock CPU + RAM | Volume storage | None | Files |
| Freestyle | KVM VM | ~65ms | Wall-clock CPU + RAM | Storage only | None | Files + memory + processes |
| Fly Sprites | Firecracker | 1–2s create, 0.1–0.5s wake | Actual CPU + RAM use | $0 | None | Files (100 GB); memory while warm |
| Koyeb | microVM, bare metal | <250ms | Wall-clock per instance | $0 at zero scale | 24h max | Nothing |

### Notes from the comparison

- **Billing basis matters more than cold start at scale.** Wall-clock billing
  charges while the sandbox waits on a model; active-CPU billing (Box, Vercel,
  Cloudflare, Tensorlake, Fly) does not.
- **Built for pause/resume:** Blaxel, Box, E2B, Tensorlake, Vercel. Only E2B,
  Blaxel, Tensorlake and Freestyle restore memory and processes, not just files.
- **Egress closed by default** only on Freestyle and Cloudflare SDK 1.0; everyone
  else starts open.
- **GPUs:** Beam, Daytona, Koyeb, Modal, Northflank (Tensorlake on request).
- **Secrets off the sandbox** (host/egress-proxy header injection) is now common:
  Daytona, E2B, Vercel, Modal, Cloudflare, Blaxel, Namespace, Beam, Northflank,
  Freestyle, Fly Sprites, Box.
