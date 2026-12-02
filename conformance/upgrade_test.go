// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"path/filepath"
	"strings"
	"testing"
)

func upgradeFixture(t *testing.T, requestsJSON string) Config {
	t.Helper()
	cases := t.TempDir()
	writeFile(t, filepath.Join(cases, "case.yaml"), `id: gated
tier: 1
hcl: |
  resource "rhcs_hcp_cluster_autoscaler" "this" { cluster = "123" }
steps:
  - apply
`)
	corpus := t.TempDir()
	writeFile(t, filepath.Join(corpus, "gated", "1.6.9", "state.json"), `{"values":{"root_module":{"resources":[]}}}`)
	writeFile(t, filepath.Join(corpus, "gated", "1.6.9", "requests.json"), requestsJSON)
	bin, _ := scriptedRunner(t)
	return Config{
		CasesDir:        cases,
		CorpusDir:       corpus,
		Source:          Source{Kind: Registry, Version: "1.7.14"},
		Tier:            1,
		ProviderVersion: "1.7.14",
		TerraformBin:    bin,
	}
}

func TestUpgradeTreatsChurnAsFailure(t *testing.T) {
	cfg := upgradeFixture(t, `{"requests":[]}`)
	t.Setenv("FAKE_TF_PLAN_EXIT", "2")
	t.Setenv("FAKE_TF_STDOUT", logWith(t, "Plan: 1 to add, 0 to change, 0 to destroy."))

	results := Upgrade(cfg, "1.6.9")
	if len(results) != 1 {
		t.Fatalf("results %+v", results)
	}
	got := results[0]
	if got.Verdict == Pass {
		t.Fatalf("churn must not pass: %+v", got)
	}
	if !strings.Contains(got.Detail, "1 to add") {
		t.Fatalf("plan output lost: %q", got.Detail)
	}
}

func TestUpgradeIsDriftSuspectedWhenRequestsUnchanged(t *testing.T) {
	cfg := upgradeFixture(t, `{"requests":[]}`)
	t.Setenv("FAKE_TF_PLAN_EXIT", "2")
	t.Setenv("FAKE_TF_STDOUT", logWith(t, "Plan: 1 to change."))

	got := Upgrade(cfg, "1.6.9")[0]
	if got.Verdict != DriftSuspected {
		t.Fatalf("want drift-suspected, got %+v", got)
	}
}

func TestUpgradeIsProviderChangedWhenRequestsDiffer(t *testing.T) {
	cfg := upgradeFixture(t, `{"requests":[{"method":"PATCH","path":"/api/clusters_mgmt/v1/clusters/123/autoscaler","body":"eyJ4IjoxfQ=="}]}`)
	t.Setenv("FAKE_TF_PLAN_EXIT", "2")
	t.Setenv("FAKE_TF_STDOUT", logWith(t, "Plan: 1 to change."))

	got := Upgrade(cfg, "1.6.9")[0]
	if got.Verdict != ProviderChanged {
		t.Fatalf("want provider-changed, got %+v", got)
	}
}

func TestUpgradePassesOnEmptyPlan(t *testing.T) {
	cfg := upgradeFixture(t, `{"requests":[]}`)
	t.Setenv("FAKE_TF_PLAN_EXIT", "0")

	if got := Upgrade(cfg, "1.6.9")[0]; got.Verdict != Pass {
		t.Fatalf("want pass, got %+v", got)
	}
}

func TestCaseWithoutBaselineIsNoBaselineNotPass(t *testing.T) {
	cfg := upgradeFixture(t, `{"requests":[]}`)
	cases := t.TempDir()
	writeFile(t, filepath.Join(cases, "other.yaml"), "id: other\ntier: 1\nhcl: |\n  resource \"x\" \"y\" {}\nsteps:\n  - apply\n")
	cfg.CasesDir = cases

	got := Upgrade(cfg, "1.6.9")[0]
	if got.Verdict != NoBaseline {
		t.Fatalf("want no-baseline, got %+v", got)
	}
}

func TestVolatilePathsFiltersComputedChurn(t *testing.T) {
	plan := map[string]any{
		"resource_changes": []any{
			map[string]any{
				"address": "rhcs_hcp_cluster_autoscaler.this",
				"change": map[string]any{
					"after":  map[string]any{"max_node_provision_time": "1h", "state": "ready"},
					"before": map[string]any{"max_node_provision_time": "1h", "state": "installing"},
				},
			},
		},
	}
	volatile, drift := ClassifyPlan(plan, []string{"resource.rhcs_hcp_cluster_autoscaler.this.max_node_provision_time"})
	if len(drift) != 0 {
		t.Fatalf("configured attribute did not change, drift: %v", drift)
	}
	if len(volatile) != 1 || !strings.Contains(volatile[0], "state") {
		t.Fatalf("volatile churn not reported: %v", volatile)
	}
}

func logWith(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdout")
	writeFile(t, path, content)
	return path
}
