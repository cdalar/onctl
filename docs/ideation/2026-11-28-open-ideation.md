---
date: 2026-11-28
topic: open-ideation
mode: repo-grounded
---

# Ideation: onctl — Open Exploration

Surprise-me run, no focus specified. 45 raw ideas from 6 divergent frames → 26 after dedupe → 7 survivors. (Markdown companion to `2026-11-28-open-ideation.html`.)

## Grounding Context

**Codebase Context.** `onctl` is a Go CLI + k9s-style TUI managing VMs and microVMs across 11 backends (aws, azure, gcp, hetzner, ovh, boxes/e2b, firecracker, cloud-hypervisor, apple container, openshell, static-ssh) plus `onctl claude`, a harness that runs Claude Code sessions on disposable boxes. The core is one interface — `cloud.CloudProviderInterface` (`pkg/cloud/cloud.go:248-275`) — whose lifecycle methods take no `context.Context` (77 `context.TODO()` sites verified), behind a `Vm` union whose fields mean different things per provider (three documented `SSHReady` semantics at `cloud.go:46-58`). A refactor is in flight routing all lifecycle calls through `pkg/box` — "onctl as a library" for the boxctl.io host service (PRs #1348→#1363) — but the facade admits *one process gets one set of Settings* (`pkg/box/box.go:50-51`). Activity is near-daily (390 commits/3mo), concentrated in `pkg/cloud`, CI, and `pkg/box`; the Azure/GCP/OVH adapters have zero tests; the runs board is honest that on most providers it cannot see what agents are doing (`cmd/runs.go:24-26`); idle-TTL is a boxes-only trick (`cmd/claude.go:181`).

**External Context (web research, value: high).** Compute rates have converged ($0.0504/vCPU-hr at E2B and Daytona) and differentiation moved to lifecycle semantics (memory-preserving pause, VM fork), billing-on-idle, and self-host/BYOC. Snapshot/branch is an emerging agent primitive (Morph Infinibranch, Daytona fork, CodeSandbox hibernate) but transcript-level replay tooling is commoditizing while nothing forks the whole machine. exe.dev proves SSH-as-control-plane; k9s proves one-window fleet UX; no OSS tool spans public clouds *and* local microVMs in one fleet surface, unified fork semantics across heterogeneous backends, or a backend-routing agent harness with egress-brokered credentials — the three gaps onctl sits at the intersection of.

## Topic Axes

Decomposition skipped — surprise-me mode.

## Ranked Ideas

### 1. Make pkg/box a true kernel: one process, N providers

**Description:** Replace the process-wide viper write in `box.New()` with per-client scoped config and credentials, so a single embedded process can hold a Hetzner client and an AWS client and a local fc client at once. Decide it now, while the in-flight refactor is already rewriting every lifecycle call site.
**Basis:** `direct:` `pkg/box/box.go:50-51` states the ceiling in its own doc comment — "one process gets one set of Settings, whatever the number of Clients" — implemented as a `viper.Set(k, v)` loop over global state (`box.go:74-76`); `cmd/root.go:96-118` resolves exactly one provider per command, exiting 1 otherwise. Verified by the fresh-context verifier.
**Rationale:** Every other ambition in this document — fleet view, cost routing, a single-process MCP server, boxctl's multi-tenant control plane — silently depends on two providers being live in one process. The library facade exists precisely so external programs don't shell out per provider; the first non-trivial embedder hits this wall. Cheapest moment it will ever have: the call sites are moving anyway.
**Downsides:** Touches every adapter and the config-resolution plumbing at once; risk of widening the #1348–#1363 refactor; viper's globals are referenced widely.
**Confidence:** 85%
**Complexity:** High

```mermaid
flowchart LR
  subgraph today["today — per provider"]
    p1["process + viper"] --> h1[hetzner]
    p2["process + viper"] --> a1[aws]
  end
  subgraph proposed["proposed — one kernel"]
    k["pkg/box: per-client config"] --> h2[hetz]
    k --> a2[aws]
    k --> f2[fc]
  end
```

### 2. `onctl fork`: branch a run, don't restart it

**Description:** Add a `Forker` capability interface and `onctl fork <vm> [--n 4]` — snapshot a live box and spawn N new boxes from its disk state (memory snapshot where the backend supports it) — wired into `onctl claude` so parallel fix-attempts branch from one in-progress machine state instead of cold-restarting.
**Basis:** `direct:` the repo already records clone lineage for fc/ch (`pkg/cloud/cloud.go:39-42`: BaseImage is the rootfs the disk "was cloned from at Deploy time"), its own interface docs enumerate three lifecycle modes with the fourth missing (`cloud.go:209-212`), and Hetzner's pause already builds disk-snapshot machinery per provider (`cloud.go:253-256`). `external:` Morph Infinibranch's snapshot→branch→parallel-attempts (<250ms) and Daytona's VM-fork snapshots; the research flags "unified snapshot/fork semantics across heterogeneous backends" as an open gap nothing OSS covers.
**Rationale:** Four of six frames landed here independently — the strongest cross-frame convergence of the run. Disposable compute for parallel attempt exploration is the emerging workload shape, and onctl is positioned to fork the *whole machine* — repo, dotfiles, running services, memory — across backends no one else spans.
**Downsides:** Cross-backend resume needs snapshot-compatibility typing before it is trustworthy (see C1); snapshot storage and uniqueness-regen costs; per-provider support will be lumpy at first.
**Confidence:** 75%
**Complexity:** High

```mermaid
gitGraph
  commit id: "golden box"
  branch attemptA
  checkout main
  branch attemptB
  checkout main
  branch attemptC
  checkout attemptA
  commit id: "merge"
  checkout attemptB
  commit id: "discard" type: REVERSE
  checkout attemptC
  commit id: "merge"
```

### 3. One fleet view across all 11 backends

**Description:** A concurrent `onctl ls --all` and one TUI window that fans out to every configured provider, each row stamped with its provider and declared capabilities, plus a persisted kubectl-style "current context" promoted from the TUI's internal last-picked-provider memory to a real user concept.
**Basis:** `direct:` `cmd/root.go:85` initializes exactly one provider per command; `root.go:66-69` shows a de-facto context already exists — the provider last picked in the TUI — but only for the TUI's convenience. `external:` the research's stated open gap verbatim: nothing OSS ships one fleet TUI spanning public clouds and local microVMs; k9s's one-window playbook; exe.dev proves single-surface fleet consumption works.
**Rationale:** "Where did I leave a box running (and paying)?" is the most common operator question a fleet tool answers, and no current onctl surface can answer it in one invocation. This converts the 11-backend breadth from maintenance liability into the headline product claim — the single pane the outside world does not have.
**Downsides:** Architecturally depends on idea 1; concurrent fan-out must degrade gracefully when providers are slow or credentialed-out; one column set over divergent semantics needs idea 7.
**Confidence:** 80%
**Complexity:** Medium

### 4. Context-first interface: cancellable cloud operations, now

**Description:** Thread `context.Context` through `Deploy/Destroy/Pause/Resume/List` as the first parameter and put retry/timeout middleware at the `pkg/box` chokepoint, retiring the 77 `context.TODO()` call sites while the refactor is already touching every one of them.
**Basis:** `direct:` no lifecycle method takes ctx (`pkg/cloud/cloud.go:248-275`) while the newer `Dialer` does (`cloud.go:237-239`) — the repo already knows the pattern; unbounded waiter polls live at `pkg/cloud/aws.go:275` and `hetzner.go:205`. `external:` AGENTS.md mandates checking cancellation in long-running cloud calls — the interface currently makes the convention unimplementable.
**Rationale:** Ctrl-C today can't stop an in-flight provisioning without orphaning resources. Freezing a context-less API into the public library surface strands every embedder's HTTP handler with no way to cancel a wedged call. The cost of retrofitting grows monotonically with each consumer that lands — the window is now.
**Downsides:** A breaking change across all 11 adapters on a schedule that must sync with the #1348–#1363 refactor; cancellation mid-provision needs careful partial-resource cleanup semantics.
**Confidence:** 85%
**Complexity:** Medium

### 5. Wake-on-SSH: always reachable, almost never running

**Description:** Promote the boxes-only idle trick to fleet policy: onctl owns an idle reaper (keyed to real agent work, not ssh relay bytes), and because every connection already funnels through `onctl ssh-proxy`, connecting to a paused box transparently resumes it — on any provider that implements Pause/Resume.
**Basis:** `direct:` `cmd/claude.go:181` gates `--idle-ttl` to "boxes only" and `claude.go:501` warns other providers' VMs "aren't paused on their own"; the wake half already exists at `cmd/sshproxy.go:32` ("A paused box is resumed first"); `cloud.go:253` documents Pause as stopping cost accrual. `external:` kindling-style "sleep on disk at 0 RAM, wake ~30ms" and the market's billing-on-idle shift.
**Rationale:** Compute rates have commoditized; lifecycle semantics are where products differentiate. A fleet where 95% of boxes are frozen but indistinguishable from running — serverless SSH — lets hundreds of parked agent sessions live overnight at near-zero cost, on hardware you own or rent anywhere.
**Downsides:** Pause semantics genuinely differ per backend (Hetzner snapshots-and-deletes; some bill stopped instances); needs a work-aware idle signal (the reaper's traffic-count flaw is admitted at `claude.go:64-65`); a daemon or host-agent job must own the policy.
**Confidence:** 70%
**Complexity:** Medium

```mermaid
sequenceDiagram
  participant U as user/agent
  participant P as onctl ssh-proxy
  participant C as cloud/provider
  U->>P: ssh box7
  P->>C: state?
  C-->>P: paused (snapshot)
  P->>C: Resume
  C-->>P: running
  P-->>U: connection handoff
```

### 6. The machine-first contract: onctl for agents

**Description:** Declare a versioned machine-facing surface: complete `--output json` coverage, an `errors.Is`-matchable error taxonomy, idempotency keys on lifecycle verbs, runtime-enumerable capabilities, and `onctl mcp` exposing box verbs as tools. The human TUI becomes a generated view of that contract, not the product's heart.
**Basis:** `direct:` the library's own header names non-CLI callers as the point (`pkg/box/box.go:3-5`); `cloud.Vm.Stdio` already anticipates "a server passes buffers to capture the output instead" (`cloud.go:277-283`); capabilities are already discovered by enumerable interface assertion (`pkg/box/capabilities.go:32-50`) and negotiated machine-to-machine in host-agent facts — the shape exists, no wire surface exports it. `external:` the agent-experience discourse (CLIs win because agents consume CLIs); ComputeSDK/VibeKit abstraction layers forming; thin human-wrapper harnesses dying (Vibe Kanban's shutdown) while agent-facing APIs grow.
**Rationale:** onctl's own biggest consumer is already an agent (`onctl claude` is a bespoke single-agent harness over a CLI designed for a human keyboard). Productizing the contract makes every agent framework a client of the 11-backend kernel — the compounding consumer base the pkg/box pivot is betting on, made visible.
**Downsides:** Public-contract maintenance burden; agent-operated fleet ops raises the security bar (pairs with the zero-credential idea); single-provider coupling must fall first (idea 1).
**Confidence:** 70%
**Complexity:** Medium

### 7. Prove the breadth: conformance suite + declared capabilities

**Description:** One parametrized contract suite every adapter must pass — pause/resume round-trips, the SSHReady truth table, List/ListPaused disjointness — run against recorded mocks in CI and cheap real instances nightly, with results exposed as a declarable per-provider capability set the CLI and TUI gray actions against (absorbing the `onctl doctor` readiness-report idea).
**Basis:** `direct:` interface comments document divergent semantics in prose only (`cloud.go:46-58` — three meanings of one field; `cloud.go:262-265` — the ListPaused contract is a sentence); zero test files in `internal/providerazure/gcp/ovh` confirmed; `pkg/box/capabilities.go` probes abilities one-at-a-time instead of enumerating them. `external:` the OCI runtime conformance-suite pattern; the repo's own accepted mocked-client testing direction (PR #1344).
**Rationale:** onctl's moat is 11-backend breadth, and breadth is only credible if uniformity is provable. Per-backend bespoke tests cost O(backends × capabilities) to keep honest; a conformance gate costs O(capabilities) plus one registration per backend — the curve flips at exactly the scale onctl is at, and turns "does provider X support pause?" from folklore into a fact every surface (fleet view, MCP contract, boxctl dashboard) can branch on.
**Downsides:** Writing the contract forces hard semantics decisions (where idea 4 and this interact); fixture maintenance; nightly real-cloud spend.
**Confidence:** 80%
**Complexity:** Medium

### Cross-cutting combinations

| ID | Combination | Fuses |
|----|-------------|-------|
| C1 | Git-for-machines: fork as primary verb with typed snapshot-compatibility manifests ("transplant crossmatch" from Firecracker's documented host-matching rules) so resume-anywhere is a promise, not folklore | #2 + compatibility typing |
| C2 | Serverless-SSH fleet: wake-on-connect + declared teardown cascades + work-aware idle TTL — the economics engine for parked agent fleets | #5 + teardown receipts |
| C3 | Agent-operable kernel: the machine-first contract standing on per-client multi-provider config — every downstream surface becomes a skin of one kernel | #6 + #1 |
| C4 | Fleet-trust engine: conformance suite + canonical state machine + local intent ledger ("providers send statements, onctl keeps the books") | #7 + state machine + ledger |
| C6 | Enterprise agent sandbox: zero-credential boxes (egress-brokered secrets), host-agent as universal session-status channel, durable runs | credential brokering + #6 |
| C7 | Bisectable agents: rollback-netcode-style replay (transcript + environment snapshot pairs; real prior art: Gauge's gaffer, LangGraph time-travel) + fork + consensus runs | #2 + replay + ensemble |
| C8 | BYOC import wedge: import-first parity (auction/dedicated/home-lab hosts gain lifecycle via host-agent) + dial-out networking + wake-on-SSH | #5 + import-first + dial-out |

## Rejection Summary

All 45 raw candidates were checked by a fresh-context verifier; `direct:` citations were spot-read against the repo. Corrections applied to survivors are folded into their cards above.

| # | Idea | Reason Rejected |
|---|------|-----------------|
| 1 | Price-following scheduler (relocate fleet to cheapest backend) | Basis refuted by verification — "cost fields inert" is false (Hetzner fills them, AWS/Azure zero them); live-workload relocation across backends skips the feasibility step; below ambition floor. |
| 2 | Provider-driver plugin ABI | Premise refuted — providers are a two-layer split (pkg/cloud + internal helpers), not duplicated drivers; the ABI solves a distribution problem the repo doesn't have. |
| 3 | Ensemble runs (disagreement-as-signal) | Mechanism citation failed verification; the variance-is-output step is asserted, not grounded — lives on inside combination C7. |
| 4 | Replayable agent runs | Transcript+environment-snapshot pairing lacks repo grounding standalone; survives inside C7 with corrected prior art (gaugeio/gaffer, LangGraph). |
| 5 | Snapshot compatibility typing | Sound after citation fix, but a dependency of fork rather than a direction on its own — folded into C1. |
| 6 | Zero-credential boxes (egress-brokered secrets) | Valid, corrected cite (agent_test.go:225); outscored on leverage as a standalone — the security half of combination C6. |
| 7 | `onctl doctor` readiness command | Practical but absorbed: capability declarations from idea 7 produce the same report almost free. |
| 8 | Harness-is-the-product positioning pivot | Better handled as a brainstorm variant, not a product improvement — a strategy conversation for ce-brainstorm. |
| 9 | Import-first fleet parity | Sound on corrected cites; heavy and depends on ideas 1 + dial-out networking; carried by combination C8. |
| 10 | Dial-out-first networking (no public IPs) | Strong security payoff but the largest infrastructure lift of the set; deferred into C8. |
| 11 | Durable runs (mutation = observable Run object) | Already half-shipped in host-agent typed jobs; natural later extension once ideas 1 and 4 land; part of C6. |
| 12 | Runtime Capabilities() enumeration | Merged into idea 6 (machine-first contract) and idea 7 (declared capabilities). |
| 13 | Normalized lifecycle state machine | Correct diagnosis; a component of C4 rather than a direction on its own. |
| 14 | Fleet ledger + reconcile drift view | Sound and architecturally heavy; its payoff ships with C4 — largest pivot on the table, needs its own conversation. |
| 15 | `onctl recall` (airworthiness directives) | Needs template-lineage discipline (digest-pinned images) before it can enumerate anything. |
| 16 | Teardown cascades + receipts | Real hygiene (destroy swallows per-VM errors, verified); lands naturally as part of C2's idle economics. |
| 17 | Consolidate local-VMM duplication | Premise refuted by two agents and the verifier: the cited cmd/fc.go, cmd/ch.go split no longer exists in this checkout. |
| 18 | Docs pages for undocumented commands | True gap but listicle-grade — below the ambition floor for this document. |

---

Composed 2026-11-28T20:04Z by ce-ideate (surprise-me, repo-grounded) from the user's open-ended request against onctl @ `543b437`. Grounding: repo scan + fresh web research (12 sources across the agent-sandbox, microVM, and fleet-TUI landscape). Markdown companion to the HTML artifact of the same run.
