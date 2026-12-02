# Conformance Framework Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** An offline-first, provider-version-parameterised runner that executes Terraform cases against a stub OCM API, gates provider releases on a frozen config corpus, and grows into live-OCM drift monitoring.

**Architecture:** A new `conformance/` package in the existing Go module holds the case model, a thin `terraform` process wrapper, a TLS stub OCM server built from per-case fixtures, and report writers. Cases are YAML data; the runner never imports provider internals, so the same case runs against a dev build and against any published `terraform-redhat/rhcs` version. Fidelity is a tier (0 schema → 5 live cluster), not a separate codebase.

**Tech Stack:** Go (repo module, `gopkg.in/yaml.v3`, `encoding/xml` stdlib), real `terraform` binary (pinned 1.15.4), `net/http/httptest` for the stub, UBI9 image derived from `build/ci-tf-e2e.Dockerfile`.

**Spec:** `developer-docs/specs/2026-12-02-conformance-framework-design.md`

## Global Constraints

- Offline tiers (0–2) MUST NOT require network, OCM credentials, or a cluster.
- Go code stays in the existing module `github.com/terraform-redhat/terraform-provider-rhcs`; no new module, no new third-party dependency (`gopkg.in/yaml.v3` and `encoding/xml` cover it).
- Run against the real `terraform` binary found via `exec.LookPath`; pin `1.15.4` in the image.
- Provider sources: dev build via `terraform.local/local/rhcs` + `dev_overrides`; published via `terraform-redhat/rhcs` + exact version pin.
- Never commit unredacted secrets in cassettes or fixtures (`gitleaks` runs in pre-commit and `make pre-push-checks`).
- Never report a stub-tier result as "verified"; every result carries the tier it reached.
- Commits use the repo format `<TICKET> | <type>(<scope>): <summary>` and are DCO-signed (`git commit -s`).
- `make pre-push-checks` must stay green; do not modify hooks to make it pass.

## Review Focus

- **Unmatched OCM request** (provider calls an endpoint the case did not declare): must fail the case with the recorded request shown, never hang or pass by accident.
- **Exit-code conflation** (`terraform plan -detailed-exitcode`: 0 clean, 1 error, 2 churn): treating 2 as an error, or 1 as drift, makes the breakage gate lie in both directions.
- **Version gating** (a case whose `since` is newer than the provider under test): must report `skip` with a reason, never `fail`.
- **Stale fixture/cassette versus real drift** (refresh of a committed state returns 404 or an unrecognised body): must be `drift-suspected` with the record date, not a silent clean plan.
- **Provider crash** (non-zero exit, no plan JSON on stdout): must be `fail` with captured logs, not a panic in the report writer.
- **Volatile attribute churn** (a live cluster's computed fields change on every refresh): must report `volatile`, not drift, or the monitor is muted within a month.
- **Dev build labeled as a release** (`make install` writes `0.0.2` regardless of tree): a local run must be `dev` and never skipped by `since`, or every dev run silently tests nothing.

---

### Task 1: Case model and loader

**Files:**
- Create: `conformance/case.go`, `conformance/case_test.go`
- Create: `conformance/testdata/cases/minimal.yaml`

**Interfaces:**
- Produces:
  - `type Loader struct{ Dir string }` with `func (l Loader) Load() ([]Case, error)` and `func (l Loader) LoadOne(id string) (Case, error)` (recursive `*.yaml` under `Dir`; error on duplicate `ID`)
  - `type Case struct { ID string; Since string; Tier int; Feature string; Requires []string; Fixtures []Fixture; HCL string; Steps []Step; SkipIf SkipIf; DriftPaths []string; SourcePath string }` with yaml tags `id, since, tier, feature, requires, fixtures, hcl, steps, skip_if, drift_paths`
  - `type Case struct` also has `func (c Case) EffectiveDriftPaths() []string` — `DriftPaths` when set, otherwise the dot-paths from every `assert_state`, so live drift checking needs no extra authoring
  - `type Fixture struct { Method, Path string; Respond Respond }`, `type Respond struct { Status int; Body string }`
  - `type Step struct { Verb string; AssertRequest *RequestAssert; AssertState *StateAssert; Plan *PlanExpect; SkipIf SkipIf }` — `Verb` is `"apply"`, `"refresh"`, `"destroy"`, or empty
  - `type RequestAssert struct { Method, Path string; JSON map[string]any }` (yaml tag `json`)
  - `type StateAssert struct { Path string; Equals any; Absent bool }`
  - `type PlanExpect struct { Expect string }` (`"empty"` or `"nonempty"`)
  - `type SkipIf struct { ProviderVersion string }` (yaml tag `provider_version`)
  - `func (s *Step) UnmarshalYAML(value *yaml.Node) error` accepting a scalar (`apply`) or a one-key map
  - `func (c Case) SkipReason(providerVersion string) string` — returns `""` when the case must run; `providerVersion == "dev"` never skips

- [ ] **Step 1: Write the failing test**

`conformance/case_test.go`:

```go
func TestLoadMinimalCase(t *testing.T) {
    cases, err := Loader{Dir: "testdata/cases"}.Load()
    if err != nil { t.Fatal(err) }
    if len(cases) != 1 || cases[0].ID != "hcp-autoscaler/create" { t.Fatalf("got %+v", cases) }
    if len(cases[0].Steps) != 3 { t.Fatalf("steps %+v", cases[0].Steps) }
    if cases[0].Steps[0].Verb != "apply" { t.Fatalf("step0 %+v", cases[0].Steps[0]) }
    if cases[0].Steps[1].AssertRequest == nil || cases[0].Steps[1].AssertRequest.Method != "POST" {
        t.Fatalf("step1 %+v", cases[0].Steps[1])
    }
    if got := cases[0].SkipReason("1.0.0"); got == "" { t.Fatal("expected skip for 1.0.0") }
    if got := cases[0].SkipReason("9.9.9"); got != "" { t.Fatalf("unexpected skip %q", got) }
}

func TestLoadRejectsUnknownKey(t *testing.T) {
    // yaml KnownFields(true) must reject a typo'd field
}
```

`conformance/testdata/cases/minimal.yaml`:

```yaml
id: hcp-autoscaler/create
since: "1.7.0"
tier: 1
feature: ROSA-88
requires: [hcp]
fixtures:
  - method: POST
    path: /api/clusters_mgmt/v1/clusters/123/autoscaler
    respond: {status: 201, body: minimal-autoscaler.json}
hcl: |
  resource "rhcs_hcp_cluster_autoscaler" "this" {}
steps:
  - apply
  - assert_request: {method: POST, path: /api/clusters_mgmt/v1/clusters/123/autoscaler, json: {max_nodes_total: 10}}
  - assert_state: {path: "resource.rhcs_hcp_cluster_autoscaler.this.max_nodes_total", equals: 10}
skip_if:
  provider_version: "<1.7.0"
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./conformance/ -run TestLoad -v`
Expected: FAIL — `undefined: Loader`.

- [ ] **Step 3: Implement the case model**

Use `yaml.NewDecoder` with `KnownFields(true)`. Version comparison uses a small local `semverLess(a, b string) (bool, error)` (split on `.`, integer compare, no dependency); an unparsable `skip_if.provider_version` is an error, not a silent pass.

- [ ] **Step 4: Run the tests to verify they pass**

Run: `go test ./conformance/ -run TestLoad -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add conformance/case.go conformance/case_test.go conformance/testdata
git commit -s -m "<TICKET> | feat(conformance): case model and loader"
```

---

### Task 2: Provider source resolution

**Files:**
- Create: `conformance/provider.go`, `conformance/provider_test.go`

**Interfaces:**
- Consumes: nothing from Task 1.
- Produces:
  - `type Kind int` with `Local`, `Registry`
  - `type Source struct { Kind Kind; Version string; LocalDir string }`
  - `func (s Source) RequiredProviders() string` — HCL block for `required_providers`
  - `func (s Source) TerraformRC(dir string) (path string, err error)` — for `KindLocal`, writes `dev_overrides` JSON RC pinning `LocalDir`; returns `""` and nil for `KindRegistry`
  - `func (s Source) Label() string` — `"dev"` for `KindLocal`, the version for `KindRegistry`, for report rows and version gating

- [ ] **Step 1: Write the failing test**

```go
func TestRegistrySourcePinsVersion(t *testing.T) {
    got := Source{Kind: Registry, Version: "1.7.2"}.RequiredProviders()
    // must contain `source = "terraform-redhat/rhcs"` and `version = "1.7.2"`
}

func TestLocalSourceWritesDevOverrides(t *testing.T) {
    dir := t.TempDir()
    src := Source{Kind: Local, LocalDir: "/tmp/plugins/terraform.local/local/rhcs"}
    path, err := src.TerraformRC(dir)
    // file exists, contains `provider_installation` with `dev_overrides`
    // and `terraform.local/local/rhcs`
    // Label() == "local"
}

func TestRegistrySourceHasNoRCFile(t *testing.T) {
    // path == "" and no file created
}
```

- [ ] **Step 2: Run to verify failure** — `go test ./conformance/ -run TestRegistrySource -v` → FAIL.

- [ ] **Step 3: Implement**

Registry version is exact (`= 1.7.2`), never `>=`, so a comparison run cannot silently resolve to a different build.

- [ ] **Step 4: Run to verify pass** — same command → PASS.

- [ ] **Step 5: Commit** — `git commit -s -m "<TICKET> | feat(conformance): provider source resolution"`

---

### Task 3: Terraform runner

**Files:**
- Create: `conformance/tf.go`, `conformance/tf_test.go`
- Create: `conformance/testdata/fake-terraform` (executable shell script recording argv)

**Interfaces:**
- Consumes: `Source` (Task 2).
- Produces:
  - `type Runner struct { Dir, Bin string; Env []string; Source Source }`
  - `func NewRunner(dir string, src Source) (*Runner, error)` — `exec.LookPath("terraform")`; when `dir` is empty it creates one with `os.MkdirTemp` and removes it on `Close()`; sets `IS_TEST=true`
  - `func (r *Runner) Close()`
  - `func (r *Runner) WriteConfig(mainTF, testTF string) error`
  - `func (r *Runner) Init(upgrade bool) (string, error)`
  - `func (r *Runner) Validate() (string, error)`
  - `func (r *Runner) Apply() (string, error)`
  - `func (r *Runner) RefreshOnly() (string, error)`
  - `func (r *Runner) Destroy() (string, error)`
  - `func (r *Runner) Plan() (exit int, out string, err error)` — runs `plan -detailed-exitcode -input=false -no-color`; `err` non-nil only for exit 1; exit 2 returns `err == nil, exit == 2`
  - `func (r *Runner) Show() (map[string]any, error)` — `show -json`
  - `func (r *Runner) Schema() (map[string]any, error)` — `providers schema -json`
  - `type ExitError struct { Code int; Output string }` with `Error() string`

- [ ] **Step 1: Write the failing test**

```go
func TestPlanDistinguishesChurnFromError(t *testing.T) {
    // fake-terraform exits 2 and prints a plan: Plan() => exit 2, err nil
    // fake-terraform exits 1: Plan() => error of type *ExitError with Code 1
}

func TestInitUsesUpgradeFlagOnlyWhenAsked(t *testing.T) { /* argv from fake-terraform log */ }
func TestRunnerEnvCarriesTerraformRCForLocalSource(t *testing.T) { /* TF_CLI_CONFIG_FILE set */ }
func TestShowRejectsNonJSONOutput(t *testing.T) { /* error mentions the first 200 bytes, no panic */ }
```

The fake binary appends `"$@"` to `$FAKE_TF_LOG` and exits with `$FAKE_TF_EXIT`.

- [ ] **Step 2: Run to verify failure** — `go test ./conformance/ -run TestPlan -v` → FAIL.

- [ ] **Step 3: Implement**

Capture stdout/stderr separately; keep both in `ExitError.Output`. Never `Fail`/panic on a non-JSON body.

- [ ] **Step 4: Run to verify pass** — `go test ./conformance/ -run 'TestPlan|TestInit|TestRunner|TestShow' -v` → PASS.

- [ ] **Step 5: Commit** — `git commit -s -m "<TICKET> | feat(conformance): terraform process runner"`

---

### Task 4: Stub OCM server and request recorder

**Files:**
- Create: `conformance/stub.go`, `conformance/stub_test.go`

**Interfaces:**
- Consumes: `Fixture`, `Respond`, `RequestAssert` (Task 1).
- Produces:
  - `type Stub struct { URL, CAFile string; Recorder *Recorder }`
  - `func StartStub(fixtures []Fixture, baseDir string) (*Stub, error)` — `httptest.NewUnstartedServer` + `StartTLS()`; route table keyed by `METHOD path` with `{id}` matching one path segment; unmatched request → `404` with body `{"kind":"Error","code":"CLUSTERS-MGMT-404","reason":"unmatched fixture: <METHOD> <path>"}`
  - `func (s *Stub) Close()`
  - `type Recorder struct{}` with `func (r *Recorder) Requests() []Request`, `func (r *Recorder) Reset()`
  - `type Request struct { Method, Path string; Body []byte }`

**Why not `ocm-sdk-go/testing.MakeTCPTLSServer`:** it calls `gomega.Expect` and `GinkgoWriter`, so it only works inside a Ginkgo suite. The stub is `httptest` + a hand-rolled route table (~60 lines) so the runner can be a plain binary.

- [ ] **Step 1: Write the failing test**

```go
func TestStubServesFixtureAndRecords(t *testing.T) {
    // GET the fixture path => 200 + exact body bytes
    // Recorder().Requests() has one entry with method/path/body
}
func TestStubWildcardMatchesOneSegment(t *testing.T) { /* /clusters/{id}/autoscaler matches 123, not 123/x */ }
func TestStubUnmatchedRequestIsRecordedAnd404(t *testing.T) { /* status 404, body mentions method+path, request recorded */ }
func TestStubBodyFromFileIsResolvedUnderBaseDir(t *testing.T) { /* Respond.Body "f.json" reads baseDir/f.json; inline "{"a":1}" used verbatim */ }
```

- [ ] **Step 2: Run to verify failure** — `go test ./conformance/ -run TestStub -v` → FAIL.

- [ ] **Step 3: Implement**

`CAFile` is written from `server.Certificate()` as PEM in a temp file; it feeds `trusted_cas` in the generated `main.tf`. Fixtures are served repeatedly (a provider may GET the same cluster several times); matching is first-declared-wins.

- [ ] **Step 4: Run to verify pass** — PASS.

- [ ] **Step 5: Commit** — `git commit -s -m "<TICKET> | feat(conformance): stub OCM server with request recorder"`

---

### Task 5: Assertions

**Files:**
- Create: `conformance/assert.go`, `conformance/assert_test.go`

**Interfaces:**
- Consumes: `Request`, `RequestAssert`, `StateAssert`.
- Produces:
  - `func MatchRequest(req Request, want RequestAssert) error` — JSON compare is subset semantics (every key in `want.JSON` must equal the value in the body; extra keys ignored); returns an error naming the first mismatched JSON path
  - `func FindRequests(reqs []Request, want RequestAssert) []Request`
  - `func StateGet(state map[string]any, path string) (any, bool)` — path grammar `resource.<type>.<name>[.<attr>...]` (integers index lists); searches `values.root_module.resources` and `child_modules` recursively
  - `func MatchState(state map[string]any, want StateAssert) error` — honours `Absent`

- [ ] **Step 1: Write the failing test**

```go
func TestMatchRequestIsSubset(t *testing.T) {
    // body {"a":1,"b":{"c":2,"d":3}} versus want {"b":{"c":2}} => nil
    // want {"b":{"c":9}} => error containing "b.c"
}
func TestMatchRequestReportsMissingPath(t *testing.T) { /* error contains the missing path and the actual body */ }
func TestStateGetTraversesChildModules(t *testing.T) { /* finds a resource under child_modules */ }
func TestStateGetIndexesLists(t *testing.T) { /* scale_down.0.enabled */ }
func TestMatchStateAbsent(t *testing.T) { /* key missing + Absent:true => nil; key present + Absent:true => error */ }
```

- [ ] **Step 2: Run to verify failure** → FAIL.

- [ ] **Step 3: Implement** — no reflection; `any` compared with `reflect.DeepEqual` after normalising `float64`/`int` via JSON re-marshal.

- [ ] **Step 4: Run to verify pass** → PASS.

- [ ] **Step 5: Commit** — `git commit -s -m "<TICKET> | feat(conformance): request and state assertions"`

---

### Task 6: Report writers

**Files:**
- Create: `conformance/report.go`, `conformance/report_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces:
  - Verdict constants: `Pass`, `Fail`, `Skip`, `NoBaseline`, `DriftSuspected`, `ProviderChanged` (string values `pass`, `fail`, `skip`, `no-baseline`, `drift-suspected`, `provider-changed`)
  - `type Result struct { CaseID string; Tier int; TierReached int; ProviderVersion, TerraformVersion string; Duration time.Duration; Verdict, SkipReason, Detail string }`
  - `type Report struct { ProviderVersion, TerraformVersion string; Started time.Time; Results []Result }`
  - `type Summary struct { Verified, MappedOnly, Skipped, Failed, NoBaseline int }`
  - `func (r Report) Summary() Summary` — `Verified` = pass with `TierReached >= 3`; `MappedOnly` = pass with `TierReached < 3`
  - `func (r Report) WriteJSON(io.Writer) error`, `func (r Report) WriteJUnit(io.Writer) error`, `func (r Report) WriteMarkdown(io.Writer) error`

- [ ] **Step 1: Write the failing test**

```go
func TestSummarySeparatesVerifiedFromMappedOnly(t *testing.T) {
    // 1 pass@tier1, 1 pass@tier3, 1 skip, 1 no-baseline
    // => Verified:1 MappedOnly:1 Skipped:1 NoBaseline:1 Failed:0
}
func TestMarkdownNeverAggregatesTiersAway(t *testing.T) {
    // output contains "verified" and "mapped-only" counts;
    // must NOT contain a bare "4 passed"
}
func TestJUnitIsParseableAndFailedCasesError(t *testing.T) { /* xml.Unmarshal into a struct; failure => <failure> */ }
func TestJSONRoundTrip(t *testing.T) { /* marshal, unmarshal, deep-equal */ }
```

- [ ] **Step 2: Run to verify failure** → FAIL.

- [ ] **Step 3: Implement** — `encoding/xml` with explicit struct tags; markdown table with one row per case plus the tier line.

- [ ] **Step 4: Run to verify pass** → PASS.

- [ ] **Step 5: Commit** — `git commit -s -m "<TICKET> | feat(conformance): report writers"`

---

### Task 7: Schema dump, normalise, diff (tier 0)

**Files:**
- Create: `conformance/schema.go`, `conformance/schema_test.go`
- Create: `conformance/testdata/schema/base.json`, `conformance/testdata/schema/next.json`

**Interfaces:**
- Consumes: `Runner.Schema()` (Task 3).
- Produces:
  - `func NormalizeSchema(raw map[string]any) NormalizedSchema`
  - `type NormalizedSchema struct { Resources map[string]map[string]Attribute }` — attribute path → `{Type string; Required, Optional, Computed bool; HasDefault bool}`
  - `func DiffSchema(base, next NormalizedSchema) []SchemaChange`
  - `type SchemaChange struct { Resource, Path, Kind string; Before, After Attribute }` with `Kind` in `added|removed|type_changed|required_changed|default_changed|block_to_attribute`
  - `func (c SchemaChange) Breaking() bool` — true for `removed`, `type_changed`, `block_to_attribute`, and `required_changed` when required went false→true. A same-type removal plus addition inside one resource is printed as two changes with `# possible rename` on both, rather than a separate `renamed` kind: the removal already fails the gate.
  - `func WriteSchemaDiff(w io.Writer, changes []SchemaChange) error` — one line per change: `<kind> <resource>.<path> (<before> -> <after>)`, breaking lines prefixed `BREAKING`

Normalisation drops `description`, sorts keys, and flattens nested `block`/`attribute` trees into dotted paths so Terraform-version formatting differences do not show as changes.

- [ ] **Step 1: Write the failing test**

```go
func TestDiffClassifiesAllSixKinds(t *testing.T) {
    // base versus next fixtures contain one instance of each kind
    // map Kind -> count, assert each == 1
}
func TestBreakingTruthTable(t *testing.T) { /* table test over the six kinds, required false->true versus true->false */ }
func TestNormalizeIgnoresDescriptionsAndOrder(t *testing.T) { /* same schema, different description/order => empty diff */ }
```

- [ ] **Step 2: Run to verify failure** → FAIL.

- [ ] **Step 3: Implement** — walk `provider_schemas[<addr>].resource_schemas`; a `block` at a leaf that became an `attribute` (or vice versa) is `block_to_attribute`.

- [ ] **Step 4: Run to verify pass** → PASS.

- [ ] **Step 5: Commit** — `git commit -s -m "<TICKET> | feat(conformance): schema diff for breaking-change detection"`

---

### Task 8: Case execution (tier-1, end to end)

**Files:**
- Create: `conformance/run.go`, `conformance/run_test.go`
- Create: `conformance/runner_test.go` (skipped without a built provider)
- Create: `conformance/cases/hcp-autoscaler/create.yaml`, `conformance/cases/hcp-autoscaler/update-max-nodes.yaml`
- Create: `conformance/fixtures/minimal-autoscaler.json`

**Interfaces:**
- Consumes: `Case`, `Loader`, `Source`, `Runner`, `StartStub`, `MatchRequest`, `MatchState`, `Result`, `Report`.
- Produces:
  - `type Config struct { CasesDir string; Source Source; Tier int; Only string; OutDir string; ProviderVersion string; TerraformBin string }` — `TerraformBin` defaults to `exec.LookPath("terraform")` and is overridden by tests
  - `func Run(cfg Config) (Report, error)` — per case: skip via `Case.SkipReason`; start stub; write `main.tf` + `test.tf`; `init`; then execute `Steps` in order; collect `Result`
  - `func RunCase(cfg Config, c Case) Result`

Step semantics: `apply` → `Apply()` must exit 0; `refresh` → `RefreshOnly()`; `destroy` → `Destroy()`; `assert_request` → `FindRequests(recorder.Requests(), want)` must be non-empty and at least one must pass `MatchRequest`; `assert_state` → `Show()` then `MatchState`; `plan` → `Plan()`; `expect: empty` requires exit 0, `nonempty` requires exit 2.

- [ ] **Step 1: Write the failing test (no terraform needed)**

```go
func TestRunSkipsCaseAboveProviderVersion(t *testing.T) {
    // case since 1.7.0, cfg.ProviderVersion 1.0.0 => Result.Verdict == Skip, SkipReason non-empty,
    // and the stub was never started (assert via an injected stub factory counter)
}
func TestRunFailsOnUnmatchedStep(t *testing.T) {
    // case expecting assert_request for a request that was never seen => Fail, Detail names method+path
}
func TestRunReportsProviderCrashAsFail(t *testing.T) {
    // fake terraform exits 1 with output "panic: runtime error" => Fail, Detail contains the output
}
```

To keep these three tests hermetic, `Run` takes its terraform binary from `Config.TerraformBin`, which defaults to `exec.LookPath("terraform")`. Tests point it at `testdata/fake-terraform`.

- [ ] **Step 2: Run to verify failure** → FAIL.

- [ ] **Step 3: Implement `Run`/`RunCase`**, then write the two real cases as data.

`create.yaml` applies `rhcs_hcp_cluster_autoscaler` with `max_nodes_total = 10`, asserts the POST body and the resulting state. `update-max-nodes.yaml` reuses the POST fixture plus a PATCH fixture and asserts the PATCH body.

- [ ] **Step 4: Run the hermetic tests** — `go test ./conformance/ -run 'TestRun' -v` → PASS.

- [ ] **Step 5: Add the integration test, then run it against a dev build**

```go
func TestRunAgainstDevBuild(t *testing.T) {
    if _, err := exec.LookPath("terraform"); err != nil { t.Skip("terraform not installed") }
    if os.Getenv("RHCS_CONFORMANCE_INTEGRATION") == "" { t.Skip("set RHCS_CONFORMANCE_INTEGRATION=1") }
    // Source{Kind: Local, LocalDir: <plugin dir>} => expect all cases pass
}
```

Run: `make install && RHCS_CONFORMANCE_INTEGRATION=1 go test ./conformance/ -run TestRunAgainstDevBuild -v`
Expected: PASS for both real cases. If the fixture bodies are wrong, the provider receives an unexpected body and the test fails with the diff — that is the point.

- [ ] **Step 6: Commit** — `git commit -s -m "<TICKET> | feat(conformance): tier-1 case execution"`

---

### Task 9: Corpus freeze check

**Files:**
- Create: `conformance/corpus/SHA256SUMS`, `hack/check-conformance-corpus.sh`, `conformance/corpus/waivers.yaml`
- Modify: `Makefile` (new `check-conformance-corpus` target, plus dependency in `pre-push-checks`)
- Create: `conformance/corpus/README.md`

**Interfaces:**
- Produces: `make check-conformance-corpus SHA256SUMS|verify` (two modes: regenerate, verify)

- [ ] **Step 1: Write the failing test**

Shell test in `hack/check-conformance-corpus_test.sh`: copy corpus to a temp dir, flip one byte in an existing entry, run verify → non-zero exit and a message naming the changed file; add a *new* file and re-run verify → still non-zero (new files must be recorded explicitly); with a `waivers.yaml` entry `- path: <file>` + `ticket:` + `reason:` → zero.

- [ ] **Step 2: Run to verify failure** — `./hack/check-conformance-corpus_test.sh` → FAIL (script absent).

- [ ] **Step 3: Implement the script and the Makefile target**

Verify mode: recompute checksums and fail if any *existing* path differs or a path disappeared; new unrecorded paths also fail with "run make check-conformance-corpus SHA256SUMS and commit".

- [ ] **Step 4: Run to verify pass** — `./hack/check-conformance-corpus_test.sh && make check-conformance-corpus && make check-conformance-corpus SHA256SUMS` → PASS.

- [ ] **Step 5: Commit** — `git commit -s -m "<TICKET> | feat(conformance): freeze the compatibility corpus"`

---

### Task 10: CLI

**Files:**
- Create: `conformance/cmd/conformance/main.go`, `conformance/cmd/conformance/main_test.go`

**Interfaces:**
- Consumes: `Run`, `Report`, `WriteSchemaDiff`, `Loader`.
- Produces: subcommands and exit codes.

```
conformance run     --cases DIR --tier N --provider local|registry --version V
                    [--case ID] [--out DIR] [--terraform BIN]
conformance schema  --baseline V --candidate local|V --out DIR
conformance report  --in results.json [--format json|junit|markdown]
conformance baseline --version V --corpus DIR      # writes corpus/<case>/<version>/state.json
```
Exit codes: `0` all pass/skip/no-baseline, `1` any fail, `2` usage error. `--out DIR` writes `results.json`, `results.xml`, `results.md`.

- [ ] **Step 1: Write the failing test**

Table test invoking `main()` in-process (`func runMain(args []string, stdout, stderr io.Writer) int`):
- `run` with a case dir whose only case is skipped → `0`, stdout mentions the skip reason
- `run` with a failing case → `1`
- `report --format markdown` on a fixture `results.json` → contains tier line
- unknown subcommand → `2`

- [ ] **Step 2: Run to verify failure** → FAIL.

- [ ] **Step 3: Implement** — `flag.FlagSet` per subcommand; no third-party CLI library.

- [ ] **Step 4: Run to verify pass** — `go test ./conformance/... -v` → PASS.

- [ ] **Step 5: Commit** — `git commit -s -m "<TICKET> | feat(conformance): CLI"`

---

### Task 11: UBI9 image and make targets

**Files:**
- Create: `build/conformance.Dockerfile`
- Modify: `Makefile` (`conformance`, `conformance-version`, `conformance-baseline`, `conformance-report`)
- Create: `conformance/versions.yaml`

**Interfaces:**
- Produces: `versions.yaml` listing the baseline matrix — latest patch of the last three minors, e.g. `1.6.1`, `1.7.2`, `1.8.0`.

- [ ] **Step 1: Write the failing test (container probe)**

`hack/conformance-image_test.sh`: build the image, then run
`podman run --rm conformance conformance run --tier=1 --cases /opt/conformance/cases --provider registry --version <first from versions.yaml>` and require exit 0 plus the tier line in `results.md`.
Expected now: FAIL (image absent).

- [ ] **Step 2: Write the Dockerfile**

Base on `registry.access.redhat.com/ubi9/go-toolset:1.26.10-1793736700` (same as `build/ci-tf-e2e.Dockerfile`), install terraform `1.15.4` from the HashiCorp RHEL repo, `jq git make`. Build stage: `go build -o /usr/local/bin/conformance ./conformance/cmd/conformance`. Then pre-populate a filesystem mirror at `/opt/tf-mirror` with `terraform providers mirror -platform=linux_amd64 /opt/tf-mirror` for every version in `conformance/versions.yaml`, and set `TF_CLI_CONFIG_FILE` to an RC that pins `filesystem_mirror` there so registry-tier runs need no network at run time. `COPY conformance/ /opt/conformance/`. `ENTRYPOINT ["conformance"]`.

- [ ] **Step 3: Write the make targets**

`conformance`: `go run ./conformance/cmd/conformance run --tier=1 --provider local --out bin/conformance`. `conformance-version VERSION=x.y.z`: `--provider registry --version=$(VERSION)`. `conformance-baseline VERSION=...`: `baseline --version=$(VERSION) --corpus conformance/corpus`. `conformance-report`: `report --in bin/conformance/results.json --format markdown`.

- [ ] **Step 4: Run the probe** — `./hack/conformance-image_test.sh` → PASS. Record the image size in the PR description.

- [ ] **Step 5: Commit** — `git commit -s -m "<TICKET> | feat(conformance): UBI9 image and make targets"`

---

### Task 12: Baselines and the upgrade gate

**Files:**
- Create: `conformance/baseline.go`, `conformance/baseline_test.go`
- Create: `conformance/upgrade.go`, `conformance/upgrade_test.go`
- Modify: `conformance/cmd/conformance/main.go` (`baseline` already declared; add `upgrade`)
- Create: `conformance/corpus/<case>/<version>/state.json` (generated by `make conformance-baseline`)

**Interfaces:**
- Consumes: `Run`, `Runner`, `Source`, `Report`.
- Produces:
  - `func Baseline(cfg Config, version string) error` — applies each case with the pinned version, copies `terraform.tfstate` to `corpus/<case>/<version>/state.json`
  - `func Upgrade(cfg Config, fromVersion string) []Result` — per corpus case: copy the committed state into a work dir, pin `cfg.Source`, `Init(true)`, `Validate()`, `RefreshOnly()`, `Plan()`; verdict `Pass` on exit 0, `Fail` on 1, `DriftSuspected`/`ProviderChanged` on 2 decided by whether the outbound request set changed between the two runs, and `VolatilePaths` filtering applied so computed churn inside a live refresh is reported but does not fail the gate
  - `conformance upgrade --from VERSION [--out DIR]` CLI subcommand

- [ ] **Step 1: Write the failing test**

```go
func TestUpgradeTreatsChurnAsFailure(t *testing.T) {
    // fake terraform: validate 0, refresh 0, plan 2 => verdict != Pass
    // and Detail contains the plan output
}
func TestUpgradeIsDriftSuspectedWhenRequestsUnchanged(t *testing.T) { /* recorder sets equal => DriftSuspected */ }
func TestUpgradeIsProviderChangedWhenRequestsDiffer(t *testing.T) { /* PATCH added => ProviderChanged */ }
func TestCaseWithoutBaselineIsNoBaselineNotPass(t *testing.T) { /* => Verdict == NoBaseline */ }
```

- [ ] **Step 2: Run to verify failure** → FAIL.

- [ ] **Step 3: Implement.**

- [ ] **Step 4: Run to verify pass** — `go test ./conformance/ -run 'TestUpgrade|TestCaseWithoutBaseline' -v` → PASS.

- [ ] **Step 5: Generate the first baselines and commit them**

Run: `make conformance-baseline VERSION=<last released>` for each version in `versions.yaml`, then `make check-conformance-corpus SHA256SUMS` and commit the states + updated checksums.

- [ ] **Step 6: Commit** — `git commit -s -m "<TICKET> | feat(conformance): baselines and upgrade gate"`

---

### Task 13: Cassettes (tier 2)

**Files:**
- Create: `conformance/cassette.go`, `conformance/cassette_test.go`
- Modify: `conformance/stub.go` (response source interface), `conformance/cmd/conformance/main.go` (`record`)

**Interfaces:**
- Produces:
  - `type ResponseSource interface { Respond(method, path string, body []byte) (Respond, bool) }` — `StartStub` keeps its fixture behaviour; `StartCassette` implements the same interface
  - `func RecordCassette(cfg Config, c Case, outPath string) error` — reverse proxy to a real OCM URL, writing redacted `Request`+`Respond` pairs as JSON lines, header line `{"recorded":"<RFC3339>","ocm":"<url>"}`
  - `func StartCassette(path string) (*Stub, error)` — replays in order; `--cluster-id` at record time is rewritten to `123` in request paths and JSON string values on write, so a committed state recorded under `123` refreshes through the cassette
  - `func CassetteAge(path string) (time.Duration, error)`
  - `conformance record --case ID --out PATH` and `--tier=2`
- Redaction: `Authorization`, `RefreshToken`, `Cookie`, any header matching `(?i)^(authorization|cookie|set-cookie)$`; JSON keys `token`, `refresh_token`, `access_token`, `client_secret`.

- [ ] **Step 1: Write the failing test**

```go
func TestReplayServesRecordedSequence(t *testing.T) { /* two GETs same path => two distinct bodies, in order */ }
func TestRedactionRemovesAuthHeaders(t *testing.T) { /* recorded file contains no "Bearer", no token value */ }
func TestRecordRewritesClusterID(t *testing.T) { /* recorded against real id XYZ, written file has 123 in path and body */ }
func TestStepSkipIfGatesOneAssertion(t *testing.T) { /* step skip_if >=1.8.0 with providerVersion 1.7.2 => step skipped, case still runs */ }
func TestStaleCassetteIsAnError(t *testing.T) { /* recorded 40 days ago, maxAge 30 => StartCassette returns error naming the record command */ }
```

- [ ] **Step 2: Run to verify failure** → FAIL.

- [ ] **Step 3: Implement** — `net/http/httputil.ReverseProxy` is not needed; a plain `http.Client` in the recorder path is enough.

- [ ] **Step 4: Run to verify pass** → PASS.

- [ ] **Step 5: Commit** — `git commit -s -m "<TICKET> | feat(conformance): cassette record and replay"`

---

### Task 14: Live OCM tier (3) and live-cluster tier (4)

**Files:**
- Create: `conformance/live.go`, `conformance/live_test.go`
- Modify: `conformance/cmd/conformance/main.go` (`--ocm-url`, `--ocm-token`, `--cluster-id`)
- Create: `developer-docs/conformance.md`

**Interfaces:**
- Produces:
  - Extra `Config` fields used by tiers 3 and 4: `OCMURL`, `OCMToken`, `ClusterID`, each falling back to `OCM_URL`, `OCM_TOKEN`, `RHCS_CLUSTER_ID`
  - `func RunLive(cfg Config) (Report, error)` — `apply -refresh-only` with the pinned provider against the real `url`/`token` from flags or `OCM_*` env; a real cluster ID from `RHCS_CLUSTER_ID` (never `123`); work dirs under `bin/conformance/live/` and never committed
  - `func RunCluster(cfg Config) (Report, error)` — tier 4: real apply/destroy, reusing `tests/ci/profiles/*.yml` via the existing harness (import `tests/utils/profilehandler`); any resource left behind is a `Fail` with the resource address. Tier 4 is also the only place cassettes are recorded: `conformance record --case ID` runs one case at tier 4 with the recorder attached, because recording a CRUD case has real side effects that need the profile cluster's teardown.
  - `func VolatilePaths(planJSON map[string]any, driftPaths []string) []string` — plan changes outside `drift_paths`, reported as `volatile` and never as drift
- Tier 4 does not re-implement the e2e suite: it selects existing `tests/e2e` specs by label and records their outcome into the same `Report`.

- [ ] **Step 1: Write the failing test (hermetic)**

```go
func TestRunLiveRefusesSyntheticClusterID(t *testing.T) { /* ClusterID "123" => error naming RHCS_CLUSTER_ID */ }
func TestVolatileChurnIsNotDrift(t *testing.T) { /* plan changes only computed fields outside drift_paths => verdict pass, detail lists them as volatile */ }
func TestDevBuildIsNeverSkippedBySince(t *testing.T) { /* Source.Kind Local => Label "dev"; case since 99.0.0 still runs */ }
func TestRunLiveUsesEnvToken(t *testing.T) { /* given OCM_TOKEN, generated main.tf contains it and there is no log line containing it */ }
func TestRunClusterFailsOnLeftoverResource(t *testing.T) { /* fake state with a resource after destroy => Fail with the address */ }
```

- [ ] **Step 2: Run to verify failure** → FAIL.

- [ ] **Step 3: Implement.**

- [ ] **Step 4: Run to verify pass** → PASS.

- [ ] **Step 5: Write `developer-docs/conformance.md`** — the tier table, the case format, the make targets, how to add a case, how to record a cassette, how to compose the `/verified` comment (T1 mapping + T3/T4 acceptance), and the current baseline matrix. Link it from `developer-docs/testing.md` and from the Design section of `AGENTS.md`.

- [ ] **Step 6: Commit** — `git commit -s -m "<TICKET> | feat(conformance): live OCM and live cluster tiers"`

---

## Out of scope for this plan

- Prow/Konflux periodic job wiring in `openshift/release` and `.tekton/` (separate PR, needs cross-repo review). The image and CLI from Task 11 are the interfaces it consumes.
- Porting the remaining ROSA-88 cases (26 subsystem, 6 e2e) into `conformance/cases/`. Two real cases prove the factory; the rest is data work tracked on the ticket.
- Removing or rewriting the existing Ginkgo subsystem suite.
