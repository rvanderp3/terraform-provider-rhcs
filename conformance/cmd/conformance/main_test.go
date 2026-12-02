// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeTerraform(t *testing.T) string {
	t.Helper()
	bin, err := filepath.Abs("../../testdata/fake-tf-scripted")
	if err != nil {
		t.Fatal(err)
	}
	return bin
}

func casesDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestRunSkipsAboveProviderVersionAndExitsZero(t *testing.T) {
	dir := casesDir(t, map[string]string{
		"a.yaml": "id: a\nsince: \"9.9.9\"\ntier: 1\nhcl: |\n  resource \"x\" \"y\" {}\nsteps:\n  - apply\n",
	})
	var stdout, stderr bytes.Buffer
	code := runMain([]string{"run", "--cases", dir, "--tier", "1", "--provider", "registry",
		"--version", "1.7.2", "--terraform", fakeTerraform(t)}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit %d, stderr %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "9.9.9") {
		t.Fatalf("skip reason missing from output:\n%s", stdout.String())
	}
}

func TestRunFailsAndExitsOne(t *testing.T) {
	dir := casesDir(t, map[string]string{
		"a.yaml": "id: a\ntier: 1\nhcl: |\n  resource \"x\" \"y\" {}\nsteps:\n  - apply\n  - assert_request: {method: DELETE, path: /api/nope}\n",
	})
	var stdout, stderr bytes.Buffer
	code := runMain([]string{"run", "--cases", dir, "--tier", "1", "--provider", "registry",
		"--version", "1.7.2", "--terraform", fakeTerraform(t)}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit %d, stdout %s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "DELETE /api/nope") {
		t.Fatalf("failure detail missing:\n%s", stdout.String())
	}
}

func TestRunWritesAllReportFormats(t *testing.T) {
	dir := casesDir(t, map[string]string{
		"a.yaml": "id: a\ntier: 1\nhcl: |\n  resource \"x\" \"y\" {}\nsteps:\n  - apply\n",
	})
	out := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := runMain([]string{"run", "--cases", dir, "--tier", "1", "--provider", "registry",
		"--version", "1.7.2", "--terraform", fakeTerraform(t), "--out", out}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit %d, stderr %s", code, stderr.String())
	}
	for _, name := range []string{"results.json", "results.xml", "results.md"} {
		if _, err := os.Stat(filepath.Join(out, name)); err != nil {
			t.Fatalf("%s not written: %v", name, err)
		}
	}
}

func TestReportMarkdownFromJSON(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "results.json")
	body := `{"provider_version":"1.7.2","terraform_version":"1.15.4","started":"2026-12-02T10:00:00Z",
"results":[{"case_id":"a","tier":1,"tier_reached":3,"verdict":"pass"},{"case_id":"b","tier":1,"tier_reached":1,"verdict":"pass"}]}`
	if err := os.WriteFile(in, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := runMain([]string{"report", "--in", in, "--format", "markdown"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit %d, stderr %s", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "1 verified") || !strings.Contains(out, "1 mapped-only") {
		t.Fatalf("tier split missing:\n%s", out)
	}
}

func TestUnknownSubcommandExitsTwo(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runMain([]string{"nonsense"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(stderr.String(), "usage") {
		t.Fatalf("usage not printed: %s", stderr.String())
	}
}

func TestSchemaDiffRequiresBaseline(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runMain([]string{"schema"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit %d, stderr %s", code, stderr.String())
	}
}
