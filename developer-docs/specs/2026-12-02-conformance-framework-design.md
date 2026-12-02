# Conformance framework — offline-first provider verification and drift monitoring

- Status: design, approved approach (case corpus + black-box runner, cassettes as a response source)
- Date: 2026-12-02
- Ticket context: takes over the mechanical execution of `/verified` test cases for provider features (e.g. ROSA-88) and adds a release-to-release compatibility gate.

## 1. Intent

Two jobs, one machine:

1. **Verification factory.** A developer runs one command against their working tree, with no cluster and no OCM credentials, and gets a verdict on "does this provider still turn these Terraform configs into the right OCM requests and state".
2. **Breakage and drift monitoring.** The same case corpus is run against *published* provider versions and, at the top tier, against live OCM, so that a new provider release that breaks an existing configuration — or OCM behavior that drifts under a provider we trust — fails loudly and early.

Preventing breakage of existing configurations is the primary goal. Everything else is scored against how much it contributes to that.

**What `/verified` evidence means here** (decided): the offline tiers replace the *mechanical execution* of the mapping cases — nobody hand-runs `CR1`, `UP3`, `VA2` any more — but they do not replace the *acceptance* evidence. A PR comment is composed as "T1 for mapping (`<n>` cases, offline) + T3/T4 for acceptance (`<m>` cases, credentialed)". A stub-green run alone is never presented as feature verification, because stub traffic cannot prove OCM honours a field.

## 2. Goals / non-goals / anti-goals

### Goals

- G1 — `make conformance` runs offline locally (tiers 0 and 1), no cluster, no credentials, in seconds to a couple of minutes.
- G2 — the same case corpus runs against HEAD (dev build) and any published `terraform-redhat/rhcs` version, selected by CLI/Make flag.
- G3 — a compatibility gate: frozen HCL corpus plus committed state fixtures per released version; upgrading a fixture to a new provider must produce an empty plan and pass `validate`.
- G4 — drift monitoring: the same runner at live-OCM read-only tier on a schedule; cassette re-recording shows OCM payload drift without a cluster.
- G5 — one machine-readable result (JSON + JUnit) that feeds both a CI dashboard and the markdown of a `/verified` PR comment.
- G6 — adding a test case is **data-only** (no Go changes). This is the difference between a framework and another test suite.

### Non-goals

- Replacing `provider/...` unit tests or the existing Ginkgo subsystem suite. Those stay; the corpus references their behavior rather than duplicating the Go-level assertions.
- Cross-client verification (OCM API, ROSA CLI, CAPA, UI) for a feature ticket. We verify the Terraform provider's column.
- A web UI, a database, or multi-user run state.
- Creating and destroying clusters outside the existing e2e profiles.

### Anti-goals

- A framework where a new case needs a Go file. If that happens, stop — the abstraction is wrong.
- Local runs that need network or credentials to be meaningful.
- Cassettes that silently rot. A stale cassette must be a visible failure, not a quiet pass.
- Reporting a stub-tier green as "verified". The result must carry the highest tier reached per case.

## 3. Constraints and enabling facts

- **Provider OCM endpoint is an attribute.** `provider "rhcs" { url, token, trusted_cas }` — so any released binary can be pointed at a local stub. No harness fork is needed for cross-version testing.
- **The existing stub is reachable from another process.** `subsystem/hcp/hcp_test.go` uses `MakeTCPTLSServer()` (ocm-sdk-go/testing), a real TCP TLS server, not `httptest` in-process only. A released provider binary can talk to it.
- **Two provider sources must coexist.** Dev build installs to `~/.terraform.d/plugins/terraform.local/local/rhcs/<version>/<os>_<arch>` (`make install`); published versions come from the registry as `terraform-redhat/rhcs`. The runner must generate `required_providers` accordingly, and the image must pre-mirror published versions for air-gapped use (`terraform providers mirror`).
- **UBI9, air-gapped.** Base on the existing `build/ci-tf-e2e.Dockerfile` lineage: `registry.access.redhat.com/ubi9/go-toolset`, terraform installed from the HashiCorp RHEL repo with a pinned version, `jq`, `git`, `make`. Everything else (provider versions, corpus, cassettes) baked at build time.
- **No secrets in the repo.** Cassettes must be redacted before commit (gitleaks runs in pre-commit and in `make pre-push-checks`).
- **CI placement is cross-repo.** Periodic job config lives in `openshift/release`; Konflux config in `.tekton/`. Wiring the schedule is a separate PR and is not a blocker for local tiers.
- **Terraform version skew.** `terraform providers schema -json` output shape varies by Terraform version. The image pins one Terraform version used for schema dumps across all provider versions.
- **Dev builds do not carry a usable version.** `make install` writes the plugin under version `0.0.2` regardless of the tree it was built from, so a local build is indistinguishable from an ancient release. Local runs are labeled `dev` and `dev` is treated as newer than every version in the matrix: `since` and `skip_if` never skip a dev run.

## 4. Approaches considered

1. **Parameterise the existing Ginkgo subsystem suite** (add `PROVIDER_SOURCE`/`PROVIDER_VERSION` to `subsystem/framework`, run `ginkgo -r subsystem` per version). Cheapest, but the specs assert against current code's expectations and current stub bodies, so an old provider is graded by new rules; and old providers reject new attributes, so per-version manifests are needed anyway. It answers "does our suite pass on old code", which is not the question.
2. **Case corpus + black-box runner** — HCL and assertions live in data files; the runner only knows Terraform and HTTP. Provider-agnostic by construction.
3. **Record/replay cassettes only** — capture real OCM traffic once, replay for every version. Highest fidelity, but redaction and staleness are real costs.

**Chosen: 2, with 3 as a response source inside it.** The runner does not care whether responses come from a stub, a cassette, or live OCM; fidelity becomes a tier, not a rewrite. Approach 1's deep mapping assertions remain in the existing Ginkgo suite, which this framework does not replace.

## 5. Architecture

### 5.1 Tiers

| Tier | Name | Needs | Time | Catches |
|------|------|-------|------|---------|
| T0 | Schema diff | nothing (offline) | ms | removed/renamed attributes, required↔optional flips, type changes, block↔attribute changes, default changes. This is the "existing configs break" class. |
| T1 | Stub CRUD | nothing (offline) | seconds/case | wrong requests, wrong state mapping, validation regressions, non-empty second plan |
| T2 | Cassette refresh | nothing (offline) | minutes | drift between committed state fixtures and recorded OCM responses; schema/attribute mapping drift on refresh |

Cassettes and committed states must agree on object IDs. Recording rewrites the real cluster ID to the case's synthetic ID (`123`) in request paths and JSON string values, so a state fixture recorded under `123` refreshes cleanly through the cassette. Without that rewrite T2 cannot refresh anything and the tier is fictional.

Cassettes are recorded **during a T4 run**, not by a separate credentialed command: a recording is a full apply/destroy with side effects and needs the e2e profile's cluster and teardown. `conformance record` is a thin wrapper that runs one case at tier 4 with the recorder attached.
| T3 | Live read-only | OCM credentials + a real cluster ID (no writes to the cluster object) | minutes | OCM actually accepts and returns the fields; real API drift under a trusted provider |
| T4 | Live cluster | CI profiles (`tests/ci/profiles/*.yml`) | tens of minutes | end-to-end apply/destroy behavior; the residual e2e cases from the ROSA-88 plan |

A case declares the lowest tier it can run at. A result records the highest tier it reached. Only T3+ counts as "verified" for `/verified` evidence; the report says so explicitly.

T3 never uses committed fixtures: committed states reference synthetic IDs (`123`, `1234`) that do not exist in a real account, so refreshing them returns 404 rather than drift. T3 takes a real cluster ID from the environment (`RHCS_CLUSTER_ID`, defaulting to the CI profile's cluster) and captures its baseline state live with the baseline provider version, in a per-run directory that is never committed. Account-scoped cases (IAM roles, policies, versions) need no cluster and run at T3 without one.

### 5.2 Components

```
conformance/
  cmd/conformance/main.go        CLI: run, report, baseline, record
  cases/*.yaml                   case definitions (data only)
  corpus/<case>/<version>/       frozen HCL + committed state.json
  cassettes/<case>/*.jsonl       recorded OCM responses (redacted)
  fixtures/                      static JSON response bodies referenced by cases
  internal/stub/                 route table from a case's fixtures
  internal/provider/             provider source resolution + main.tf generation
  internal/tf/                   init/plan/apply/refresh/validate, -detailed-exitcode
  internal/cassette/             record (reverse proxy) + replay
  internal/schema/               normalize + diff providers schema JSON
  internal/report/               JSON + JUnit writers, markdown verdict
```

- **Language: Go.** Reuses `ocm-sdk-go/testing` (already a dependency) for the TLS stub, plus yaml, JUnit, and the existing Go toolchain in the image. No new dependency outside the module.
- **Container: `build/conformance.Dockerfile`.** UBI9, same base and Terraform pin as `build/ci-tf-e2e.Dockerfile`, plus a build-time `terraform providers mirror` of N baseline versions and the baked corpus/cassettes. `ENTRYPOINT ["conformance"]`. Local use is `podman run -v $PWD:/src conformance run --tier=1 --provider-source=local`, so local and CI are the same binary, not merely the same idea.
- **Make targets** (thin wrappers over the image or the local binary):
  - `make conformance` — T0 + T1 on the working tree.
  - `make conformance-version VERSION=x.y.z` — T0 + T1 against a published version.
  - `make conformance-baseline VERSION=x.y.z` — record state fixtures for a released version.
  - `make conformance-record CASE=<id>` — record a cassette by running that one case at tier 4 against the profile cluster (redacted, credentialed, real side effects, teardown).
  - `make conformance-report` — markdown for the `/verified` comment from the last JSON.

### 5.3 Case format (the factory contract)

```yaml
id: hcp-autoscaler/update-scale-down
since: "1.7.0"            # first provider version that must pass this case
tier: 1                    # lowest tier that can execute it
feature: ROSA-88           # requirement tag, for report rollup
requires: [hcp]            # gating flags, resolved by the runner
fixtures:
  - method: POST
    path: /api/clusters_mgmt/v1/clusters/123/autoscaler
    respond: {status: 201, body: fixtures/hcp-autoscaler-created.json}
hcl: |
  resource "rhcs_hcp_cluster_autoscaler" "this" { ... }
steps:
  - apply
  - assert_request: {method: PATCH, path: /api/clusters_mgmt/v1/clusters/123/autoscaler,
                     json: {scale_down: {enabled: true}}}
  - assert_state: {path: "resource.rhcs_hcp_cluster_autoscaler.this.scale_down.0.enabled", equals: true}
fixtures_dir: fixtures/            # <dir>/<case>/<version>/ if present, else <dir>/<case>/, else <dir>/
  - plan: {expect: empty}
skip_if:
  provider_version: "<1.7.0"   # attribute does not exist in older releases
drift_paths:                   # attributes that count as drift at T3; default = assert_state paths
  - max_nodes_total
```

Steps also accept `skip_if`, so one case can carry an assertion only the older minors need:

```yaml
steps:
  - assert_request: {method: PATCH, path: /api/clusters_mgmt/v1/clusters/123/autoscaler,
                     json: {max_nodes_total: 10}}
    skip_if: {provider_version: ">=1.8.0"}
```

Fixture resolution is shared-first: `fixtures/<case>/` by default, overridden per version by `fixtures/<case>/<version>/` only for cases where old payloads genuinely differ.

Rules the builder must honour:

- Adding a case touches `cases/`, sometimes `fixtures/`. Never Go.
- `since` and `skip_if.provider_version` are how version skew is expressed. A case that cannot apply to an old version must be skipped *and reported as skipped with reason*, never failed.
- Assertions are on three surfaces only: HTTP request observed by the stub, Terraform exit code/stdout, and `terraform show -json` state. The grammar is **deliberately shallow** — integer indexes, `equals`, JSON-subset, `absent` — with no conditionals or variable binding. Anything needing a computed ID threaded through several resources stays in the Ginkgo subsystem suite. When a case cannot be expressed here, the answer is a Ginkgo test plus a case that asserts the request shape, not a richer YAML grammar.
- No case may depend on ordering with another case.

### 5.4 Backward-compatibility gate (primary goal)

1. **Frozen corpus.** `corpus/` HCL is never edited, only added. A committed `corpus/SHA256SUMS` is checked in CI; a changed existing entry fails unless a `corpus/waivers.yaml` entry names a ticket and a reason.
2. **Baselines.** `make conformance-baseline VERSION=x.y.z` runs the whole corpus with that released provider and commits `<state.json>` per case under `corpus/<case>/<version>/`.
   - **Baseline matrix:** the latest patch of the last three minor releases, bumped by hand in `conformance/versions.yaml` when a minor ships. Not every release: image mirror size and T0/T1 runtime scale linearly with it.
   - **Missing baseline:** a case with no baseline for a version is reported as `no-baseline`, never as a pass. The gate requires a baseline only when `since <= version`, so a case added today does not retroactively demand a run against every old release; the gate's coverage shrinks only visibly.
3. **Upgrade gate** for a candidate version, per baseline:
   - copy state to a temp dir, pin the candidate provider version,
   - `terraform init -upgrade`, then `terraform validate` on the frozen HCL,
   - refresh (T2 cassette, or T3 live), then `terraform plan -detailed-exitcode` — must exit 0.
   - A `2` (churn) is a break candidate: the report prints the plan JSON attribute diff, not just the exit code.
4. **Schema gate (T0).** Diff `providers schema` between consecutive releases and classify: `removed`, `renamed` (same type removed and added in one diff), `type_changed`, `required_changed`, `default_changed`, `block_to_attribute`. Removal/rename/required changes fail; type/default changes warn.

### 5.5 Drift monitoring

- **T3, scheduled:** refresh committed state fixtures against live OCM read-only; only changes inside a case's `drift_paths` count as drift. Attribute churn outside those paths (computed fields, cluster `state`, version after an upgrade, console URL, timestamps, node counts) is reported as `volatile` and does not alert, because otherwise the monitor is noisy by construction and gets muted.
- **Cassette re-record, on the T4 schedule:** re-record during the periodic tier-4 run (that is where real side effects and teardown live) and diff against the committed cassettes. Payload differences are OCM drift even when no provider changed. Committed cassettes carry `recorded: <date>` and `ocm: <endpoint>` headers; T2 fails a cassette older than the configured age and prints the re-record command, so staleness is loud.
- **T0 versus latest release, scheduled:** schema drift between the last two published versions.

### 5.6 Honesty rules (how the framework avoids lying)

- A case is only "verified" at tier ≥ 3. T1 green means the mapping is right, not that OCM honours the field. T1 still counts as *executed* evidence for mapping cases in a `/verified` comment, labeled as such — it is the mechanical replacement, not the acceptance proof.
- Every result row carries: case id, tier reached, provider version, terraform version, duration, verdict, skip reason, and — for any non-empty plan at T2/T3 — the cassette record date and a request-path diff, so the report can say `drift-suspected` (same requests, different responses) versus `provider-changed` (requests moved) instead of leaving a human to bisect.
- A skipped case with no reason is a failure of the framework, not a pass.
- The report never aggregates away the tier: "12 verified / 4 mapped-only / 1 skipped" is a valid summary; "17 passed" is not.

## 6. Rollout

| Phase | Work | Value |
|-------|------|-------|
| 0 | T0 schema differ + `corpus/` seed (classic cluster, HCP cluster, HCP autoscaler, machine pool, IAM roles, IDP) + SHA256SUMS check in `make pre-push-checks` | immediate breakage detection, no cluster, no OCM |
| 1 | T1 runner + port ~10 ROSA-88 subsystem cases from the plan into `cases/` | local dev loop with released-version comparison |
| 2 | `build/conformance.Dockerfile` + make targets + provider mirror | reproducible local/CI parity |
| 3 | T2 cassettes (record/replay) + staleness policy | offline drift on committed state |
| 4 | T3 live read-only job in `openshift/release` (separate PR) | real drift monitor |
| 5 | T4 wiring into the e2e job using existing profiles | e2e residue from the ROSA-88 plan |

Phases 0–2 are the deliverable that satisfies "a developer can run this locally against their source and compare against released versions". Phases 3–5 are the monitoring half.

CI placement: phase 0's `corpus/SHA256SUMS` check joins `make pre-push-checks` (blocking, milliseconds). `make conformance --tier=1` starts as an opt-in Prow presubmit target (`/conformance`) and becomes blocking once its runtime and flake rate are known; T2/T3 run periodically and alert rather than block, because OCM drift is not the author's fault.

## 7. What is left to the builder

- Exact YAML schema field names and the CLI flag/exit-code table.
- Schema normalization details (drop descriptions, sort, normalize `optional+computed` and nested-block representations across Terraform versions).
- Cassette redaction rules (authorization headers, tokens, identifiers) and the reverse-proxy implementation.
- Whether the stub tier reuses `subsystem/framework` helpers or duplicates the minimal route-table logic (duplication is acceptable if importing test-only Ginkgo code proves awkward).
- Periodic job wiring in `openshift/release`.
- Whether the JUnit consumer is the existing Prow reporter or a new step.
