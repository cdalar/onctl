---
title: "Provider Capability Matrix - Plan"
type: feat
date: 2026-11-29
topic: capability-matrix
artifact_contract: ce-unified-plan/v1
product_contract_source: ce-brainstorm
execution: code
---

# Provider Capability Matrix - Plan

## Goal Capsule

- **Objective:** Code that places or drives boxes across onctl's 11 backends learns what each backend can do from one tested source, and a wrong claim about a backend fails a test instead of shipping.
- **Means:** a per-provider capability matrix declared in `pkg/cloud`, checked by one shared contract suite, and read by the `pkg/box` methods `pkg/run` goes through (KTD1, KTD2, KTD6).
- **Product authority:** the Product Contract below, settled with the maintainer on 2026-11-28/29. CI gating, real-instance runs, the TUI, `onctl doctor`, agent/MCP export, and the rest of `pkg/box` and `cmd/` are deferred, not active scope.
- **Stop conditions:** stop and ask if a declaration cannot state a backend's current behavior truthfully without changing that backend. Also stop if reading the matrix in `pkg/box` would change behavior beyond R12.
- **Execution profile:** one PR, units in order U1 → U6. A person reviews it; no part needs to reach production first.
- **Who finishes:** the implementer opens the PR and leaves it for the maintainer to merge.
- **Open blockers:** none.

---

## Product Contract

Product Contract preservation: changed R2, R3, R8, AE2 and AE3, and added R11 and R12, because the maintainer moved the first consumer from `pkg/run` into the `pkg/box` methods `pkg/run` calls (2026-11-29). R2's pause value was also restructured from two outcomes to the four the code has, with no scope change. Outstanding Questions resolved in place.

### Summary

Each of the 11 backends (ac, aws, azure, boxes, ch, fc, gcp, hetzner, openshell, ovh, static) publishes a machine-readable declaration of its capabilities, taken from what its code does today.
One parametric contract suite runs the same checks against every backend's fakes, extending them where a cell needs it, and each cell is marked proven or declared-unproven.
The `pkg/box` methods `pkg/run` relies on read the matrix instead of hand-coded provider knowledge. Two existing bugs get fixed on the way: stopped boxes reported as live, and size or image requests silently ignored.

### Problem Frame

What each backend can and cannot do lives in three places that drift independently: prose comments on `pkg/cloud/cloud.go`'s interfaces, 22 hardcoded provider-id branches across `cmd/` and `pkg/box/`, and the maintainers' memory.
`pkg/box/capabilities.go` asks one capability at a time by type assertion and a literal `"fc"` check, and has no way to list them.
The only check that covers every provider is a compile-time pin plus a type-assert loop (`pkg/cloud/pause_resume_test.go`), which misses ac, boxes, openshell and static and checks no behavior.

The drift is already live.
openshell and boxes report a stopped VM in `List` with status `"paused"`. `box.PausedStatus` does not know that string, so `box.Client.List` files those VMs as running and `pkg/run` hands them back as live instead of resuming them. `cmd/tui.go:859` special-cases `"paused"` by hand, which hides the gap from TUI users.
`pkg/run/boxes.go` writes `<id>.vm.type` and `<id>.vm.image` for every provider. gcp reads `gcp.type` and hardcodes its image, and azure's image is four nested keys, so a size or image request is silently ignored there.
`pkg/run` treats `"dead"` as replaceable for every provider, while `box.Client.Exists` checks it only for fc and ch.

### Key Decisions

- **Declared and proven are one plan.** A matrix without tests is another prose copy; tests without declarations leave consumers nothing to read. (session-settled: user-directed — chosen over suite-only or declarations-only: each half is weak alone.) Governs R1, R5.
- **The first consumer is the `pkg/box` code `pkg/run` goes through.** The provider knowledge `pkg/run` depends on lives in `box.Client.List`, `Exists`, and how size and image reach the provider. (session-settled: user-directed — chosen over a behavior-neutral `pkg/run`-only retrofit: `pkg/run` has no provider-id checks of its own, so retrofitting it alone changes nothing.) Governs R8, R11, R12.
- **Declare from code first, prove after.** Declarations land for every backend immediately; proof catches up cell by cell. (session-settled: user-approved — chosen over prove-first: prove-first would hold the consumer until every fake could exercise every cell.) Governs R3, R4, R9.
- **The matrix lives in the library, not in docs.** Embedders of `pkg/` read the same declarations onctl does. Governs R1.
- **CI runs the suite without gating merges in v1.** (session-settled: user-approved — chosen over gating from day one: a merge-blocking policy is a separate decision.) Governs R10.

### Requirements

**Declarations**

- R1. Every backend declares its capabilities in the library, and a caller can list them per backend and list the backends that have a given capability.
- R2. The v1 capability set covers these, for every backend:
  - the six optional interfaces in `pkg/cloud/cloud.go`: image listing, size listing, restart, snapshot destroy, tunneled dial, key authorization.
  - what pause does: stop, snapshot and delete the server, snapshot memory and keep the VM, or unsupported.
  - where stopped VMs appear (`List`, `ListPaused` or both), and the statuses they carry there.
  - how SSH readiness is known, and whether a VM can be reported `"dead"`.
  - whether the backend runs without an `onctl.yaml`.
  - how a requested size and image reach the backend.
- R3. Each declaration states what the backend's code does at the time of writing; v1 changes no backend's own code, only the `pkg/box` behavior R12 lists.

**Proof**

- R4. Every cell of the matrix carries a status of proven (a contract test exercises it against that backend) or declared-unproven.
- R5. One shared parametric contract suite runs the same checks against all 11 backends, using the fakes and process doubles in `pkg/cloud` tests, extended where a cell needs it.
- R6. A declaration that disagrees with the backend's behavior fails a contract test.
- R7. A cell the suite cannot exercise for a backend stays declared-unproven and is reported as such; it is never silently skipped or counted as proven.

**Consumers**

- R8. `box.Client.List`, `box.Client.Exists`, and the step that hands a requested size and image to the backend read the matrix instead of provider ids or status lists, and `pkg/run/boxes.go` uses them instead of its own copies.
- R9. A consumer can choose to rely on proven cells only.
- R11. A size or image request on a backend that cannot honor it fails with an unsupported error instead of being silently ignored.
- R12. The v1 behavior changes are exactly these:
  - stopped openshell and boxes VMs count as paused, in `pkg/run` and in `onctl ls` and the TUI, which read the same list.
  - a size request on gcp takes effect.
  - one dead-VM rule applies everywhere `pkg/run` and `box.Client.Exists` look.
  - image requests on gcp and azure, and size requests on openshell, fail per R11.

**CI**

- R10. CI runs the contract suite on every pull request, and a failure is visible without blocking the merge.

### Acceptance Examples

- AE1. **Covers R6.** **Given** hetzner's declaration is edited to say pause stops the instance, **when** the contract suite runs, **then** a test for hetzner's pause fails, because the fake shows a snapshot plus a delete.
- AE2. **Covers R4, R7.** **Given** aws's "never reports dead" cell, which its fake has no way to exercise because nothing can make an EC2 instance die out of band, **when** the suite runs, **then** that cell is reported declared-unproven and is not counted as passing.
- AE3. **Covers R8, R12.** **Given** an openshell sandbox that was paused, **when** `pkg/run` resolves a box with that name, **then** it resumes the sandbox instead of returning it as live.
- AE4. **Covers R9.** **Given** a consumer that asks for proven cells only, **when** a capability is declared-unproven for a backend, **then** that consumer treats the backend as not having it.
- AE5. **Covers R10.** **Given** a pull request that breaks a contract test, **when** CI runs, **then** the failure shows on the PR and the PR can still be merged.
- AE6. **Covers R11.** **Given** a run that asks gcp for a specific image, **when** the box is created, **then** creation fails with an unsupported error naming the image, and no VM is made.

### Success Criteria

- Planting a deliberately wrong declaration for any backend with a proven cell fails a contract test (AE1 is the reference case).
- The open `pkg/run` orchestration plan (#1381) can point at the matrix instead of listing which backends support what.

### Scope Boundaries

Deferred for later, not rejected:

- Making the contract suite gate merges.
- Nightly runs against real cloud instances.
- TUI gray-outs for actions a backend lacks.
- `onctl doctor` reporting from the matrix.
- Exporting the matrix to agents or MCP clients.
- Moving the remaining provider-id branches in `cmd/` and the rest of `pkg/box/` onto the matrix.
- Adding test files to `internal/provider{azure,gcp,ovh}`.

Recorded truthfully, not fixed in v1:

- ovh lists shelved VMs in both `List` and `ListPaused`, against the `ListPaused` contract in `pkg/cloud/cloud.go`.
- A hetzner server powered off outside onctl lists as `"off"`, counts as paused, and fails to resume because it has no snapshot.
- fc's images come from a catalog in `pkg/box`, not from an `ImageLister` on the provider.
- fc and ch use a requested image as the VM's rootfs, but `onctl create` refuses an image on them through `pkg/box`'s own list of image providers (`pkg/box/provision.go`). (Fixed since: `CheckSetup` reads the matrix, see below.)

#### Deferred to Follow-Up Work

Done in the follow-up PR:

- Retired `pkg/cloud/pause_resume_test.go`: `pkg/box/matrix_test.go` holds every one of the 11 providers as a `cloud.CloudProviderInterface`.
- `cmd/tui.go` groups VMs with `box.IsPaused`, which reads the provider's declared paused statuses, in place of `box.PausedStatus` and its own `"paused"` special case. `cmd/list.go` already went through `box.Client.List`.
- `pkg/box/provision.go`'s image check reads the matrix, so `onctl create --image` works on fc and ch (as the rootfs), as `WithSizeAndImage` already did.

### Dependencies / Assumptions

- `pkg/run/boxes.go` keeps its current shape while this lands; `pkg/run` units merge near-daily, so the implementer re-reads it first.
- Branch protection on `main` requires `Build (stable)`, `Lint`, `Vuln` and `Test deployment`; a new workflow outside that list does not block merges.

### Sources / Research

- `docs/ideation/2026-11-28-open-ideation.md` — idea #7, "Prove the breadth: conformance suite + declared capabilities", and combo C4.
- `pkg/cloud/cloud.go` — `Vm.SSHReady` (:46-58), optional interfaces (:183-246), `CloudProviderInterface` with the pause and `ListPaused` contracts (:248-275).
- `pkg/box/box.go` — `Exists` (:106-118), `List` (:149-172), `PausedStatus` (:191-199), `build` (:260-397).
- `pkg/run/boxes.go` — `ensure` (:255-310).
- PR #1381 — open `pkg/run` orchestration plan that lists backend support by hand.

Per-provider values the declarations start from (code at `0b5f6dc`; the implementer re-checks each against the cited code):

| id | Pause | Stopped VMs appear in, with status | SSH readiness | Dead | Optional interfaces | No onctl.yaml | Size from | Image from |
|---|---|---|---|---|---|---|---|---|
| ac | stop (`ac.go` Pause) | List, `"stopped"` | from status | no | none | no | request | request |
| aws | stop (`aws.go` Pause) | List, `"stopped"` | never set | no | none | no | request | config `aws.vm.image` (`internal/provideraws/common.go`) |
| azure | stop: deallocate | List, `"VM deallocated"` | never set | no | none | no | config `azure.vm.type` | unsupported: image is four nested keys |
| boxes | snapshot memory, keep VM | List, `"paused"` | from status and ready | no | images, sizes, dial, key authorization | yes | request | request |
| ch | unsupported (`errChUnsupported`) | none | TCP probe | yes | none | no | request | request |
| fc | snapshot memory, keep VM | ListPaused only, `"paused"` | from status | yes | restart; images via the `pkg/box` catalog | no | request | request |
| gcp | stop | List, `"TERMINATED"` | never set | no | sizes | no | config `gcp.type` | unsupported: hardcoded |
| hetzner | snapshot and delete server | ListPaused; `"off"` in List if powered off outside onctl | never set | no | images, sizes, snapshot destroy | no | request | request |
| openshell | stop the sandbox | List, `"paused"` | from sandbox phase | no | dial | yes | unsupported: never read | request |
| ovh | stop: shelve | List and ListPaused, `"SHELVED"`/`"SHELVED_OFFLOADED"` | never set | no | sizes | no | request | request |
| static | unsupported (`errStaticUnsupported`) | none | never set | no | none | no | unsupported: deploy unsupported | unsupported: deploy unsupported |

---

## Planning Contract

### Key Technical Decisions

- KTD1. **The matrix is a static table in `pkg/cloud`, keyed by the provider id strings `box.Providers` uses.** `pkg/box`, `pkg/run` and the `internal/provider{ac,ch,fc}` packages all import `pkg/cloud`, and `pkg/cloud` can import none of them. The suite also has to live in `package cloud` to reach the fakes. A `pkg/box` test asserts the table's ids equal `box.Providers`, since `pkg/cloud` has no id registry of its own. Governs R1.
- KTD2. **Each cell pairs a typed value with a stored proven mark, and the suite enforces the mark both ways.** A cell marked proven must have a check, and that check must agree with the value. A check that exists for a cell marked declared-unproven also fails, so the mark cannot go stale silently. Storing the mark lets consumers filter at runtime (R9); a status computed only when tests run would be invisible to them. Governs R4, R6, R7, R9.
- KTD3. **Cells are typed fields, not string keys.** Pause, the stopped-listing place, SSH readiness, and how size and image arrive are small enums. "Arrives through config" carries the key name. Statuses are a string list, and interface presence and dead/config-optional are booleans. The compiler then catches a misspelled cell, and enumeration (R1) is one function that walks the fields. Governs R1, R2.
- KTD4. **The suite is a `package cloud` test behind a `contract` build tag, run by its own workflow.** A plain `_test.go` file would run inside `Build (stable)`'s `go test ./...`, a required check, which contradicts R10. The pure comparison logic is untagged, so its own tests (including the planted-wrong-declaration case) still run in the required build. This is the first build tag in the repo. Governs R5, R10.
- KTD5. **Lint covers the tagged files through `.golangci.yml` build tags.** Lint passing does not depend on contract outcomes, so this keeps the tagged files linted without gating on the suite. Governs R10.
- KTD6. **`pkg/box` owns the three consumer rules, and `pkg/run` calls them.** These are paused classification by declared statuses, the dead-VM rule from the declared dead flag, and size/image delivery from the declared source. `box.PausedStatus` stays for its `cmd/` callers, which pass no provider id. Governs R8, R11, R12.
- KTD7. **`pkg/box/capabilities.go` is unchanged; a `pkg/box` test checks its type assertions against the declarations.** Re-expressing it is deferred scope, and the agreement test means the two cannot disagree unnoticed. Governs R6.
- KTD8. **A negative cell counts as proven only when the suite drives the scenario that would produce the positive.** For example, "never reports dead" is proven for a backend whose fake can kill a process and observe the status. Otherwise it stays declared-unproven. Governs R4, R7.

### High-Level Technical Design

One source feeds three readers, and the suite checks the source against the fakes:

```mermaid
flowchart LR
  D["pkg/cloud declarations<br/>(value + proven mark per cell)"]
  S["contract suite<br/>(tag: contract)"]
  F["per-provider fakes<br/>(pkg/cloud tests)"]
  B["pkg/box: List, Exists,<br/>size/image delivery"]
  R["pkg/run VMBoxes.ensure"]
  E["embedders (R1 enumeration)"]
  D --> S
  F --> S
  D --> B --> R
  D --> E
```

The suite's verdict for each cell, as described in KTD2:

| Mark | Check exists | Check agrees | Result |
|---|---|---|---|
| proven | yes | yes | pass |
| proven | yes | no | fail (R6) |
| proven | no | — | fail: unbacked claim |
| declared-unproven | no | — | reported unproven (R7) |
| declared-unproven | yes | — | fail: mark is stale |

Directional shape of a declaration, not a specification:

```text
Declaration(id):
  Pause:          Cell{Stop | SnapshotDelete | SnapshotMemory | Unsupported, proven}
  StoppedIn:      Cell{List | ListPaused | Both | None, proven}
  PausedStatuses: Cell{["stopped", ...], proven}
  SSHReady:       Cell{Probe | FromStatus | Never, proven}
  ReportsDead:    Cell{bool, proven}
  ConfigOptional: Cell{bool, proven}
  Size, Image:    Cell{FromRequest | FromConfig(key) | Unsupported, proven}
  Images, Sizes, Restart, SnapshotDestroy, Dial, AuthorizeKey: Cell{bool, proven}
```

### Assumptions

- The ids hardcoded in each provider's map function (`Provider: "<id>"`) are the same strings as `box.Providers`; the KTD1 test proves it.
- The azure fake calls `viper.Reset` on cleanup, so suite subtests run sequentially and each harness sets its own viper keys.

---

## Implementation Units

### U1. Declarations, enumeration and the comparison logic

**Goal:** Every backend has a declaration with values taken from today's code, callers can list them, and a pure function compares a declaration with observed behavior.

**Requirements:** R1, R2, R3, R4, R6, R9; KTD1, KTD2, KTD3, KTD8.

**Dependencies:** none.

**Files:**
- `pkg/cloud/matrix.go` (new)
- `pkg/cloud/matrix_test.go` (new, untagged)

**Approach:**
1. Define the cell types and one declaration per provider per KTD3. Take every value from the per-provider table in Sources, with every mark declared-unproven at first.
2. Add enumeration both ways: the cells of one backend, and the backends where a named cell has a given value.
3. Add a proven-only view that answers "not supported" for a declared-unproven cell (R9).
4. Add the pure comparison: given a declaration, a cell, and an observed value, return agree, disagree, or unbacked, following the KTD2 table.

**Patterns to follow:** `ErrUnsupported` wrapping in `pkg/box/capabilities.go`. Terse prose doc comments like those on the optional interfaces in `pkg/cloud/cloud.go`.

**Test scenarios:**
- Every one of the 11 ids has a declaration, and no other id does.
- Listing hetzner's cells returns pause = snapshot-and-delete and snapshot destroy = true.
- Listing backends with tunneled dial returns exactly boxes and openshell.
- Covers AE1. A declaration saying hetzner pause = stop, compared with an observed snapshot-and-delete, returns disagree.
- A cell marked proven with no observation returns unbacked.
- Covers AE4. The proven-only view answers "not supported" for a declared-unproven size listing that the plain view answers true.
- An unknown id returns a not-found error rather than an empty declaration.

**Verification:** The table matches the code for every backend on review against the Sources table, and the untagged tests pass in the normal build.

### U2. The contract suite over existing fakes

**Goal:** One parametric suite runs every cell's check against every backend whose fake can exercise it, and marks those cells proven.

**Requirements:** R4, R5, R6, R7; KTD2, KTD4, KTD8.

**Dependencies:** U1.

**Files:**
- `pkg/cloud/contract_test.go` (new, tag `contract`)
- `pkg/cloud/contract_harness_test.go` (new, tag `contract`)
- `pkg/cloud/matrix.go` (flip marks to proven as checks land)

**Approach:**
1. Write one harness constructor per backend that builds the provider on its existing fake: `newTestAC`, `fakeec2.New`, `newFakeARM`, `newFakeBoxes`, `newTestCHProvider`, `newTestFCProvider`, `newFakeGCP`, `newTestOpenShell`, `newTestStaticProvider`, and the ovh and hetzner fakes from U3.
2. Add one check per cell that drives the provider and returns the observed value. Interface presence is a type assertion on every backend. Size and image delivery go through `Deploy` on fakes that record the request.
3. Run backends as sequential subtests. Feed each observation to U1's comparison, and fail on disagree, unbacked or stale per KTD2.
4. End with a report of every declared-unproven cell, by backend, through `t.Log`, never `t.Skip` (R7).

**Execution note:** Write each check against a backend whose behavior is already pinned by an existing test (for example `TestAC_PauseResume`, `TestAwsPause`) before relying on it for the rest.

**Patterns to follow:** The fake constructors listed above. The comment-explains-why style of `pkg/cloud/ac_test.go` and `pkg/cloud/azure_api_test.go`.

**Test scenarios:**
- Interface presence matches the declaration on all 11 backends, including fc reporting no `ImageLister`.
- Pause on ac, aws, azure, gcp, openshell and ovh observes a stop or shelve, and the VM still exists.
- Pause on fc and boxes observes a memory snapshot with the VM kept.
- Pause on ch and static returns their unsupported sentinels.
- A stopped ac or aws VM appears in `List` with status `"stopped"`.
- A paused fc VM appears only in `ListPaused`.
- An ovh shelved VM appears in both `List` and `ListPaused`, as declared.
- fc and ch report `"dead"` after the fake process dies; ac's fake shows no dead status after its container stops (KTD8).
- ch's SSH readiness turns true only after the probe succeeds; fc's follows status.
- Size and image delivery: a deploy through each fake that records its request (fakeec2, boxes, ovh, hetzner, and the ac/ch/fc doubles) with a sentinel size and image shows each value in the request, or in the declared config key, as declared.
- Covers AE2. aws's "never reports dead" cell appears in the closing report as declared-unproven, and the suite still passes.

**Verification:** With the `contract` tag the suite passes. Every cell is either proven or listed in the closing report. Flipping any proven cell's value in `pkg/cloud/matrix.go` makes the suite fail.

### U3. Fake additions for the cells existing fakes cannot reach

**Goal:** hetzner's lifecycle, boxes' size listing, and ovh's shelve/list round trip can be exercised, so those cells, including AE1's, can be proven.

**Requirements:** R5, R6; AE1.

**Dependencies:** U2.

**Files:**
- `pkg/cloud/hetzner_lifecycle_test.go` (new: a stateful hetzner API fake)
- `pkg/cloud/boxes_test.go` (add `/api/sizes` to `fakeBoxes`)
- `pkg/cloud/ovh_test.go` (add one stateful handler for the suite)
- `pkg/cloud/contract_harness_test.go`, `pkg/cloud/matrix.go`

**Approach:**
1. Build the hetzner fake on `httptest` with the hcloud client's endpoint option, as `fakeHetznerForDestroy` does. It serves shutdown, create_image, action polling, primary-IP updates, server delete, and the `labelOwner=onctl` image list that `ListPaused` reads.
2. Add the sizes route to `fakeBoxes`, using the payload shape `TestProviderBoxes_ListSizes` already serves.
3. Give ovh one handler that keeps instance state across shelve and list calls.
4. Wire all three into the harness and mark the newly exercised cells proven.

**Patterns to follow:** `pkg/cloud/hetzner_destroy_test.go`, `pkg/cloud/boxes_test.go` `newFakeBoxes`, `pkg/cloud/ovh_test.go` `newOvhFakeServer`.

**Test scenarios:**
- Covers AE1. Hetzner pause through the new fake records a snapshot then a server delete, and `ListPaused` then returns the VM.
- Hetzner resume through the fake recreates the server from the snapshot.
- boxes size listing through `fakeBoxes` returns the served sizes.
- ovh pause then list shows the instance shelved in `List` and present in `ListPaused`.

**Verification:** hetzner pause, stopped listing and snapshot destroy are proven. boxes size listing and ovh pause are proven. AE1's planted edit fails the suite.

### U4. CI workflow and lint coverage

**Goal:** Every pull request runs the suite in a job that shows red on failure without blocking the merge.

**Requirements:** R10; KTD4, KTD5; AE5.

**Dependencies:** U2.

**Files:**
- `.github/workflows/contract.yml` (new)
- `.golangci.yml` (add the `contract` build tag)

**Approach:**
1. Create a workflow on pull requests and pushes to `main`, with one job named "Contract" that runs the `pkg/cloud` suite with the `contract` tag. Mirror `build.yml`'s checkout, Go install and cache steps.
2. Keep "Contract" out of branch protection's required checks. Leave `build.yml` unchanged.
3. Add the build tag to `.golangci.yml` so the required Lint job also lints the tagged files.

**Patterns to follow:** `.github/workflows/build.yml` (pinned action SHAs, Go cache restore, concurrency cancel).

**Test expectation:** none -- CI configuration; proven by the PR's own run.

**Verification:** This PR shows a "Contract" check. A temporarily planted wrong declaration turns it red while the PR stays mergeable, and is reverted before merge. Lint reports on the tagged files.

### U5. `pkg/box` reads the matrix

**Goal:** Paused classification, the dead-VM rule, and size/image delivery come from the declarations, which fixes the R12 behaviors.

**Requirements:** R8, R11, R12; KTD1, KTD6, KTD7; AE6.

**Dependencies:** U1.

**Files:**
- `pkg/box/box.go` (`List`, `Exists`, and a new size/image delivery method on `Client`)
- `pkg/box/box_test.go`
- `pkg/box/matrix_test.go` (new: id and capabilities agreement)

**Approach:**
1. `Client.List` classifies a `List` VM as paused when its status is in the backend's declared paused statuses. `PausedStatus` stays as is for `cmd/`.
2. One `Client` rule decides whether a VM is dead and replaceable, from the declared dead flag. `Exists` uses it in place of the fc/ch id check.
3. A `Client` method applies a requested size and image to a `cloud.Vm` per the declared source: set it on the Vm, write the declared config key, or return an `ErrUnsupported`-wrapped error (R11).
4. A `Client` wrapped under an id with no declaration, as `box.Wrap` allows for fakes and embedders, keeps today's behavior: `PausedStatus` classification, no dead rule, and size and image set on the Vm only.
5. Add tests that the declaration ids equal `box.Providers`, that every capabilities.go type assertion agrees with the declared interface presence (KTD7), and that `imageProviders` in `pkg/box/provision.go` agrees with the declared image source except for the recorded fc/ch divergence.

**Patterns to follow:** `pkg/box/box_test.go` `fakeProvider` with `box.Wrap`. `TestCreate_RecreatesADeadMicroVM` for the dead rule.

**Test scenarios:**
- An openshell VM listed with status `"paused"` lands in paused, not running.
- A boxes VM with status `"paused"` lands in paused.
- An aws VM with status `"stopped"` still lands in paused, unchanged.
- `Exists` ignores a dead fc VM and a dead ch VM, as today.
- A size request on gcp writes `gcp.type`; on hetzner it is set on the Vm and writes no config key.
- Covers AE6. An image request on gcp returns an error matching `ErrUnsupported` and naming the image.
- An image request on azure returns an unsupported error instead of writing `azure.vm.image`.
- A size request on openshell returns an error matching `ErrUnsupported` and naming the size.
- Empty size and image requests change nothing on any backend.
- For every backend other than openshell and boxes, the declared paused statuses classify each status the backend emits (for example azure `"VM deallocated"`, hetzner `"off"`, ovh `"SHELVED"`, and each running status) the same way `box.PausedStatus` does, so no change beyond R12 slips in.
- A `Client` wrapped as `"fake"` classifies, checks dead VMs, and delivers size and image exactly as before.
- The declaration ids equal `box.Providers`.
- Removing `"ac"` from `imageProviders` makes the image agreement test fail.
- Removing `KeyAuthorizer` from boxes' declaration makes the agreement test fail.

**Verification:** `pkg/box` tests pass, and `TestCreate_RecreatesADeadMicroVM` passes unchanged.

### U6. `pkg/run` uses the `pkg/box` rules

**Goal:** `VMBoxes.ensure` resumes paused VMs on every backend and stops writing per-provider config keys itself.

**Requirements:** R8, R11, R12; AE3, AE6.

**Dependencies:** U5.

**Files:**
- `pkg/run/boxes.go`
- `pkg/run/boxes_test.go`

**Approach:**
1. Replace the status-only dead check in `ensure` with U5's dead rule.
2. Replace the two `viper.Set` calls with U5's size/image delivery, and return its unsupported error before any VM is created.
3. Update the comments that name fc/ch and ac/aws to point at the matrix instead.

**Patterns to follow:** `pkg/run/boxes_test.go` `fakeVMProvider` with `vmBoxes(id, vms...)`.

**Test scenarios:**
- Covers AE3. `ensure` for an openshell VM in status `"paused"` calls `Resume` and returns the resumed VM.
- `ensure` for a dead fc VM creates a new one, as today.
- `ensure` with a size on gcp creates a VM after setting `gcp.type`.
- Covers AE6. `ensure` with an image on gcp returns an unsupported error, and `Deploy` is never called.

**Verification:** `pkg/run` tests pass, and `pkg/run/boxes.go` has no provider names and no `viper.Set` calls left.

---

## Verification Contract

- `go test -race ./...` passes, which is what the required `Build (stable)` check runs. It includes U1's comparison tests and U5/U6's consumer tests.
- `go test -tags contract ./pkg/cloud/...` passes locally and in the new "Contract" job.
- `golangci-lint run` passes with the `contract` tag configured.
- `go vet -tags contract ./...` is clean.
- The planted-failure check: change hetzner's pause in `pkg/cloud/matrix.go` to stop, see the contract suite fail on hetzner pause, then revert.

## Definition of Done

- Every R1–R12 is met, and AE1–AE6 each have a passing test or a recorded CI observation (AE5).
- Every cell is proven or appears in the suite's declared-unproven report; none is skipped.
- The PR shows the "Contract" check, and it is not a required check.
- No provider-id string comparison or `viper.Set` remains in `pkg/run/boxes.go`.
- Dead-end or experimental code from abandoned approaches is removed from the diff.
- The PR description lists the R12 behavior changes, including the `onctl ls` and TUI effect, so the maintainer can review them as changes.
