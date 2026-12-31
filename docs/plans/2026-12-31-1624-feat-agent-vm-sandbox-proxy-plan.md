# sandbox-proxy for the agent VMs

Status: proposed, 2026-12-31.

The proxy is [cdalar/sandbox-proxy](https://github.com/cdalar/sandbox-proxy),
a separate program with its own releases. onctl writes its sandbox files,
pins its release and installs it; it builds no proxy of its own. An agent VM
is a box `onctl agent` or the Board makes on `-p fc` for a coding agent.

## Goal

Every agent VM reaches only sandbox-proxy on its host, which adds the
credentials, and this is so without anyone asking for it:

- a task added on the Board gets a confined box, with no flag and no Settings
  change;
- the VM holds no real credential: not the LLM's, not the forge's;
- a plain task runs with no denied request in the proxy's audit log, so a
  denial means something;
- the agent finishes its task the same way behind the proxy as without it,
  the pull request and its merge included;
- what the VM asked of the network is readable from onctl, per task.

## What is there

`--egress proxy` does most of this already, one VM at a time, when asked for.

| Part | Where | Since |
|---|---|---|
| The VM reaches only the proxy: nftables bridge table per TAP, no DNS, no IPv6, no other VM, no spoofing | `internal/providerfc/egress.go` | #1516 |
| The guest trusts the proxy's CA and reads `HTTP(S)_PROXY` from `/etc/environment`, written into the image offline | `internal/providerfc/egress.go` | #1516 |
| One sandbox file per VM in `sandboxes_dir`, its token, its secrets as files, removed with the VM | `pkg/cloud/fc_egress.go` | #1516, #1518 |
| The VM's sandbox comes back after a host reboot, secrets sealed with `systemd-creds` | `pkg/cloud/fc_egress.go` | #1625 |
| Rules per run: Anthropic or the LLM server, the GitHub and Azure DevOps repositories of the run, credentials injected; placeholders on the VM | `cmd/claudeegress.go` | #1518, #1527, #1530 |
| The agent is told to use the REST API, since the proxy refuses GraphQL | `cmd/claudeegress.go` | #1527 |
| Settings' Network row (`direct` or `proxy`) reaches every Board run as `--egress` | `cmd/agentsettings.go`, `cmd/tuiboard.go` | #1589, #1632 |
| `onctl host install` installs the proxy, its unit, its config and a firewalld zone; `host check` says what is missing | `internal/offlinebundle/install.go`, `check.go` | #1538, #1691 |
| The bundle pins sandbox-proxy v0.1.2, which refuses force pushes | `internal/offlinebundle/build.go` | #1681 |
| `run.start` in onctl's audit log records `egress` | `cmd/audit.go` | |

Tested on real hosts: GitHub and Azure DevOps Server, Claude Code and
OpenCode, llama-server and vLLM ([DEMO](../DEMO.md), [on-prem
discovery](../ONPREM_DISCOVERY.md)).

## What is missing

1. **It is opt-in.** Settings' Network row defaults to `direct`, and `onctl
   agent` without `--egress` gives the VM open egress. On a host set up with
   internet, `onctl host install` turns on NAT (`onctl-nat`, #1698), so an
   agent VM made the default way has the whole internet and its credentials
   on its disk (`--github store`, the Azure DevOps login) or in its
   environment (the Claude token).
2. **No shipped policy.** A new setup starts from an empty allow list and
   grows it from the audit log's denials. Behind the proxy Claude Code's
   update check and telemetry are denied on every run
   ([discovery](../ONPREM_DISCOVERY.md), "DISABLE_AUTOUPDATER"), and only
   a run with `--llm-base-url` turns them off
   (`llmClaudeSettings`, `cmd/claudellm.go`). The denials hide real ones.
   This is sandbox-proxy's roadmap item 3; the policy is onctl's to ship.
3. **The GitHub flow stops at the pull request.** The REST note covers
   reading and opening a pull request and commenting. `gh pr checks` and
   `gh pr merge` go through GraphQL too, so a task under the `pr-merge`
   harness can't wait for its checks or merge behind the proxy.
4. **The proxy's audit log is out of onctl's view.** It is one file for the
   whole host, `/var/log/sandbox-proxy/audit.jsonl`, with the box's name as
   `sandbox`. The Board's `d` and `l`, `onctl agent evidence` and onctl's own
   audit log don't read it, so an operator greps.
5. **The credentials last as long as the person made them.** The GitHub
   token is the user's own; a leak of the host's tmpfs is a leak of that
   token. sandbox-proxy's roadmap item 1 wants a GitHub App installation
   token per task, renewed in its file; the proxy reads a secret on every
   request, so the renewing is onctl's.
6. **One rule per host.** The LLM server and the repositories can't share a
   host name; onctl refuses the run (`applyEgress`). A fix is in the proxy.
7. **The firewall rules are tested by hand** (`ONCTL_NFT_TEST=1`,
   `internal/providerfc/egress_integration_test.go`), not in CI.

## Steps

Each is a pull request or a few, and leaves onctl working. 1 to 4 are the
product; 5 to 7 follow.

### 1. Proxy by default on fc

- Settings' Network row defaults to `proxy` on `-p fc` when the host has
  the proxy (`Installer.proxyProblem` finds nothing), `direct` otherwise,
  and says where the default comes from, as the other rows do. `onctl agent`
  without `--egress` follows the same rule, so a Board task and a run from
  the command line agree.
- Picking `direct` is a choice, kept in onctl.yaml, and the VM's row in
  `:vms` and the task's `d` details say `direct`.
- **No quiet fallback.** A run that is to be confined, by default or by
  choice, on a host whose proxy is missing or stopped fails before the VM
  is made, naming `sudo onctl host install` or `systemctl enable --now
  sandbox-proxy`. It never runs open because the proxy was away.
- `onctl host install` with internet keeps `onctl-nat` for boxes that aren't
  agents' (`onctl create`), and `host check`'s "internet for boxes" line
  says that agents' boxes don't use it.
- Tests: the default under each host state; the refusal; a task's `d`
  details with each setting.
- Done when: a fresh host, `sudo onctl host install`, `onctl`, `n` on the
  Board, and the task's box has a sandbox file and the nftables table,
  nobody having said `proxy`.

### 2. A policy that works on the first try

- Claude Code's non-essential traffic is turned off on every confined VM,
  not only under `--llm-base-url`: `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC`
  and `DISABLE_AUTOUPDATER` in the box's `~/.claude/settings.json`. The policy
  is "don't ask", not "allow the update server".
- OpenCode: a trial run on a real host says which hosts it asks for beyond
  the LLM and the repository. Each is either turned off in its config or,
  where it is needed for the task, added to the rules onctl writes, with a
  comment saying why.
- `fc.egressProxy.allow` stays for the operator's own hosts (an internal
  package mirror, say) and is documented in `docs/agent.md` beside
  `--egress`.
- Done when: a plain task on Claude Code and on OpenCode, on GitHub and on
  Azure DevOps Server, ends in a pull request with no `"decision":"deny"`
  line for its box in the proxy's audit log. The trial's log goes in
  `docs/research/`, as the on-prem trials did.

### 3. The whole GitHub flow over REST

- `egressGitHubNote` (`cmd/claudeegress.go`) gains the two missing calls:
  the check runs of the branch's head commit
  (`gh api repos/O/R/commits/SHA/check-runs`) in place of `gh pr checks`,
  and `gh api -X PUT repos/O/R/pulls/N/merge -f merge_method=squash` in
  place of `gh pr merge`. Deleting the branch after the merge is a ref
  deletion, which the proxy refuses: the note says to leave the branch.
- The `pr-merge` harness is run end to end behind the proxy, on a real
  host, and the Board shows the task done when the pull request is merged
  (#1762 reads the state from the host, not the box).
- Done when: a `pr-merge` task behind the proxy ends with its pull request
  merged and the task done, and the audit log shows no GraphQL denial.

### 4. The proxy's log in onctl's view

- A box's requests are what `/var/log/sandbox-proxy/audit.jsonl` has with
  `sandbox` equal to the box's name. The file is root's, as onctl is on an
  fc host. Reading it is host-side, read-only, and a missing file says the
  proxy keeps no log here.
- `onctl agent evidence <box>` prints them, denials first, and the Board's
  `d` details show two numbers for a confined task: requests allowed and
  denied, with the last denial's host.
- onctl's `run.end` audit event gets `egress_denied`, the count, so one
  file says whether a run tried to go where it shouldn't.
- The proxy's file is the one the box can't touch
  (`docs/agent.md`, "Audit log"), so nothing here writes to it.
- Done when: a task that is told to fetch from an unlisted host shows the
  denial in `d` and in `evidence` without anyone opening the proxy's file.

### 5. Short-lived GitHub credentials

- onctl.yaml gets `github.app`: an App ID and the path of its private key.
  With them, a run's `github` secret is an installation token for the run's
  repositories, with `contents: write` and `pull_requests: write`, minted
  on the host before the VM is made.
- The token expires within the hour, so something on the host renews it in
  the secret's file while the run lives. Board runs are detached `onctl
  agent` children, so the renewer can't be the terminal: it is the idle
  watch (`cmd/idlewatch.go`), the process onctl already starts with a
  session and with the tui to pause idle boxes and remove done tasks'
  boxes, renewing every token due within 10 minutes. The proxy reads the file on every request; no proxy change.
- Without `github.app`, the user's own token is used, as today, and
  `host check` has an optional line saying so.
- Done when: a task runs longer than an hour and still pushes, and a
  repository outside the task is refused by GitHub itself (the token has no
  access to it), not only by the proxy.

### 6. Upstream: what sandbox-proxy needs

Each lands in sandbox-proxy first, is released, and the pin in
`internal/offlinebundle/build.go` (`sandboxProxyVersion`, its SHA-256) moves
with the bundle's test.

- Several rules for one host, told apart by port, so an LLM server and an
  Azure DevOps Server on one machine both work (missing item 6). onctl's
  refusal in `applyEgress` goes with it.
- GitHub Enterprise Server repository rules (roadmap item 5), when a buyer
  has one.

### 7. Firewall rules in CI

- `egress_integration_test.go` runs in a GitHub Actions job on a runner
  that can make a bridge and network namespaces, as root. A change that
  breaks the final drop, the anti-spoofing lines or the VM-to-VM drop
  fails CI.
- The job runs on `internal/providerfc` changes only, to keep CI's time.

## Not here

- **`ac` (a Mac) and `ch`.** Neither has the proxy. The [minimum sellable
  product](minimum-sellable-product.md) removes `ch` and keeps `ac` for
  trying; a run on them says it isn't confined.
- **Plain `onctl create` boxes.** They keep NAT or no network, as the host
  has it.
- **Credentials off the host's disk** (sandbox-proxy roadmap item 2). Needs
  a control plane that keeps them; the proxy may need to read a secret from
  somewhere other than a file.
- **Attached sessions' token forwarding** (`--github forward`, the
  `gh.sock` relay). Behind the proxy the token never reaches the VM, so
  there is nothing to forward; the mode stays for `direct`.
- **Reading request bodies** beyond what a push needs; the proxy's policy
  is about hosts, ports and repositories.

## Done when

- A person installs a host with `sudo onctl host install`, opens `onctl`,
  adds a task, and the task's box is confined to the proxy with no real
  credential on it, nobody having set anything.
- A plain task on each agent and forge ends with no denial in the proxy's
  log; a task told to reach elsewhere shows its denial on the Board.
- A `pr-merge` task behind the proxy ends merged.
- The pin, the bundle and `host check` agree on one sandbox-proxy release.
