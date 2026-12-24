# On-prem (air-gapped) discovery

*2026-12-11. Wave 0 of the on-prem pilot plan: what the code does today,
and what an air-gapped install with an internal forge and a local model
still needs. Updated 2026-12-12: unattended runs work with `--egress proxy`
(#1527), runs under the proxy open pull requests over REST, and agents run
on a local LLM (wave 2). Updated 2026-12-13: sections 1 to 4 corrected for
what waves 1 and 2 changed (#1530, #1532, #1533).*

**Short version: [ONPREM.md](ONPREM.md), a one-minute read.**

The target setup has no internet access and a local LLM served by vLLM
(Anthropic Messages API). Git is hosted on Azure DevOps Server, and boxes
run on a KVM host. Nothing in this document names a customer system.

## Which repositories this covers

The handoff named three repositories. The code has moved since it was
written:

| Handoff name | Where the code is now |
| :-- | :-- |
| `onctl` | `cdalar/onctl` (this repo, open source) |
| `boxctl` | `boxctl-io/boxctl-cli`: archived 2026-12-04; onctl is the only CLI |
| `boxctl-vms` | Holds no code any more. The control plane is `boxctl-io/boxctl` (private): server, dashboard, host services and the `deploy/onprem` install kit. Some of boxctl-vms' `docs/plans` still matter. |
| *(not named)* | `boxctl-io/boxctl-images`: box images and the tool that builds them |
| *(not named)* | `cdalar/onctl-templates`: host setup scripts, including an air-gapped RHEL 9 fc host script |

Several on-prem goals are already decided in
[plans/control-plane.md](plans/control-plane.md):

- decision 3: internet-free installs
- decision 5: Azure DevOps Server, current release and 2022 Update 2
- decision 7: an internal CA bundle trusted everywhere

Parts of them are built. This document starts from what exists.

## 1. Git and the forge: what is GitHub-specific

### What exists

- **`pkg/forge`**:
  - `Code` covers reading a PR, re-running failed CI, updating the branch and merging (`forge.go:12`). It does not open pull requests.
  - It has two implementations: GitHub/GHES (`github.go`) and **Azure DevOps Server and Services** (`azuredevops.go`, #1446).
  - The Azure DevOps implementation uses REST with a PAT from `AZURE_DEVOPS_EXT_PAT` (`azuredevops.go:50`). Its API version is fixed at the newest that Server 2022 speaks. Repos are named `project/repository` under a collection URL.
- **Token modes** (`pkg/run/session.go:17`, `cmd/claudegithub.go`), chosen with `--github`:
  - `forward` (default): while you are attached, a host-side server answers the box's token requests with `gh auth token` over a socket that ssh forwards. Nothing is stored on the box.
  - `store`: the token is logged in to `gh` on the box, so it sits on the box's disk until the box is destroyed.
  - `off`: no token.
- **`--egress proxy`** (#1518, #1527): the box gets placeholder credentials, and the host-side proxy replaces them with the real GitHub token, for the run's repositories only. This works for attended and unattended runs.
- **Clone without the token on disk:** `cmd/repollm.go:45` passes the token as an `http.extraheader` through `GIT_CONFIG_*` environment variables, never in the URL or the repo's config.
- **Secrets on the box** go to `/run/boxctl`, a tmpfs (`pkg/run/mux.go:48`).

### What is GitHub-only

- **Clone URL (no longer GitHub-only):** a GitHub origin is cloned from `https://github.com/<owner/name>.git`, any other origin from its own URL (`CloneURL`, `pkg/run/copy.go:454`). Only a project without an origin is copied from this machine. `--repo` takes GitHub and Azure DevOps repositories (`pkg/run/repo.go`).
- **Opening the PR:** for GitHub, the agent is told to run `gh pr create` (`pkg/run/runs.go:28`, `PRInstruction`). On unattended boxes, the box-side runner opens it with `gh`; for Azure DevOps it uses `curl` (see wave 1). No `forge.Code` method opens a PR.
  - Under `--egress proxy`, `gh pr create` can't work: it uses GraphQL, and the proxy refuses GraphQL because the repository is in the request body. The runner then opens the PR with `gh api repos/{owner}/{repo}/pulls` (REST), and Claude is told to use `gh api` for pull requests and comments (`cmd/claudeegress.go`, `pkg/run/task.go`). Tried on a real fc host on 2026-12-12.
- **Wiring:** nothing in `cmd` or `pkg/backlog` constructs `forge.NewAzureDevOps`. The backlog and overlay always use `forge.NewGitHub("github.com", …)` (`pkg/backlog/dispatch.go:338`, `pkg/backlog/local.go:168`, `cmd/claudeoverlay.go:34`).
- **`forge.Tasks`** (issues as backlog) is implemented for GitHub only.
- **Token helpers:** the box's credential helper and `gh` wrapper (`git-credential-boxctl`, claude-agent image) only know GitHub.
- **Internal CAs:** neither forge's HTTP client takes a CA bundle. Git on the box trusts an extra CA only under `--egress proxy`.
- **Flags:** there is no `--git-provider` or `--git-url`. `onctl claude` tells the forge from the repository's URL. The backlog and `--project` always use GitHub.

## 2. The agent: where it is installed and launched, and how Claude-specific it is

### What exists

- **Agent definition:** `pkg/run/agent.go` defines `Agent` (name, binary, install command, launch, unattended command). There are two: `run.Claude` and `run.OpenCode` (`pkg/run/opencode.go`).
  - Claude Code installs with `curl -fsSL https://claude.ai/install.sh | bash` if the image lacks `claude`.
  - The claude-agent image already has it.
- **Unattended runs:** each agent's `Task` command. Claude's is `claude -p … --dangerously-skip-permissions --output-format stream-json` (`pkg/run/agent.go:39`). The agent writes `pr.md` for the PR (`pkg/run/task.go`).
- **Attended runs:** the agent in herdr or tmux (`pkg/run/mux.go`).
- **Login:** the Claude OAuth token (`CLAUDE_CODE_OAUTH_TOKEN`, `pkg/run/claudeauth.go`) goes over ssh stdin into `/run/boxctl`.
- **`--harness`:** rules for Claude (CLAUDE.md, managed-settings.json, skills). It does not choose the agent.
- **Local model, prototype:** `cmd/repollm.go` points Claude Code at a llama-server.
  - It sets `ANTHROPIC_BASE_URL`, `ANTHROPIC_AUTH_TOKEN=local`, every model alias, `CLAUDE_CODE_MAX_CONTEXT_TOKENS` and `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`.
  - Limits: it only runs in the browser build. The server is fixed to the box's gateway on port 8080, and the code assumes llama-server's `/props` endpoint.
- **OpenCode image:** boxctl-images has `opencode-local`, with OpenCode v2.4.4 pinned. It is configured for llama-server on the host and has `autoupdate:false`.
  - Unconfirmed risk: its provider config names the npm package `@ai-sdk/openai-compatible`, so OpenCode may fetch it from npm on first use.
  - onctl doesn't use this image: `--agent opencode` puts its own pinned OpenCode on the box (see wave 2).
- **`--agent`, `--llm-base-url`, `--llm-model`** (`cmd/claudellm.go`): Claude Code or OpenCode on an LLM server of your own, with no Claude login. See wave 2.

### What is missing

- The LLM flags on `onctl backlog`, whose runs still use Claude's login.
- `DISABLE_AUTOUPDATER` without `--llm-base-url`: Claude Code then tries to update itself. Under `--egress proxy` the update check (`downloads.claude.ai`) and its telemetry (`http-intake.logs.us5.datadoghq.com`) show up as denied requests in the proxy's audit log; Claude works without them.
- A pinned Claude Code version in the image.

## 3. Everything a box (or its host) pulls from the internet

### (a) Installing onctl and setting up the host

- **onctl install:** `docs/static/get.sh` asks the GitHub API for the latest release and downloads it from GitHub releases. `onctl update` does the same from the installed binary, only when it is run. With `ONCTL_UPDATE_IMAGE` set it reads the release from the image `cdalar/onctl` on a mirror of Docker Hub instead.
- **Host setup scripts** (onctl-templates, fetched by name from `templates.onctl.com`):
  - packages from apt
  - Firecracker and Cloud Hypervisor (plus `CLOUDHV.fd`) from GitHub
  - a kernel and rootfs from AWS S3 (Firecracker CI)
  - onctl via `get.sh`
  - An air-gapped RHEL 9 variant exists (`firecracker-host-setup-rhel9-airgapped.sh`, with a `BUNDLE_DIR` and an internal dnf repository). For Debian/Ubuntu there is `onctl host bundle` and `onctl host install` (see wave 3).
- **The control plane's on-prem kit** downloads, on the host:
  - packages from apt
  - Firecracker from GitHub
  - onctl edge from onctl.sh, unpinned; the host auto-updater fetches it again every time it upgrades
  - It ships the server and dashboard container images, the kernel and the box images as release tarballs.
- **Hard-coded URLs in onctl:**
  - templates: `templates.onctl.com` (`pkg/box/files.go`); `ONCTL_TEMPLATES_URL` or `templates.url` names a mirror or a directory instead
  - image catalog listing: `images.onctl.sh` (`internal/providerfc/catalog.go`); `ONCTL_FC_CATALOG_URL` or `fc.catalogURL` names a mirror instead
  - harnesses: `api.github.com` and `codeload.github.com` (`pkg/harness/remote.go`); the repository name can be changed, the host cannot. Without GitHub, the last commit fetched is used; the offline bundle brings one
  - `onctl action` binaries: GitHub releases (`cmd/action.go:77`)

### (b) Building images (boxctl-images)

- **Base images:** from Docker Hub, pinned by digest.
- **Packages:** apt/apk from the default mirrors.
- **herdr:** from GitHub, sha-pinned, in every image.
- **claude-agent:**
  - Claude Code via `claude.ai/install.sh`, not pinned
  - Playwright and Chromium (npm plus Playwright's CDN)
  - agg from GitHub
- **claude-agent-go:** Go from go.dev, golangci-lint from GitHub, govulncheck from the Go module proxy.
- **opencode-local:** OpenCode from GitHub, sha-pinned.
- **Kernel:** from kernel.org, plus Firecracker's guest config from GitHub.
- **What can run offline:**
  - Only the second half of a build: `build -from-tar` needs no network, while `-tar-only` does.
  - A built `.ext4` plus kernel boots offline with `onctl create -p fc --rootfs-image … --kernel-image …`.
  - `oci://` boots an image already in the host's podman store and never pulls.
- **Missing:** mirror settings for apt, npm or Go, and a CA bundle at build time.

### (c) When a box is set up

- **Only if the image lacks them:** apt (tmux, git, curl, jq), Claude Code (`claude.ai/install.sh`) and herdr (`herdr.dev/install.sh`). The claude-agent image has all of them.
- **OpenCode** (`--agent opencode`): from the npm registry, sha-pinned. Under `--egress proxy` the host downloads it; `--agent-bin` avoids the download.
- **Clone:** from github.com or the Azure DevOps server (see section 1).
- **DNS:** images hard-code `nameserver 8.8.8.8` and `1.1.1.1`. On fc, `fc.network.nameservers` writes the site's own into each box.

### (d) While the agent runs

- Claude Code calls `api.anthropic.com` and its own update checks. With `--llm-base-url` it calls that LLM server instead, and the update checks are off.
- `gh` and git go to github.com. For an Azure DevOps repository, git and `curl` go to that server.

## 4. How egress is controlled today

- **Network:** fc/ch boxes sit on a host bridge (`fcbr0`/`chbr0`), with one TAP device per box.
- **NAT:** onctl sets up none, so a box reaches only the host unless the operator adds NAT. The control plane's on-prem kit **does** add NAT, with FORWARD ACCEPT, which gives boxes everything the host can reach.
- **`--egress proxy`** (fc only; attended and unattended `onctl claude` runs; `cmd/claudeegress.go`, `internal/providerfc/egress.go`, `pkg/cloud/fc_egress.go`):
  - **Firewall:** a per-box nftables bridge table lets the box reach only the proxy on the host. DNS, other boxes, IPv6 and spoofed addresses are dropped.
  - **Guest settings:** the proxy's CA is trusted on the box, and `HTTP(S)_PROXY` is set.
  - **Allowlist:** a per-box sandbox file for the proxy. It holds the global `fc.egressProxy.allow` rules plus the run's own: `api.anthropic.com` or the `--llm-base-url` server, and the run's GitHub and Azure DevOps repositories. The proxy injects the real credentials.
  - **The proxy:** a separate program. onctl neither installs nor runs it.
    - For GitHub it allows only paths of the run's repositories and refuses GraphQL. A refused request inside the tunnel gets a JSON `{"message": ...}` body, so `gh` shows the reason.
    - Pushes may only create or update branches: deleting a ref or pushing a tag is refused, over git and over the REST `git/refs` endpoint.
- **Gaps:**
  - nothing for ch
  - nothing for plain `onctl create`
  - no default-deny without `--egress`
  - no DNS server setting on ch (fc has `fc.network.nameservers`)
  - the LLM server and the repositories can't share a host name: the proxy keeps one rule per host, so onctl refuses the run

The internal LLM and Azure DevOps Server are now allowed per run, each with its own credential (waves 1 and 2). Other internal hosts go in `fc.egressProxy.allow`.

## 5. The control plane: what an on-prem `onctl Server` needs

The control plane is closed source. Its detailed inventory and gap list
are kept in that private repository, not here. In short:

- It already has an on-prem install kit: a single control-plane machine plus a KVM box host, with images in an S3-compatible store.
- Box lifecycle, terminals and relays, backups and tokens carry over to on-prem.
- Google sign-in, billing and usage tiers, public URLs and analytics are hosted-only.
- Before it runs air-gapped, its host install and host updates must stop downloading Firecracker and onctl, and some defaults must change.
- The enterprise features in the handoff (audit log, roles and SSO, egress control) are not built yet.

## 6. Conflicts with the handoff

1. **Repositories:** see the table at the top. The control plane is `boxctl-io/boxctl`, not `boxctl-vms`.
2. **Wave 1 is done for unattended `--egress proxy` runs** (see wave 1). The existing `pkg/forge` Azure DevOps client wasn't needed: the PR is opened on the box, over REST.
3. **PAT variable:** both are read: `ONCTL_ADO_PAT` first, then `AZURE_DEVOPS_EXT_PAT` (the `az devops` CLI's name).
4. **The handoff's "never write tokens to disk" rule:** `--github store`, which unattended runs use without `--egress`, logs the token in to `gh` on the box's disk. Under `--egress proxy` the token stays on the host. Azure DevOps must not copy `store`. It uses the `--egress` style (option D, see wave 1).
5. **Agent-agnostic:** the `Agent` type is the seam. Claude-specific paths (OAuth token, `--harness`, `claude -p` stream-json parsing for status and logs) run through `pkg/run`, so OpenCode was more than a new install line. An `Agent` now has its own unattended command, and the logs read both agents' events. A harness's CLAUDE.md reaches OpenCode as instructions, but its managed-settings.json is not enforced there.
6. **Egress allowlist and audit log:** the handoff lists them as Enterprise (closed) features. The per-box egress firewall and allowlist already ship in open-source onctl (`--egress proxy`), and so is the proxy ([sandbox-proxy](https://github.com/cdalar/sandbox-proxy)) since 2026-12-13.

## 7. Plan for waves 1–5 (4 and 5 need approval)

Smallest pilot path: **onctl CLI plus fc on one KVM host, with no
control plane**. One developer runs `onctl claude --task …` (or
OpenCode) against a box on the host. The server kit comes after the
pilot, unless the customer needs the dashboard for the demo.

**Wave 1: forge (Azure DevOps Server), done for `--egress proxy` runs**

Tested end to end on 2026-12-12 against a local Azure DevOps Server 20.0 (onctl-templates `azure-devops-server`). `onctl -p fc claude --egress proxy --repo https://<host>/<collection>/<project>/_git/<repo> --task "..."` cloned through the proxy, Claude pushed its branch, and the runner opened the pull request over REST. No credential reached the box.

- **The forge comes from the repository.** `--repo` takes `owner/name` for GitHub, or an Azure DevOps repository's `https://host/collection/project/_git/repo` URL. Without `--repo`, a task uses the origin of the project here, on either forge. The clone uses that URL as given. `--forge` and `--git-url` turned out to be unnecessary.
- **Credentials: decided, the same way as Claude Code's cloud environments (option D).** The PAT never reaches the box. It comes from `ONCTL_ADO_PAT` or `AZURE_DEVOPS_EXT_PAT`, or is asked for. Under `--egress proxy` the host-side proxy injects it for the run's repositories only (`azure_devops_repos`). That covers clone, push and the REST API. Without `--egress proxy`, since 2026-12-17, this terminal's login is kept on the box instead, as GitHub's is.
- **PRs: decided, opened from the box over REST (option D).** The runner opens the pull request from the agent's `pr.md` with `curl` and `jq`, through Azure DevOps' pull request API, targeting the default branch. A note in the system prompt points Claude at the same API, by the repository's name, for reading pull requests and commenting.
- **Proxy:** sandbox-proxy's `azure_devops_repos` rules allow git smart-HTTP and the REST repository paths, by name, with branch-only pushes (sandbox-proxy #9).
- **CA:** the box trusts only the proxy's CA. The forge's own CA (a self-signed or internal one) is the proxy's `upstream_ca`, configured on the host, so onctl needs no `--ca-bundle`. `--pr` also needs the host to trust it (below).
- **Follow-ups:** `--pr N` works on an open pull request's own branch. onctl looks the pull request up from the host itself, not through the proxy, so the host must trust the forge's CA too (install it, or point `SSL_CERT_FILE` at it).
- **Not yet on Azure DevOps:** `--issue`, and pull requests on the TUI's Board. These are still GitHub-only.
- **The backlog** of an Azure DevOps project is kept in a file on the machine running onctl, never in work items, so the Board writes nothing to the forge and works air-gapped (docs/plans/local-board.md).

**Wave 2: agent and LLM, done**

Tested end to end on 2026-12-12 on a real fc host, against llama-server (gemma) and the local Azure DevOps Server. `onctl -p fc claude --egress proxy --agent opencode --llm-base-url http://<host>:8080 --repo <azure devops url> --task "..."` ended in a pull request, and so did the same run with Claude Code. vLLM was tried on 2026-12-23 (see wave 4).

- **Agents:** `--agent claude-code|opencode`. OpenCode is pinned to 2.5.1 and needs `--llm-base-url`.
- **LLM:** `--llm-base-url` takes the server's URL as the box reaches it. `--llm-model` is needed only when the server has several models. The context window comes from vLLM's `max_model_len` or llama-server's `/props`, and is 32768 when neither says.
- **No Claude login** is read with `--llm-base-url`. Claude Code's self-update and telemetry are off, and OpenCode's self-update and sharing.
- **API key:** `ONCTL_LLM_API_KEY`. Under `--egress proxy` it stays on the host and the proxy adds it, over https only.
- **Egress:** the box reaches the LLM's port and no other port of that host (sandbox-proxy `ports`, #10: an older proxy doesn't have it).
- **npm: confirmed not needed.** OpenCode 2 has the OpenAI-compatible provider built in. Its only other request is for the model catalogue (`models.opencode.ai`), which the proxy denies without harm.
- **Getting OpenCode onto the box:** under `--egress proxy` onctl downloads it on the host once, checks its SHA-512, and copies it over. A host without internet gives the binary with `--agent-bin`.
- **The TUI:** it starts `onctl claude` itself, so its sessions (`a` on a task on the Board, `a` on a VM) take the agent from Settings: `ONCTL_AGENT`, `ONCTL_LLM_BASE_URL`, `ONCTL_LLM_MODEL`, `ONCTL_AGENT_BIN` and `ONCTL_EGRESS`, else onctl.yaml's `agent:` section. The Board shows the agent's status, and enter on a session attaches to its herdr session, where the conversation carries on. With `ONCTL_EGRESS=proxy` the run isn't given `--github store`. An Azure DevOps repository is listed in `:repos` under its project, from the project's `project.yaml`.
- **Harness gap:** OpenCode doesn't enforce a harness's managed-settings.json, so `pr-only` is advice to it, not a block. On Azure DevOps, branch policies should enforce "never merge".

**Wave 3: air gap and egress**

- **Egress:** `--egress proxy` already reaches the LLM and the forge of a run (waves 1 and 2). A box's DNS servers: `fc.network.nameservers` in onctl.yaml, written into its `/etc/resolv.conf`. Under `--egress proxy` a box needs none (the proxy resolves names, and DNS from the box is dropped); a box without it, on the site's network, does.
- **Offline bundle: done** (`onctl host bundle` and `onctl host install`, x86_64 only, as the image catalog is). One tarball holds onctl, Firecracker 1.18.0, the egress proxy, the kernel, the images (`claude-agent` unless `--image` says otherwise), OpenCode and the harness repository.
  - Tested end to end on 2026-12-13: a Debian 13 host without a network was set up from the bundle in 4 seconds and booted a box. Given only the lab's LLM and Azure DevOps Server, it then took an OpenCode `--task` to a pull request.
  - **Published** at `https://images.onctl.sh/offline/latest/onctl-offline-x86_64.tar`. boxctl-images' `offline-bundle.yml` makes it again when an image or the kernel changes, and first installs it on a fresh Ubuntu machine and boots a box from it.
  - RHEL has not been tried.
  - `install` checks the host's tools and every checksum before it changes anything. Packages are not in the bundle: they come from the customer's mirror or installation media.
  - The proxy runs as a systemd service. `build` downloads its pinned release ([sandbox-proxy](https://github.com/cdalar/sandbox-proxy), public since 2026-12-13).
  - The bundle isn't signed: its checksums catch a damaged copy, not a replaced one.
- **URL overrides: done.** `ONCTL_TEMPLATES_URL` (`templates.url`) takes a URL or a directory, for `-a <name>` and `onctl templates list`. `ONCTL_FC_CATALOG_URL` (`fc.catalogURL`) takes a mirror of the image catalog, for `onctl images -p fc` and `offline-bundle build`. A host set up from the bundle boots its images from disk and needs neither.
- **Audit log: done** (`audit.file`, `ONCTL_AUDIT_FILE`). A JSON-lines file on the host, recording who, repo/branch, box, commands and PR. Tested end to end on 2026-12-17: an OpenCode `--task` on a real fc host, under the proxy, on the local LLM and Azure DevOps Server. Format and limits: [agent.md](docs/agent.md#audit-log).
- **Host reboots: done.** A box under `--egress proxy` gets its sandbox file back when it starts again: onctl keeps the box's rules in its directory, and its credentials there encrypted with `systemd-creds`. Tested on 2026-12-17: an Ubuntu 24.04 host without internet, set up from the published bundle, was rebooted, and its box reached the repository and the LLM again, and still nothing else. The agent's run doesn't survive the reboot.

**Wave 4: demo, script and rehearsal done.** [DEMO.md](DEMO.md), with the example repository in [`demo-repo/`](demo-repo). Done on vLLM with Gemma 4 31B on 2026-12-23. Left: a rehearsal on the pilot's own servers.

**Wave 5: onctl.sh page.** As in the handoff.

## 8. Open questions

1. **Pilot shape: decided (2026-12-13).** CLI plus one host, without the control plane.
2. **Open vs closed:**
   - Egress allowlist: **decided (2026-12-13), open source.**
   - Audit log: **decided (2026-12-17), a local run log in onctl, open source.**
3. **PAT variable:** keep `AZURE_DEVOPS_EXT_PAT` and add `ONCTL_ADO_PAT` as an alias?
4. **PR opening: decided (option D).** For every forge, the box opens the PR over the forge's REST API, and the token stays on the host because the proxy injects it. This is how Claude Code's cloud environments work. No host-side PR creation.
