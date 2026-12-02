// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"testing"
)

func TestLoadMinimalCase(t *testing.T) {
	cases, err := Loader{Dir: "testdata/cases"}.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 1 || cases[0].ID != "hcp-autoscaler/create" {
		t.Fatalf("got %+v", cases)
	}
	if len(cases[0].Steps) != 3 {
		t.Fatalf("steps %+v", cases[0].Steps)
	}
	if cases[0].Steps[0].Verb != "apply" {
		t.Fatalf("step0 %+v", cases[0].Steps[0])
	}
	if cases[0].Steps[1].AssertRequest == nil || cases[0].Steps[1].AssertRequest.Method != "POST" {
		t.Fatalf("step1 %+v", cases[0].Steps[1])
	}
	if got := cases[0].SkipReason("1.0.0"); got == "" {
		t.Fatal("expected skip for 1.0.0")
	}
	if got := cases[0].SkipReason("9.9.9"); got != "" {
		t.Fatalf("unexpected skip %q", got)
	}
	if got := cases[0].SkipReason("dev"); got != "" {
		t.Fatalf("dev must never be skipped, got %q", got)
	}
}

func TestLoadRejectsUnknownKey(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir+"/bad.yaml", "id: x\ntierr: 1\nhcl: |\n  resource \"a\" \"b\" {}\n")
	if _, err := (Loader{Dir: dir}).Load(); err == nil {
		t.Fatal("expected error for unknown key")
	}
}

func TestLoadRejectsUnparsableVersionGate(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir+"/bad.yaml", "id: x\ntier: 1\nhcl: |\n  resource \"a\" \"b\" {}\nskip_if:\n  provider_version: \"~1.7\"\n")
	if _, err := (Loader{Dir: dir}).Load(); err == nil {
		t.Fatal("expected error for unparsable version gate")
	}
}

func TestEffectiveDriftPathsDefaultsToStateAsserts(t *testing.T) {
	c := Case{Steps: []Step{
		{AssertState: &StateAssert{Path: "resource.rhcs_x.y.max_nodes_total"}},
		{Verb: "apply"},
	}}
	got := c.EffectiveDriftPaths()
	if len(got) != 1 || got[0] != "resource.rhcs_x.y.max_nodes_total" {
		t.Fatalf("got %v", got)
	}
	c.DriftPaths = []string{"max_nodes_total"}
	if got := c.EffectiveDriftPaths(); len(got) != 1 || got[0] != "max_nodes_total" {
		t.Fatalf("explicit drift paths ignored: %v", got)
	}
}
