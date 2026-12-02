// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunLiveRefusesSyntheticClusterID(t *testing.T) {
	_, err := RunLive(Config{
		CasesDir:  t.TempDir(),
		OCMURL:    "https://api.openshift.com",
		OCMToken:  "token",
		ClusterID: "123",
	})
	if err == nil || !strings.Contains(err.Error(), "RHCS_CLUSTER_ID") {
		t.Fatalf("expected refusal naming RHCS_CLUSTER_ID, got %v", err)
	}
}

func TestRunLiveRequiresCredentials(t *testing.T) {
	_, err := RunLive(Config{CasesDir: t.TempDir(), ClusterID: "real-cluster"})
	if err == nil || !strings.Contains(err.Error(), "--ocm-token") {
		t.Fatalf("expected credentials error, got %v", err)
	}
}

func TestVolatileChurnIsNotDrift(t *testing.T) {
	volatile, drift := ClassifyPlan(map[string]any{
		"resource_changes": []any{
			map[string]any{
				"address": "rhcs_hcp_cluster_autoscaler.this",
				"change": map[string]any{
					"before": map[string]any{"state": "installing", "max_pod_grace_period": 1},
					"after":  map[string]any{"state": "ready", "max_pod_grace_period": 1},
				},
			},
		},
	}, []string{"resource.rhcs_hcp_cluster_autoscaler.this.max_pod_grace_period"})
	if len(drift) != 0 {
		t.Fatalf("computed churn counted as drift: %v", drift)
	}
	if len(volatile) != 1 || !strings.HasSuffix(volatile[0], ".state") {
		t.Fatalf("volatile churn not reported: %v", volatile)
	}
}

func TestVolatilePathsReportsOnlyUnconfiguredChanges(t *testing.T) {
	got := VolatilePaths(map[string]any{
		"resource_changes": []any{
			map[string]any{
				"address": "rhcs_hcp_cluster_autoscaler.this",
				"change": map[string]any{
					"before": map[string]any{"state": "installing"},
					"after":  map[string]any{"state": "ready"},
				},
			},
		},
	}, nil)
	if len(got) != 1 {
		t.Fatalf("want one volatile path, got %v", got)
	}
}

func TestDevBuildIsNeverSkippedBySince(t *testing.T) {
	c := Case{Since: "99.0.0", SkipIf: SkipIf{ProviderVersion: "<99.0.0"}}
	if reason := c.SkipReason("dev"); reason != "" {
		t.Fatalf("dev build was skipped: %q", reason)
	}
	if reason := c.SkipReason("1.7.14"); reason == "" {
		t.Fatal("a real version older than since must be skipped")
	}
}

func TestRunClusterSelectsExistingSpecsByLabel(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "ginkgo")
	writeFile(t, bin, "#!/bin/sh\necho \"args: $*\" >> \"$FAKE_GINKGO_LOG\"\nexit ${FAKE_GINKGO_EXIT:-0}\n")
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "ginkgo.log")
	t.Setenv("FAKE_GINKGO_LOG", log)

	report, err := RunCluster(Config{
		GinkgoBin:   bin,
		E2EDir:      "tests/e2e",
		LabelFilter: "day2 && critical",
		Source:      Source{Kind: Local},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Results) != 1 || report.Results[0].Verdict != Pass {
		t.Fatalf("results %+v", report.Results)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "--label-filter=day2 && critical") {
		t.Fatalf("label filter not passed: %s", data)
	}
}
