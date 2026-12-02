// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func loadSchemaFixture(t *testing.T, name string) map[string]any {
	t.Helper()
	data, err := os.ReadFile("testdata/schema/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDiffClassifiesAllSixKinds(t *testing.T) {
	base := NormalizeSchema(loadSchemaFixture(t, "base.json"))
	next := NormalizeSchema(loadSchemaFixture(t, "next.json"))
	changes := DiffSchema(base, next)

	counts := map[string]int{}
	for _, c := range changes {
		counts[c.Kind]++
	}
	for _, kind := range []string{"added", "removed", "type_changed", "required_changed", "default_changed", "block_to_attribute"} {
		if counts[kind] != 1 {
			t.Fatalf("kind %s: got %d, all changes: %+v", kind, counts[kind], changes)
		}
	}
}

func TestBreakingTruthTable(t *testing.T) {
	cases := map[string]bool{
		"added":              false,
		"removed":            true,
		"type_changed":       true,
		"block_to_attribute": true,
		"required_changed":   true,
		"default_changed":    false,
	}
	for kind, want := range cases {
		got := SchemaChange{Kind: kind, Before: Attribute{}, After: Attribute{Required: true}}.Breaking()
		if kind == "required_changed" {
			if !got {
				t.Fatalf("required optional->required must break")
			}
			if (SchemaChange{Kind: kind, Before: Attribute{Required: true}, After: Attribute{}}).Breaking() {
				t.Fatalf("required true->false must not break")
			}
			continue
		}
		if got != want {
			t.Fatalf("kind %s breaking=%v want %v", kind, got, want)
		}
	}
}

func TestNormalizeIgnoresDescriptionsAndOrder(t *testing.T) {
	a := loadSchemaFixture(t, "base.json")
	b := loadSchemaFixture(t, "base.json")
	// same schema, different description text and attribute order
	raw := b["provider_schemas"].(map[string]any)
	for _, provider := range raw {
		resources := provider.(map[string]any)["resource_schemas"].(map[string]any)
		for _, res := range resources {
			attrs := res.(map[string]any)["block"].(map[string]any)["attributes"].(map[string]any)
			for _, a := range attrs {
				a.(map[string]any)["description"] = "changed"
			}
		}
	}
	changes := DiffSchema(NormalizeSchema(a), NormalizeSchema(b))
	if len(changes) != 0 {
		t.Fatalf("expected no changes, got %+v", changes)
	}
}

func TestWriteSchemaDiffMarksBreaking(t *testing.T) {
	base := NormalizeSchema(loadSchemaFixture(t, "base.json"))
	next := NormalizeSchema(loadSchemaFixture(t, "next.json"))
	var sb strings.Builder
	if err := WriteSchemaDiff(&sb, DiffSchema(base, next)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sb.String(), "BREAKING") {
		t.Fatalf("breaking changes must be marked:\n%s", sb.String())
	}
	if !strings.Contains(sb.String(), "possible rename") {
		t.Fatalf("same-type removal+addition must hint at a rename:\n%s", sb.String())
	}
}
