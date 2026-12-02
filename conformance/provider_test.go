// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"os"
	"strings"
	"testing"
)

func TestRegistrySourcePinsVersion(t *testing.T) {
	got := Source{Kind: Registry, Version: "1.7.2"}.RequiredProviders()
	if !strings.Contains(got, `"terraform-redhat/rhcs"`) {
		t.Fatalf("missing registry source:\n%s", got)
	}
	if !strings.Contains(got, `version = "= 1.7.2"`) {
		t.Fatalf("missing exact version pin:\n%s", got)
	}
	if label := (Source{Kind: Registry, Version: "1.7.2"}).Label(); label != "1.7.2" {
		t.Fatalf("label %q", label)
	}
}

func TestLocalSourceWritesDevOverrides(t *testing.T) {
	dir := t.TempDir()
	src := Source{Kind: Local, LocalDir: "/tmp/plugins/terraform.local/local/rhcs"}
	path, err := src.TerraformRC(dir)
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"provider_installation", "dev_overrides", "terraform.local/local/rhcs", "/tmp/plugins/terraform.local/local/rhcs"} {
		if !strings.Contains(string(content), want) {
			t.Fatalf("missing %q in %s", want, content)
		}
	}
	if src.Label() != "dev" {
		t.Fatalf("local source must be labelled dev, got %q", src.Label())
	}
	if got := src.RequiredProviders(); !strings.Contains(got, `"terraform.local/local/rhcs"`) {
		t.Fatalf("missing local source:\n%s", got)
	}
}

func TestRegistrySourceHasNoRCFile(t *testing.T) {
	dir := t.TempDir()
	path, err := (Source{Kind: Registry, Version: "1.7.2"}).TerraformRC(dir)
	if err != nil {
		t.Fatal(err)
	}
	if path != "" {
		t.Fatalf("expected no rc file, got %q", path)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected no files, got %v", entries)
	}
}

func TestRegistrySourceRequiresVersion(t *testing.T) {
	if _, err := (Source{Kind: Registry}).TerraformRC(t.TempDir()); err == nil {
		t.Fatal("expected error for missing version")
	}
}
