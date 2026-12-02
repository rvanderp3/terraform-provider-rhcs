// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func scriptedRunner(t *testing.T) (bin, log string) {
	t.Helper()
	bin, err := filepath.Abs("testdata/fake-tf-scripted")
	if err != nil {
		t.Fatal(err)
	}
	log = t.TempDir() + "/fake.log"
	t.Setenv("FAKE_TF_LOG", log)
	return bin, log
}

func writeCase(t *testing.T, dir, body string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "case.yaml"), body)
}

func TestRunSkipsCaseAboveProviderVersion(t *testing.T) {
	bin, log := scriptedRunner(t)
	dir := t.TempDir()
	writeCase(t, dir, `id: skipme
since: "1.7.0"
tier: 1
fixtures:
  - method: GET
    path: /api/x
    respond: {status: 200, body: missing-file.json}
hcl: |
  resource "rhcs_hcp_cluster_autoscaler" "this" { cluster = "123" }
steps:
  - apply
`)
	cfg := Config{
		CasesDir:        dir,
		Source:          Source{Kind: Registry, Version: "1.0.0"},
		Tier:            1,
		ProviderVersion: "1.0.0",
		TerraformBin:    bin,
	}
	report, err := Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Results) != 1 {
		t.Fatalf("results %+v", report.Results)
	}
	if got := report.Results[0]; got.Verdict != Skip || !strings.Contains(got.SkipReason, "1.7.0") {
		t.Fatalf("expected skip with reason, got %+v", got)
	}
	// A skip never starts the stub, so the broken fixture body cannot surface.
	if _, err := os.Stat(log); err == nil {
		t.Fatal("terraform must not run for a skipped case")
	}
}

func TestRunFailsOnUnmatchedStep(t *testing.T) {
	bin, _ := scriptedRunner(t)
	dir := t.TempDir()
	writeCase(t, dir, `id: unmatched
tier: 1
hcl: |
  resource "rhcs_hcp_cluster_autoscaler" "this" { cluster = "123" }
steps:
  - apply
  - assert_request: {method: DELETE, path: /api/clusters_mgmt/v1/clusters/123/autoscaler}
`)
	cfg := Config{
		CasesDir:        dir,
		Source:          Source{Kind: Registry, Version: "1.7.2"},
		Tier:            1,
		ProviderVersion: "1.7.2",
		TerraformBin:    bin,
	}
	report, err := Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	got := report.Results[0]
	if got.Verdict != Fail {
		t.Fatalf("expected fail, got %+v", got)
	}
	if !strings.Contains(got.Detail, "DELETE") || !strings.Contains(got.Detail, "/api/clusters_mgmt/v1/clusters/123/autoscaler") {
		t.Fatalf("detail must name the unmatched request, got %q", got.Detail)
	}
}

func TestRunReportsProviderCrashAsFail(t *testing.T) {
	bin, _ := scriptedRunner(t)
	out := filepath.Join(t.TempDir(), "crash.log")
	writeFile(t, out, "panic: runtime error: invalid memory address")
	t.Setenv("FAKE_TF_APPLY_EXIT", "1")
	t.Setenv("FAKE_TF_STDOUT", out)

	dir := t.TempDir()
	writeCase(t, dir, `id: crash
tier: 1
hcl: |
  resource "rhcs_hcp_cluster_autoscaler" "this" { cluster = "123" }
steps:
  - apply
`)
	report, err := Run(Config{
		CasesDir:        dir,
		Source:          Source{Kind: Registry, Version: "1.7.2"},
		Tier:            1,
		ProviderVersion: "1.7.2",
		TerraformBin:    bin,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := report.Results[0]
	if got.Verdict != Fail {
		t.Fatalf("expected fail, got %+v", got)
	}
	if !strings.Contains(got.Detail, "panic: runtime error") {
		t.Fatalf("crash output must be kept, got %q", got.Detail)
	}
}

func TestRunSkipsStepButKeepsCase(t *testing.T) {
	bin, _ := scriptedRunner(t)
	dir := t.TempDir()
	writeCase(t, dir, `id: step-gate
tier: 1
hcl: |
  resource "rhcs_hcp_cluster_autoscaler" "this" { cluster = "123" }
steps:
  - apply
  - assert_request: {method: PATCH, path: /api/nope}
    skip_if: {provider_version: "<1.8.0"}
`)
	report, err := Run(Config{
		CasesDir:        dir,
		Source:          Source{Kind: Registry, Version: "1.7.2"},
		Tier:            1,
		ProviderVersion: "1.7.2",
		TerraformBin:    bin,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := report.Results[0]; got.Verdict != Pass {
		t.Fatalf("gated step must not fail the case: %+v", got)
	}
}

func TestRunOnlySelectsOneCase(t *testing.T) {
	bin, _ := scriptedRunner(t)
	dir := t.TempDir()
	writeCase(t, dir, "id: a\ntier: 1\nhcl: |\n  resource \"x\" \"y\" {}\nsteps:\n  - apply\n")
	writeFile(t, filepath.Join(dir, "b.yaml"), "id: b\ntier: 1\nhcl: |\n  resource \"x\" \"y\" {}\nsteps:\n  - apply\n")
	report, err := Run(Config{
		CasesDir:        dir,
		Source:          Source{Kind: Registry, Version: "1.7.2"},
		Tier:            1,
		Only:            "b",
		ProviderVersion: "1.7.2",
		TerraformBin:    bin,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Results) != 1 || report.Results[0].CaseID != "b" {
		t.Fatalf("only filter ignored: %+v", report.Results)
	}
}

func TestTier2WithoutCassetteFailsLoudly(t *testing.T) {
	bin, _ := scriptedRunner(t)
	dir := t.TempDir()
	writeCase(t, dir, "id: cassetteless\ntier: 1\nhcl: |\n  resource \"x\" \"y\" {}\nsteps:\n  - apply\n")
	report, err := Run(Config{
		CasesDir:        dir,
		CassetteDir:     t.TempDir(),
		Source:          Source{Kind: Registry, Version: "1.7.2"},
		Tier:            2,
		ProviderVersion: "1.7.2",
		TerraformBin:    bin,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := report.Results[0]
	if got.Verdict != Fail {
		t.Fatalf("tier 2 without a cassette must fail, got %+v", got)
	}
	if !strings.Contains(got.Detail, "record") {
		t.Fatalf("detail must name the remedy, got %q", got.Detail)
	}
}

func TestSkippedCaseDoesNotSpawnTerraform(t *testing.T) {
	bin, log := scriptedRunner(t)
	dir := t.TempDir()
	writeCase(t, dir, "id: skipme\nsince: \"9.9.9\"\ntier: 1\nhcl: |\n  resource \"x\" \"y\" {}\nsteps:\n  - apply\n")
	if _, err := Run(Config{
		CasesDir:        dir,
		Source:          Source{Kind: Registry, Version: "1.7.2"},
		Tier:            1,
		ProviderVersion: "1.7.2",
		TerraformBin:    bin,
	}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(log); err == nil && strings.Contains(string(data), "version") {
		t.Fatalf("skipped case spawned terraform:\n%s", data)
	}
}

func TestTier2StaleCassetteFailsLoudly(t *testing.T) {
	bin, _ := scriptedRunner(t)
	dir := t.TempDir()
	writeCase(t, dir, "id: stale\ntier: 1\nhcl: |\n  resource \"x\" \"y\" {}\nsteps:\n  - apply\n")
	cassettes := t.TempDir()
	writeFile(t, filepath.Join(cassettes, "stale.jsonl"),
		`{"recorded":"2020-01-01T00:00:00Z","ocm":"https://api.openshift.com"}`+"\n")
	report, err := Run(Config{
		CasesDir:        dir,
		CassetteDir:     cassettes,
		CassetteMaxAge:  30 * 24 * time.Hour,
		Source:          Source{Kind: Registry, Version: "1.7.2"},
		Tier:            2,
		ProviderVersion: "1.7.2",
		TerraformBin:    bin,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := report.Results[0]
	if got.Verdict != Fail || !strings.Contains(got.Detail, "re-record") {
		t.Fatalf("stale cassette must fail loudly, got %+v", got)
	}
}
