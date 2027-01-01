# AI sandbox and agent management: market research (December 2026)

Scope: onctl as a package for sandboxing and managing coding agents (box, egress proxy, credentials, audit log, board, harness, offline install). Multi-cloud VM management is left out.

## Short answer

- **The need is real.** Government guidance now asks for almost exactly this package, and the agents' own built-in sandboxes keep being escaped.
- **The parts are free.** A microVM with an egress allowlist and credential injection, and a board of tasks that end in pull requests, are each given away by large vendors and by dozens of open-source projects. Neither can be sold on its own.
- **One gap is left, and it is narrow.** Nobody found sells or documents all of it together for a host without internet on Azure DevOps Server. Microsoft itself leaves Server without AI.
- **The weakest point is the model, not the sandbox.** The open model that fits one GPU resolved 29.7% of fresh tasks where the best closed model resolved 82.7%, and OpenCode on vLLM still has open loop bugs.
- **The window is short.** Coder documents three of the four parts already, and GitHub, IBM, Devin and Factory all shipped air-gapped agents in 2026.

## How this was made

Five research passes on 2026-12-28 read vendor docs, pricing pages, GitHub, NVD, press and forums. I then opened the sources for the claims the conclusions rest on.

- **✓** means I checked the claim at its source myself.
- No mark means one research pass read it from the named page and I did not re-open it.
- No tool was run. Every statement about what a product does comes from its own docs.
- Latency figures are vendor claims throughout. No independent measurement was found.

## What the earlier documents got right and wrong

### [Agent sandbox landscape, 2026-12-06](2026-12-06-agent-sandbox-landscape.md)

Its table came from one vendor's blog post. Prices mostly hold; several structural claims do not.

| Claim | Verdict |
|---|---|
| Runloop is winding down, support ended 2026-11-13 | ✓ Right ([its docs](https://docs.runloop.ai/docs/devboxes/start-stop)) |
| E2B and Daytona both charge $0.0504 per vCPU-hour | Right ([E2B](https://e2b.dev/pricing), [Daytona](https://www.daytona.io/pricing)) |
| Modal bills wall-clock | Outdated: it bills the larger of what you request and what you use ([pricing](https://modal.com/pricing)) |
| Modal keeps nothing across a stop | Partly outdated: memory snapshots exist, kept 7 days |
| Cloudflare bills active CPU and memory | Wrong: CPU by use, memory and disk by what is provisioned ([pricing](https://developers.cloudflare.com/containers/platform/pricing/)) |
| Cloudflare runs Firecracker | Not stated: its docs say "microVM" only |
| Egress is closed by default only on Freestyle and Cloudflare | Partly wrong: Daytona's two lower tiers are restricted too; Freestyle is implied, not stated |
| Twelve vendors inject secrets at an egress proxy | Right for nine checked; wrong for Namespace, where the secret is an environment variable; Beam and Northflank not checked |
| Daytona: container, VM option | Right, but **its open-source repository is archived** ✓: development moved to a private codebase in June 2026 |
| Cold starts for Upstash, E2B, Vercel, Modal | Not on their docs or pricing pages |

Missing from it: the hosted sandboxes that AWS (Lambda MicroVMs), Azure (Container Apps Sandboxes), Docker, Anthropic (Managed Agents) and OpenAI launched in 2026.

### [Open ideation, 2026-11-28](../ideation/2026-11-28-open-ideation.md)

It says nothing open source offers "a backend-routing agent harness with egress-brokered credentials". **This is false today.** At least ten open-source tools keep the real secret outside the sandbox and inject it at a host proxy: OpenShell, microsandbox, smolvm, matchlock, gondolin, shuru, boxlite, CubeSandbox, nono and Anthropic's sandbox-runtime. OpenShell also routes inference.

### [Minimum sellable product, 2026-12-22](../plans/minimum-sellable-product.md)

| Claim | Verdict |
|---|---|
| Claude Code's terms "expect every user to have their own login" | ✓ Roughly right, loosely worded. Preinstalling it in a product is allowed under Anthropic's Commercial Terms if the binary is unmodified and "each end user must authenticate with their own Anthropic API key, Claude subscription plan credentials, or 3P inference provider credential" ([legal page](https://code.claude.com/docs/en/legal-and-compliance)). So a credential, not necessarily a login. |
| Claude Code on a local model is a terms problem | ✓ Not stated as prohibited. Anthropic "doesn't support routing Claude Code to non-Claude models through any gateway" ([docs](https://code.claude.com/docs/en/llm-gateway)). Unsupported is reason enough to ship OpenCode only. |
| OpenCode is MIT | Right: `anomalyco/opencode`, MIT, 237,000 stars, a release every day or two |
| A buyer exists who may not send code outside | Supported indirectly, not sized. See [Demand](#demand). |
| Sell per host per year | A unit infrastructure buyers know (RHEL, Proxmox, Ubuntu Pro). No AI coding vendor prices this way; they charge per user. |

The plan does not mention the model's quality as a risk. It is the largest one found.

## The market in four layers

### 1. Hosted sandboxes

Not onctl's market, but it sets expectations and prices.

- **Price has converged** at about $0.05 per vCPU-hour (E2B, Daytona); Docker's cloud is $0.07 ✓.
- **This is where the money is.** Modal raised $750M at $15.75B (October) and says sandboxes are about a third of its revenue. Daytona raised $60M at $1B (October). E2B states a run rate above $100M, up from $8M a year before (its own figure, unaudited).
- **The hyperscalers and model vendors all entered in 2026:** AWS, Azure, Docker, Anthropic, OpenAI, Google (GKE Agent Sandbox).
- **Self-hosting is shrinking at the leaders.** Daytona closed its source ✓. E2B retired its multi-node self-host and says an air-gapped private cloud is "in development"; its single-host "Embed" is Apache-2.0.
- **Exits and failures:** Runloop wound down ✓. OpenAI bought Ona, formerly Gitpod (sources differ on the month). Baseten is reported to have bought Blaxel.
- E2B's CEO wrote in October that "sandboxes, as the industry defines them today, are dead": the bare sandbox is treated as a commodity by the vendor that led it.

### 2. Sandboxes on your own machine or server

This is the layer the earlier notes thought was open. It is the most crowded one.

| Product | What it gives | What it lacks, against onctl's package |
|---|---|---|
| **Docker Sandboxes** | MicroVM per sandbox, deny-by-default network rules, credentials injected by a host proxy. "Local sandboxes on your laptop are free" ✓ | Needs a Docker sign-in, so no air gap. No board or pull-request flow. Audit export only in the paid governance plan. |
| **OpenShell** (NVIDIA origin, Apache-2.0, 22,800 stars ✓) | The deepest policy engine: per-connection checks, request signing, audit events in a standard format, four runtimes including microVM | No board, no bundled agent, no snapshots. Version 0.1.x. |
| **Coder** (AGPL, 17,700 stars ✓) | Self-hosted control plane, agents that deliver pull requests, runs in "an air-gapped network", "any OpenAI-compatible endpoint" ✓ | You assemble the sandbox from templates (Kata, gVisor, a proxy). Kubernetes and Terraform weight. Its agent firewall is being phased out. |
| **E2B Embed** | Firecracker on one Linux host, pause and fork | An SDK, not a coding-agent product. |
| microsandbox, smolvm, CubeSandbox, matchlock, gondolin, shuru, boxlite | MicroVM, allowlist and credential injection as a library or CLI | No tasks, pull requests or audit reporting. Several call themselves beta or experimental. |
| Built into the agents (Claude Code, Codex, Cursor, Copilot CLI, Gemini CLI) | Process-level sandbox, free | Not a VM. In one vendor's published test the GitHub token stayed readable inside Claude's and Codex's sandboxes. |

onctl already has an `openshell` provider. The sellable-product plan removes it.

**What none of them does in one product:** the box, the proxy, the audit log, the agent and the board, installed from one file on a plain Linux server without a vendor account, Kubernetes or internet.

**What several do better than onctl can:** policy depth and audit formats (OpenShell), native macOS and Windows (Docker, smolvm), fork and memory snapshots (E2B), and the trust that comes from a foundation, a large vendor or weekly qualified releases.

### 3. Managing many agents

- **Crowded and free.** At least 25 maintained open-source orchestrators; five have more than 29,000 stars (Orca 218,000 ✓, t3code, Vibe Kanban, Paseo, Happy). Claude Code ships worktrees and a view of many sessions itself.
- **Nearly all isolate with git worktrees,** which do not sandbox a process. No maintained open-source one documents a local microVM per task.
- **No terminal board with traction** goes from a task to an isolated box to a pull request. The terminal tools are session lists.
- **2026 removed most independents.** Terragon and the company behind Vibe Kanban shut down and both named money: "the vast majority are free users and we couldn't find a business model". Conductor, Ona, Cline, Kilo and Cursor were bought. Dagger archived container-use ✓. Cursor's docs now redirect to docs.grok.com ✓.
- **Users will not pay for the layer alone.** A Reddit thread asking whether people would pay for an orchestrator got mostly "no"; the top answer was "Yes, I pay for Claude Code."
- **What users do complain about** is review load, and that worktrees don't isolate the environment (ports, secrets, databases). A box per task answers the second.

### 4. Coding agents on your own servers

Ranked by closeness to air gap, task to pull request, sandboxed runs and Azure DevOps Server together:

| Product | Air gap | Task to pull request | Sandbox | Azure DevOps Server |
|---|---|---|---|---|
| **Coder Agents** (generally available since September) | Yes, documented ✓ | Yes | Your template's choice | "Azure DevOps" listed; Server not stated |
| **OpenHands Enterprise** | Self-hosted; air gap not stated | Yes | Container | ✓ "Azure DevOps Server is not covered by this integration" |
| **Factory**, air-gap build | Yes, through sales | Command-line agent | Advises a container or VM | Not verified |
| **Devin**, federal build | Yes, beta, desktop and CLI | Not in that build | Not stated | Read-only connections mentioned |
| **IBM Bob**, self-hosted | Yes, needs OpenShift | Not stated | Not stated | Not stated |
| **GitHub Copilot CLI** on Enterprise Server 3.23 | ✓ Yes, generally available, with vLLM or Ollama | Command-line agent | Process-level | GitHub Enterprise Server only |
| **GitLab Duo Agent Platform** | Yes, with an offline licence | Yes | Not read | GitLab only |

**Azure DevOps Server is supported and without AI.** Microsoft patches it monthly and released a new candidate in October with no AI feature. Its support wrote on 2026-12-21 that Copilot review is "documented for Azure DevOps Services only". The maintainers of its Azure DevOps tool server "do not have plans to support on-prem". Microsoft's stated direction: "GitHub remains the home of the most complete agentic development experience."

Tabnine, long the air-gapped incumbent, was bought by a testing company, and Sourcegraph is retiring Cody.

## Demand

### What supports it

- **Guidance names the package.** The Five Eyes agencies' joint guidance (May 2026) says ✓: "Use sandboxing, restricted egress and credential brokering so compromise of the model does not automatically become system compromise", a "disposable virtual machine", and approval boundaries "enforced by the harness or surrounding infrastructure, not by model judgement alone" ([source](https://www.cyber.gov.au/publication/careful-adoption-of-agentic-ai-services)). The UK's top network level is "no external network access, with the model hosted locally".
- **Built-in sandboxes fail in one repeated way.** More than ten vulnerabilities in Claude Code and Cursor through 2026 let the agent write something that a trusted program outside the sandbox later ran. A VM for the whole session removes that class.
- **Permission prompts don't work, by the vendor's own numbers.** Anthropic: users approve 97% of prompts, and "25% of interactive sessions start in bypass permissions mode" ✓.
- **Malware now targets agents.** npm packages and seeded repositories (Nx in 2025, Miasma in June, AI Hulud in December) make agents hunt for credentials. A box that holds none handles this well.
- **Privacy is why large firms hold back:** among companies not planning autonomous agents, 57% of large ones name data privacy and security (JetBrains, which sells such tools).
- **Gartner** published a market guide for this category in May: under 10% of its audience uses a development sandbox today, 70% by 2030 (read through Docker's marketing page only).

### What weakens it

- **The package does not stop the best-known losses.** The production databases deleted in 2025 and 2026 were deleted with credentials the agent was meant to have. A proxy would have injected them.
- **No regulation requires it.** The EU AI Act's high-risk rules were moved to December 2027 and software development is not on the list. NIST has nothing final. ENISA's draft does not mention sandboxing.
- **Nobody could be found who pays for a self-hosted agent sandbox.** In about 590 forum comments, most people use Docker, a VM they set up themselves, or nothing. "Hardly anyone does it in practice, save for a vocal minority online."
- **The free substitute improves.** Claude Code made a classifier ("auto mode") the default in August; it needs no sandbox.
- **The number of air-gapped development teams is unknown.** No survey sizes it and no public tender for an air-gapped coding assistant was found. Barclays and Citi are adopting cloud agents.
- **The sandbox itself is attack surface.** Docker's credential proxy sent stored keys to an attacker-chosen host (CVE-2026-136998 ✓). A host-kernel flaw (CVE-2026-99999) leaked host memory from Vercel's Firecracker sandboxes. Whoever sells a sandbox owns its patch speed.

### The model

- **Fresh tasks** (SWE-rebench, final update, ✓): Qwen4-35B-A3B, which fits one 48 GB GPU, resolved 29.7%. The leader resolved 82.7%. A larger open model reached 55% and needs about four large GPUs.
- **Tool loops still break:** open issues in December on vLLM (endless tool calls with thinking on) and OpenCode (the agent stops on a turn with reasoning only).
- **The demo's 6 of 6** was on rehearsed tasks. It says nothing about a buyer's own backlog.
- One GPU feeds few agents at once: a competitor measured 1.7 requests in parallel at 65,000 tokens of context.

## Money

- **Raised in 2026:** about $1.34B for sandbox and runtime companies, $1.1B of it Modal; about $645M for agent security companies. Buyers are OpenAI, Baseten, and large security firms.
- **None of it is self-hosted licence revenue.** It is hosted usage, or teams being bought.
- **Price floors for on-prem coding products** are per user or flat and high: OpenHands $6,000 a year for ten users, Sourcegraph from $16,000, Coder $50,000 on a marketplace. A host at a few thousand a year is below all of them.
- **Selling to regulated buyers costs more than a small vendor earns at first:** a first security audit report at $25,000 to $50,000 and 6 to 12 months, and sales cycles of 9 to 18 months (vendor and agency figures).

## What this means for onctl

1. **Stop describing the sandbox or the board as the product.** Both are free elsewhere and better funded. What can be sold is the assembled, supported whole for one kind of buyer.
2. **The buyer in the sellable-product plan is the right one, and Azure DevOps Server is the reason.** It is the only part no competitor documents. Depth there (branch policies, work items, pull-request comments, Server 2022 and the current release) is cheap for onctl and unattractive for the large vendors, whose owner is steering customers to GitHub.
3. **Prove the model before anything else.** Run the buyer's real backlog, not the demo, on the model they can host, and publish the success rate. If it is near 30%, the product is a supervised assistant, not "a task that ends in a pull request", and should be sold as that.
4. **Decide whether air gap is a requirement or a limit.** Teams that keep code inside but may reach a model through their own cloud tenant get a strong model and remove the largest risk. Whether the pilot buyer allows that is worth asking before the plan removes everything that needs a network.
5. **Use the guidance as the pitch.** The Five Eyes list (disposable VM, credential broker, egress allowlist, a record of what the agent did) is a checklist a security officer already has. Show each line met.
6. **Close the known holes before a security review finds them.** The plan already lists Firecracker without its jailer, an unsigned bundle, and a command log the agent can edit. Add two from this research: a test that the proxy injects a credential only for its bound destination, and a stated time to ship host-kernel and Firecracker fixes.
7. **Do not compete with OpenShell on policy depth.** Keep the proxy small. Consider whether removing the `openshell` provider is right, or whether it is the cheaper way to get policy and audit formats a buyer will ask for.
8. **Price per host with a size limit** (cores or concurrent boxes), or revenue falls as hosts grow.
9. **Move fast on one reference customer.** Coder needs one integration to match the niche. A named pilot on Azure DevOps Server is the only lead that lasts.

## Not checked

- Any product hands-on. Whether Coder, Factory, IBM Bob or Devin work with Azure DevOps Server in practice.
- The number of Azure DevOps Server installations, and of teams that work without internet.
- Any price a buyer has said they would pay, and real prices of the enterprise products ("contact sales").
- Gartner's paywalled reports; revenue figures for E2B, Daytona, Modal and Devin beyond company statements and press.
- The acquisition details for Cursor, Cline, Tabnine, Blaxel and Ona beyond what their sites and press show.
- Anthropic's Usage Policy and Service Specific Terms.
- Independent cold-start or isolation measurements for any vendor.
