# Conformance framework

Offline-first verification and drift monitoring for the RHCS Terraform provider. Design: [`specs/2026-12-02-conformance-framework-design.md`](specs/2026-12-02-conformance-framework-design.md).

## Tiers

| Tier | Name | Needs | Time | Catches |
|------|------|-------|------|---------|
| 0 | Schema diff | nothing | ms | removed/renamed attributes, required↔optional flips, type changes — the "existing configs break" class |
| 1 | Stub CRUD | nothing (offline) | seconds/case | wrong requests, wrong state mapping, validation regressions, non-empty re-plan |
| 2 | Cassette replay | nothing (offline) | minutes | drift between committed state and recorded OCM responses |
| 3 | Live read-only | OCM token + a real cluster id | minutes | OCM accepts and returns the fields; real API drift |
| 4 | Live cluster | CI profile cluster | tens of minutes | end-to-end apply/destroy; the e2e residual |

A case is only **verified** at tier 3 or above. Tier 1 green means the Terraform→request mapping is right, not that OCM honours the field; reports call that **mapped-only** and never aggregate the two.

## Commands

```bash
make conformance                              # tier 0+1 against your working tree
make conformance-version VERSION=1.7.14       # tier 0+1 against a published version
go run ./conformance/cmd/conformance schema --baseline 1.7.14 --candidate local
go run ./conformance/cmd/conformance baseline --version 1.7.14
go run ./conformance/cmd/conformance upgrade --from 1.7.14 --candidate local
make conformance-corpus-regen                 # after an intentional corpus change
make check-conformance-corpus                 # part of make pre-push-checks
podman run --rm -v "$PWD:/src:Z" conformance:test run --tier=1 --cases /opt/conformance/cases --provider registry --version 1.7.14
```

Local runs use `dev_overrides` against the build `make install` writes, and are labelled `dev`; `dev` is never skipped by `since` or `skip_if`.

Tier 3 and 4 need credentials:

```bash
OCM_TOKEN=... RHCS_CLUSTER_ID=<real cluster> \
  go run ./conformance/cmd/conformance run --tier=3 --case hcp-autoscaler/create
go run ./conformance/cmd/conformance run --tier=4 --label-filter='day2 && critical'
```

Tier 2 replays a recorded cassette per case, resolved as `<cassette-dir>/<case id>.jsonl` (default `conformance/cassettes`). A missing or stale cassette fails loudly with the `record` command to run — it never falls back to fixtures, because a silent fallback is how a rotted cassette passes.

Tier 3 is read-only: it imports the resource, refreshes, and plans. Only changes inside a case's `drift_paths` count as drift; other churn is reported as `volatile` and does not alert.

## Adding a case

Create `conformance/cases/<feature>/<case>.yaml`. No Go changes.

```yaml
id: hcp-autoscaler/create
since: "1.7.0"          # first provider version that must pass
tier: 1                 # lowest tier that can execute it
feature: ROSA-88
fixtures:               # stub responses, first declared wins
  - method: PATCH
    path: /api/clusters_mgmt/v1/clusters/{id}/autoscaler
    respond: {status: 200, body: autoscaler-1h.json}   # body inline or a file next to the case
hcl: |
  resource "rhcs_hcp_cluster_autoscaler" "this" { cluster = "123" }
steps:
  - apply
  - assert_request: {method: PATCH, path: /api/clusters_mgmt/v1/clusters/123/autoscaler, json: {max_pod_grace_period: 1}}
  - assert_state: {path: "resource.rhcs_hcp_cluster_autoscaler.this.max_node_provision_time", equals: "1h"}
  - plan: {expect: empty}
drift_paths: [max_pod_grace_period]   # optional; defaults to the assert_state paths
```

Rules:

- Assertions cover three surfaces only: recorded OCM requests, terraform exit codes, and `terraform show -json` state. JSON matching is subset-based.
- The grammar is deliberately shallow. A case needing a computed id threaded through several resources belongs in the Ginkgo suite (`subsystem/`), with a case here asserting the request shape.
- `skip_if` is a **skip predicate** on a case or a step: `{provider_version: "<1.8.0"}` skips when the provider is older than 1.8.0.
- The stub always serves the SSO token endpoint; the configured token is a syntactically valid JWT because the provider decodes it.

## The compatibility gate

`conformance/cases/**` and the committed states under `conformance/corpus/<case>/<version>/` are frozen by `SHA256SUMS` and checked in `make pre-push-checks`. Never edit an existing entry by hand:

- intentional change → `make conformance-corpus-regen` and commit the new checksums;
- must-stay exception → an entry in `conformance/corpus/waivers.yaml` with `path`, `ticket`, `reason`.

`baseline` records the state, the apply request log, and a separate refresh request log (`requests.json`, `refresh_requests.json`). Record baselines with the image (`podman run ... baseline`) so the committed states carry the same Terraform version as `build/conformance.Dockerfile`.

`baseline` records the state and request log a released provider produces. `upgrade` replays that state with the candidate: `init -upgrade`, `validate`, refresh, `plan -detailed-exitcode`. Exit 0 is a pass; anything else is a break candidate, attributed by comparing the candidate's requests against the baseline's **refresh** log: `provider-changed` (reads moved) or `drift-suspected` (reads unchanged). The apply log is not used, because an upgrade replays reads only.

## Recording cassettes

```bash
OCM_TOKEN=... RHCS_CLUSTER_ID=<real cluster> \
  go run ./conformance/cmd/conformance record --case hcp-autoscaler/create --out conformance/cassettes/hcp-autoscaler/create.jsonl
```

Recording proxies live OCM traffic through a local TLS server, redacts token-shaped JSON keys, and rewrites the real cluster id to `123` so a cassette matches committed state fixtures. It performs real side effects: it belongs to a tier-4 run. Cassettes older than the configured maximum age fail tier 2 loudly instead of passing quietly.

## Composing a `/verified` comment

```bash
go run ./conformance/cmd/conformance report --in bin/conformance/results.json --format markdown
```

The output states verified / mapped-only / skipped / no-baseline / volatile / failed and lists every case with the tier it reached. Cite the mapped-only cases as mechanical evidence and the tier-3/4 cases as acceptance evidence; a stub-only run is never presented as feature verification.

## Baseline matrix

`conformance/versions.yaml` pins the latest patch of the last three minors. Bump it when a minor ships: image size and tier-0/1 runtime scale linearly with the list.
