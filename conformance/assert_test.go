// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"strings"
	"testing"
)

func TestMatchRequestIsSubset(t *testing.T) {
	req := Request{Method: "PATCH", Path: "/api/x", Body: []byte(`{"a":1,"b":{"c":2,"d":3}}`)}
	if err := MatchRequest(req, RequestAssert{Method: "PATCH", JSON: map[string]any{"b": map[string]any{"c": 2}}}); err != nil {
		t.Fatalf("subset must match: %v", err)
	}
	err := MatchRequest(req, RequestAssert{Method: "PATCH", JSON: map[string]any{"b": map[string]any{"c": 9}}})
	if err == nil || !strings.Contains(err.Error(), "b.c") {
		t.Fatalf("mismatch must name the JSON path, got %v", err)
	}
}

func TestMatchRequestReportsMissingPath(t *testing.T) {
	req := Request{Method: "PATCH", Path: "/api/x", Body: []byte(`{"a":1}`)}
	err := MatchRequest(req, RequestAssert{Method: "PATCH", JSON: map[string]any{"missing": 1}})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "missing") || !strings.Contains(err.Error(), `"a":1`) {
		t.Fatalf("error must name the path and the actual body, got %v", err)
	}
}

func TestMatchRequestRejectsNonJSONBody(t *testing.T) {
	req := Request{Method: "POST", Path: "/api/x", Body: []byte("not json")}
	if err := MatchRequest(req, RequestAssert{Method: "POST", JSON: map[string]any{"a": 1}}); err == nil {
		t.Fatal("expected error for non-JSON body")
	}
}

func TestFindRequestsFiltersByMethodAndPath(t *testing.T) {
	reqs := []Request{
		{Method: "GET", Path: "/a", Body: []byte(`{}`)},
		{Method: "PATCH", Path: "/a", Body: []byte(`{"x":1}`)},
	}
	got := FindRequests(reqs, RequestAssert{Method: "PATCH", Path: "/a"})
	if len(got) != 1 || got[0].Method != "PATCH" {
		t.Fatalf("got %+v", got)
	}
	if got := FindRequests(reqs, RequestAssert{Method: "DELETE", Path: "/a"}); len(got) != 0 {
		t.Fatalf("expected no match, got %+v", got)
	}
}

func stateFixture() map[string]any {
	return map[string]any{
		"values": map[string]any{
			"root_module": map[string]any{
				"resources": []any{
					map[string]any{
						"type": "rhcs_hcp_cluster_autoscaler",
						"name": "this",
						"values": map[string]any{
							"max_nodes_total": float64(10),
							"scale_down": []any{
								map[string]any{"enabled": true},
							},
						},
					},
				},
				"child_modules": []any{
					map[string]any{
						"address": "module.pool",
						"resources": []any{
							map[string]any{
								"type":   "rhcs_hcp_machine_pool",
								"name":   "p",
								"values": map[string]any{"replicas": float64(2)},
							},
						},
					},
				},
			},
		},
	}
}

func TestStateGetTraversesChildModules(t *testing.T) {
	got, ok := StateGet(stateFixture(), "resource.rhcs_hcp_machine_pool.p.replicas")
	if !ok || got != float64(2) {
		t.Fatalf("got %v ok=%v", got, ok)
	}
}

func TestStateGetIndexesLists(t *testing.T) {
	got, ok := StateGet(stateFixture(), "resource.rhcs_hcp_cluster_autoscaler.this.scale_down.0.enabled")
	if !ok || got != true {
		t.Fatalf("got %v ok=%v", got, ok)
	}
}

func TestStateGetRejectsMalformedPath(t *testing.T) {
	for _, p := range []string{"", "resource", "resource.only_type", "values.root"} {
		if _, ok := StateGet(stateFixture(), p); ok {
			t.Fatalf("expected no value for %q", p)
		}
	}
}

func TestMatchStateEqualsAndAbsent(t *testing.T) {
	state := stateFixture()
	if err := MatchState(state, StateAssert{Path: "resource.rhcs_hcp_cluster_autoscaler.this.max_nodes_total", Equals: 10}); err != nil {
		t.Fatalf("equals must accept int against float64: %v", err)
	}
	if err := MatchState(state, StateAssert{Path: "resource.rhcs_hcp_cluster_autoscaler.this.max_node_provision_time", Absent: true}); err != nil {
		t.Fatalf("absent must pass for a missing key: %v", err)
	}
	if err := MatchState(state, StateAssert{Path: "resource.rhcs_hcp_cluster_autoscaler.this.max_nodes_total", Absent: true}); err == nil {
		t.Fatal("absent must fail for a present key")
	}
	if err := MatchState(state, StateAssert{Path: "resource.rhcs_hcp_cluster_autoscaler.this.max_nodes_total", Equals: 11}); err == nil {
		t.Fatal("equals must fail for a different value")
	}
}
