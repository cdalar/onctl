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
- **Means:** a per-provider capability matrix declared in the library, checked by one shared contract suite, with `pkg/run`'s box resolution as its first reader.
- **Product authority:** the scope and decisions below were settled in a brainstorm with the maintainer on 2026-11-28/29. CI gating, real-instance runs, TUI, `onctl doctor` and agent/MCP export are deferred, not active scope.
- **Open blockers:** none.

---

## Product Contract

### Summary

Each of the 11 backends (ac, aws, azure, boxes, ch, fc, gcp, hetzner, openshell, ovh, static) publishes a machine-readable declaration of its capabilities, taken from what its code does today.
One parametric contract suite runs the same truth table against every backend's existing fake, and marks each cell proven or declared-unproven.
`pkg/run` reads the matrix in place of the provider knowledge it currently hand-codes.

### Problem Frame

What each backend can and cannot do lives in three places that drift independently: prose comments on `pkg/cloud/cloud.go`'s interfaces, roughly 28 hardcoded provider-id branches across `cmd/` and `pkg/box/`, and the maintainers' memory.
`pkg/box/capabilities.go` asks one capability at a time by type assertion and a literal `"fc"` check, and has no way to list them.
The only per-provider check that runs is a compile-time pin plus a type-assert loop (`pkg/cloud/pause_resume_test.go`); no test checks that a provider behaves as its comment says.

The `pkg/run` refactor has already copied this knowledge into a new package: `pkg/run/boxes.go` on main treats fc/ch `"dead"` records specially (:267-269), relies on ac/aws listing stopped VMs as paused (:259-260), and writes per-provider viper keys (:293, :296).
Each new consumer adds another copy.
No drift incident has been recorded yet; the value is preventing the first one as consumers multiply.

### Key Decisions

- **Declared and proven are one plan.** A matrix without tests is another prose copy; tests without declarations leave consumers nothing to read. (session-settled: user-directed — chosen over suite-only or declarations-only: each half is weak alone.) Governs R1, R5.
- **`pkg/run` box resolution is the first consumer.** (session-settled: user-directed — chosen over CI-first, TUI-first, agent/MCP-first: it is the live refactor already hand-coding provider knowledge.) Governs R8.
- **Declare from code first, prove after.** Declarations land for every backend immediately; proof catches up cell by cell. (session-settled: user-approved — chosen over prove-first: prove-first would hold `pkg/run` until every fake could exercise every cell.) Governs R3, R4, R9.
- **Retrofit `pkg/run` rather than block it.** Its Boxes resolver already merged (#1383), so it is changed to read the matrix. Governs R8.
- **The matrix lives in the library, not in docs.** Embedders of `pkg/` read the same declarations onctl does. Governs R1.
- **CI runs the suite without gating merges in v1.** (session-settled: user-approved — chosen over gating from day one: a merge-blocking policy is a separate decision.) Governs R10.

### Requirements

**Declarations**

- R1. Every backend declares its capabilities in the library, and a caller can list them per backend and list the backends that have a given capability.
- R2. The v1 capability set covers the provider behavior code branches on today: the six optional interfaces in `pkg/cloud/cloud.go` (image listing, size listing, restart, snapshot destroy, tunneled dial, key authorization), what pause does (stop vs snapshot-and-delete), whether stopped VMs appear in `List` or `ListPaused`, how SSH readiness is known, whether a VM can be reported `"dead"`, and whether the backend runs without an `onctl.yaml`.
- R3. Each declaration states what the backend's code does at the time of writing; v1 changes no backend's behavior.

**Proof**

- R4. Every cell of the matrix carries a status of proven (a contract test exercises it against that backend) or declared-unproven.
- R5. One shared parametric contract suite runs the same truth table against all 11 backends, using the fakes and process doubles that already exist in `pkg/cloud` tests.
- R6. A declaration that disagrees with the backend's behavior fails a contract test.
- R7. A cell the suite cannot exercise for a backend stays declared-unproven and is reported as such; it is never silently skipped or counted as proven.

**Consumers**

- R8. `pkg/run`'s box resolution reads the matrix wherever it currently encodes provider behavior, including the cases at `pkg/run/boxes.go:259-260`, :267-269 and :293-296.
- R9. A consumer can choose to rely on proven cells only.

**CI**

- R10. CI runs the contract suite on every pull request, and a failure is visible without blocking the merge.

### Acceptance Examples

- AE1. **Covers R6.** **Given** hetzner's declaration is edited to say pause stops the instance, **when** the contract suite runs, **then** a test for hetzner's pause fails, because the fake shows a snapshot plus a delete.
- AE2. **Covers R4, R7.** **Given** a backend whose fake cannot exercise restart, **when** the suite runs, **then** that backend's restart cell is reported declared-unproven and the run does not count it as passing.
- AE3. **Covers R8.** **Given** an fc VM whose process died out of band, **when** `pkg/run` resolves a box with that name, **then** it treats the record as replaceable because the matrix says fc reports `"dead"`, not because of a provider-id check in `pkg/run`.
- AE4. **Covers R9.** **Given** a consumer that asks for proven cells only, **when** a capability is declared-unproven for a backend, **then** that consumer treats the backend as not having it.
- AE5. **Covers R10.** **Given** a pull request that breaks a contract test, **when** CI runs, **then** the failure shows on the PR and the PR can still be merged.

### Success Criteria

- Planting a deliberately wrong declaration for any backend fails a contract test (AE1 is the reference case).
- The open `pkg/run` orchestration plan (#1381) can point at the matrix instead of listing which backends support what.

### Scope Boundaries

Deferred for later, not rejected:

- Making the contract suite gate merges.
- Nightly runs against real cloud instances.
- TUI gray-outs for actions a backend lacks.
- `onctl doctor` reporting from the matrix.
- Exporting the matrix to agents or MCP clients.
- Moving the remaining provider-id branches in `cmd/` and `pkg/box/` onto the matrix; v1 changes only `pkg/run`.
- Adding test files to `internal/provider{azure,gcp,ovh}`, which have none; v1 builds on the fakes in `pkg/cloud`.

### Dependencies / Assumptions

- The fakes merged in #1344 (`89813a5`) and the in-package doubles for fc, ch and boxes are enough to exercise most cells; cells they cannot reach stay declared-unproven per R7.
- `pkg/run/boxes.go` keeps its current shape while this lands; `pkg/run` units merge near-daily, so planning re-reads it first.

### Outstanding Questions

**Deferred to Planning**

- How the suite runs in CI without blocking merges (a separate job outside the required checks, or a test build tag). R10 fixes the behavior only.
- Whether `pkg/box/capabilities.go` is re-expressed on top of the matrix or left alongside it in v1, as long as the two cannot disagree.
- Whether "IdleTTL applies to boxes only" belongs in the matrix or stays a property of `pkg/run`'s service-backed Boxes.
- The exact count and list of provider-id branches; the brainstorm counted 28, concentrated in `pkg/box/box.go`, `cmd/root.go` and `cmd/sizes.go`.

### Sources / Research

- `docs/ideation/2026-11-28-open-ideation.md` — idea #7, "Prove the breadth: conformance suite + declared capabilities", and combo C4.
- `pkg/cloud/cloud.go` — `Vm.SSHReady` (:46-59), optional interfaces (:181-246), `CloudProviderInterface` with the pause and `ListPaused` contracts (:248-265). No lifecycle method takes `context.Context`.
- `pkg/box/capabilities.go` — `ErrUnsupported` (:16), `unsupported(what)` (:18-20), the literal `"fc"` branch (:29).
- `pkg/cloud/pause_resume_test.go` — the only check covering all providers today.
- `pkg/run/boxes.go` — the retrofit target (see R8).
- PR #1381 — open `pkg/run` orchestration plan that lists backend support by hand.
