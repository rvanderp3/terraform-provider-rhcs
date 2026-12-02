// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Runner executes the terraform binary in a work directory.
type Runner struct {
	Bin    string
	Dir    string
	Env    []string
	Source Source
}

// ExitError is a terraform invocation that exited non-zero. For `plan
// -detailed-exitcode`, exit 2 is churn and is reported as a normal result, not
// as this error.
type ExitError struct {
	Code   int
	Output string
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("terraform exited %d: %s", e.Code, tail(e.Output, 2000))
}

// Env builds the process environment for a source, including the dev_overrides
// CLI config for a local build.
func (s Source) Env(dir string) ([]string, error) {
	rc, err := s.TerraformRC(dir)
	if err != nil {
		return nil, err
	}
	env := os.Environ()
	env = append(env, "IS_TEST=true")
	if rc != "" {
		env = append(env, "TF_CLI_CONFIG_FILE="+rc)
	}
	return env, nil
}

func lookTerraform() (string, error) {
	return exec.LookPath("terraform")
}

// runBinary runs any binary and returns combined output with its exit code.
func runBinary(bin string, args ...string) (string, int, error) {
	cmd := exec.Command(bin, args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	code := 0
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	return buf.String(), code, err
}

// NewRunner resolves the terraform binary and the provider-source environment.
// An empty dir becomes a temporary work directory removed by Close.
func NewRunner(dir string, src Source) (*Runner, error) {
	bin, err := exec.LookPath("terraform")
	if err != nil {
		return nil, fmt.Errorf("terraform not found in PATH: %w", err)
	}
	if dir == "" {
		dir, err = os.MkdirTemp("", "conformance-*")
		if err != nil {
			return nil, err
		}
	}
	env, err := src.Env(dir)
	if err != nil {
		return nil, err
	}
	return &Runner{Bin: bin, Dir: dir, Env: env, Source: src}, nil
}

// Close removes the work directory when it was created by NewRunner.
func (r *Runner) Close() error {
	return os.RemoveAll(r.Dir)
}

// WriteConfig writes main.tf and test.tf into the work directory.
func (r *Runner) WriteConfig(mainTF, testTF string) error {
	if err := os.WriteFile(filepath.Join(r.Dir, "main.tf"), []byte(mainTF), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(r.Dir, "test.tf"), []byte(testTF), 0o600)
}

// Init runs `terraform init`.
func (r *Runner) Init(upgrade bool) (string, error) {
	args := []string{"init", "-input=false", "-no-color"}
	if upgrade {
		args = append(args, "-upgrade")
	}
	return r.runOK(args...)
}

// Validate runs `terraform validate`.
func (r *Runner) Validate() (string, error) { return r.runOK("validate", "-no-color") }

// Apply runs `terraform apply`.
func (r *Runner) Apply() (string, error) {
	return r.runOK("apply", "-auto-approve", "-input=false", "-no-color")
}

// RefreshOnly runs `terraform apply -refresh-only`.
func (r *Runner) RefreshOnly() (string, error) {
	return r.runOK("apply", "-refresh-only", "-auto-approve", "-input=false", "-no-color")
}

// Destroy runs `terraform destroy`.
func (r *Runner) Destroy() (string, error) {
	return r.runOK("destroy", "-auto-approve", "-input=false", "-no-color")
}

// Plan runs `plan -detailed-exitcode`: 0 is clean, 2 is churn (not an error),
// anything else is an *ExitError.
func (r *Runner) Plan() (int, string, error) {
	out, code := r.run("plan", "-detailed-exitcode", "-input=false", "-no-color")
	switch code {
	case 0:
		return 0, out, nil
	case 2:
		return 2, out, nil
	default:
		return code, out, &ExitError{Code: code, Output: out}
	}
}

// PlanOut runs a plan to a file and returns its JSON for classification.
func (r *Runner) PlanOut(planFile string) (int, string, map[string]any, error) {
	out, code := r.run("plan", "-detailed-exitcode", "-input=false", "-no-color", "-out="+planFile)
	if code != 0 && code != 2 {
		return code, out, nil, &ExitError{Code: code, Output: out}
	}
	planJSON, _ := r.run("show", "-json", planFile)
	var decoded map[string]any
	if err := json.Unmarshal([]byte(planJSON), &decoded); err != nil {
		return code, out, map[string]any{}, nil
	}
	return code, out, decoded, nil
}

// Show returns `terraform show -json` as generic JSON.
func (r *Runner) Show() (map[string]any, error) {
	return r.json("show", "-json")
}

// Schema returns `terraform providers schema -json` as generic JSON.
func (r *Runner) Schema() (map[string]any, error) {
	return r.json("providers", "schema", "-json")
}

func (r *Runner) json(args ...string) (map[string]any, error) {
	out, code := r.run(args...)
	if code != 0 {
		return nil, &ExitError{Code: code, Output: out}
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		return nil, fmt.Errorf("%s did not produce JSON: %v (output: %s)", strings.Join(args, " "), err, tail(out, 200))
	}
	return decoded, nil
}

func (r *Runner) runOK(args ...string) (string, error) {
	out, code := r.run(args...)
	if code != 0 {
		return out, &ExitError{Code: code, Output: out}
	}
	return out, nil
}

func (r *Runner) run(args ...string) (string, int) {
	cmd := exec.Command(r.Bin, args...)
	cmd.Dir = r.Dir
	cmd.Env = r.Env
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	code := 0
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	} else if err != nil {
		code = -1
	}
	return buf.String(), code
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "..." + s[len(s)-n:]
}
