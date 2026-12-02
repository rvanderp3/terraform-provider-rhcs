// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// fakeRunner builds a Runner backed by testdata/fake-terraform, which appends
// its argv and TF_CLI_CONFIG_FILE to $FAKE_TF_LOG and exits with $FAKE_TF_EXIT.
func fakeRunner(t *testing.T, exitCode int, stdout string) (*Runner, string) {
	t.Helper()
	bin, err := filepath.Abs("testdata/fake-terraform")
	if err != nil {
		t.Fatal(err)
	}
	log := t.TempDir() + "/fake.log"
	dir := t.TempDir()
	writeFile(t, dir+"/stdout", stdout)
	env := append(os.Environ(),
		"FAKE_TF_LOG="+log,
		"FAKE_TF_EXIT="+strconv.Itoa(exitCode),
		"FAKE_TF_STDOUT="+dir+"/stdout",
	)
	return &Runner{Bin: bin, Dir: dir, Env: env}, log
}

func TestPlanDistinguishesChurnFromError(t *testing.T) {
	runner, _ := fakeRunner(t, 2, "Plan: 1 to add")
	exit, out, err := runner.Plan()
	if err != nil {
		t.Fatalf("exit 2 must not be an error: %v", err)
	}
	if exit != 2 || !strings.Contains(out, "1 to add") {
		t.Fatalf("exit=%d out=%q", exit, out)
	}

	runner, _ = fakeRunner(t, 1, "Error: bad config")
	exit, _, err = runner.Plan()
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 1 {
		t.Fatalf("exit 1 must be *ExitError{1}, got %v", err)
	}
	if !strings.Contains(exitErr.Output, "bad config") {
		t.Fatalf("output lost: %q", exitErr.Output)
	}
}

func TestInitUsesUpgradeFlagOnlyWhenAsked(t *testing.T) {
	runner, log := fakeRunner(t, 0, "")
	if _, err := runner.Init(false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(readLog(t, log), "-upgrade") {
		t.Fatalf("init without upgrade passed -upgrade: %s", readLog(t, log))
	}
	if _, err := runner.Init(true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readLog(t, log), "-no-color -upgrade") {
		t.Fatalf("init -upgrade not passed: %s", readLog(t, log))
	}
}

func TestRunnerEnvCarriesTerraformRCForLocalSource(t *testing.T) {
	dir := t.TempDir()
	env, err := (Source{Kind: Local, LocalDir: "/plugins/rhcs"}).Env(dir)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "TF_CLI_CONFIG_FILE="+dir+"/terraform.rc") {
		t.Fatalf("TF_CLI_CONFIG_FILE missing from env:\n%s", joined)
	}
	if !strings.Contains(joined, "IS_TEST=true") {
		t.Fatalf("IS_TEST missing from env:\n%s", joined)
	}

	env, err = (Source{Kind: Registry, Version: "1.7.2"}).Env(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(env, "\n"), "TF_CLI_CONFIG_FILE=") {
		t.Fatal("registry source must not set TF_CLI_CONFIG_FILE")
	}
}

func TestShowRejectsNonJSONOutput(t *testing.T) {
	runner, _ := fakeRunner(t, 0, "not json at all")
	_, err := runner.Show()
	if err == nil {
		t.Fatal("expected error for non-JSON output")
	}
	if !strings.Contains(err.Error(), "not json at all") {
		t.Fatalf("error must quote the output, got %v", err)
	}
}

func TestValidateAndApplyReportErrors(t *testing.T) {
	runner, _ := fakeRunner(t, 1, "Error: unsupported argument")
	if _, err := runner.Validate(); err == nil {
		t.Fatal("expected validate error")
	}
	runner, _ = fakeRunner(t, 1, "Error: apply failed")
	if _, err := runner.Apply(); err == nil {
		t.Fatal("expected apply error")
	}
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
