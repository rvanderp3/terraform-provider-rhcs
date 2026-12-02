// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"path/filepath"
	"strings"
	"testing"
)

func upgradeFixture(t *testing.T, requestsJSON string) Config {
	return upgradeFixtureWithRefresh(t, requestsJSON, `{"requests":[]}`)
}

func upgradeFixtureWithRefresh(t *testing.T, requestsJSON, refreshJSON string) Config {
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
	writeFile(t, filepath.Join(corpus, "gated", "1.6.9", "refresh_requests.json"), refreshJSON)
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
	cfg := upgradeFixtureWithRefresh(t,
		`{"requests":[{"method":"PATCH","path":"/api/clusters_mgmt/v1/clusters/123/autoscaler","body":"eyJ4IjoxfQ=="}]}`,
		`{"requests":[{"method":"GET","path":"/api/clusters_mgmt/v1/clusters/123","body":"b3RoZXI="}]}`)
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

func TestUpgradeIgnoresApplyOnlyRequestsWhenAttributing(t *testing.T) {
	// The apply log has a PATCH the upgrade can never replay; only the refresh
	// log may decide the attribution.
	cfg := upgradeFixtureWithRefresh(t,
		`{"requests":[{"method":"PATCH","path":"/api/clusters_mgmt/v1/clusters/123/autoscaler","body":"eyJ4IjoxfQ=="}]}`,
		`{"requests":[]}`)
	t.Setenv("FAKE_TF_PLAN_EXIT", "2")
	t.Setenv("FAKE_TF_STDOUT", logWith(t, "Plan: 1 to change."))

	if got := Upgrade(cfg, "1.6.9")[0]; got.Verdict != DriftSuspected {
		t.Fatalf("apply-only requests must not blame the provider, got %+v", got)
	}
}

func TestDriftPathMatchesExactSegmentsOnly(t *testing.T) {
	volatile, drift := ClassifyPlan(map[string]any{
		"resource_changes": []any{
			map[string]any{
				"address": "rhcs_hcp_cluster_autoscaler.this",
				"change": map[string]any{
					"before": map[string]any{"time": "a"},
					"after":  map[string]any{"time": "b"},
				},
			},
		},
	}, []string{"resource.rhcs_hcp_cluster_autoscaler.this.max_node_provision_time"})
	if len(drift) != 0 {
		t.Fatalf("substring match counted volatile churn as drift: %v", drift)
	}
	if len(volatile) != 1 {
		t.Fatalf("volatile churn not reported: %v", volatile)
	}
}

func TestUnimportedResourcesAreNamed(t *testing.T) {
	plan := map[string]any{
		"resource_changes": []any{
			map[string]any{
				"address": "rhcs_hcp_cluster_autoscaler.this",
				"change":  map[string]any{"before": nil, "after": map[string]any{"a": 1}},
			},
			map[string]any{
				"address": "rhcs_hcp_machine_pool.p",
				"change":  map[string]any{"before": map[string]any{"a": 1}, "after": map[string]any{"a": 2}},
			},
		},
	}
	got := UnimportedResources(plan)
	if len(got) != 1 || got[0] != "rhcs_hcp_cluster_autoscaler.this" {
		t.Fatalf("got %v", got)
	}
}
