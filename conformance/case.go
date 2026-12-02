// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Case is one executable Terraform scenario. It is data only: adding a case
// never requires a Go change.
type Case struct {
	ID         string    `yaml:"id"`
	Since      string    `yaml:"since"`
	Tier       int       `yaml:"tier"`
	Feature    string    `yaml:"feature"`
	Requires   []string  `yaml:"requires"`
	Fixtures   []Fixture `yaml:"fixtures"`
	HCL        string    `yaml:"hcl"`
	Steps      []Step    `yaml:"steps"`
	SkipIf     SkipIf    `yaml:"skip_if"`
	DriftPaths []string  `yaml:"drift_paths"`
	SourcePath string    `yaml:"-"`
}

// Fixture is a stubbed OCM response.
type Fixture struct {
	Method  string  `yaml:"method"`
	Path    string  `yaml:"path"`
	Respond Respond `yaml:"respond"`
}

// Respond is a stubbed HTTP response. Body is a file path relative to the case
// directory when it is not inline JSON.
type Respond struct {
	Status int    `yaml:"status"`
	Body   string `yaml:"body"`
}

// Step is one action in a case. Exactly one of Verb, AssertRequest,
// AssertState or Plan is set.
type Step struct {
	Verb          string         `yaml:"-"`
	AssertRequest *RequestAssert `yaml:"assert_request"`
	AssertState   *StateAssert   `yaml:"assert_state"`
	Plan          *PlanExpect    `yaml:"plan"`
	SkipIf        SkipIf         `yaml:"skip_if"`
}

// UnmarshalYAML accepts a bare verb (`- apply`) or a one-key map.
func (s *Step) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		s.Verb = value.Value
		return nil
	}
	var raw struct {
		AssertRequest *RequestAssert `yaml:"assert_request"`
		AssertState   *StateAssert   `yaml:"assert_state"`
		Plan          *PlanExpect    `yaml:"plan"`
		SkipIf        SkipIf         `yaml:"skip_if"`
	}
	if err := value.Decode(&raw); err != nil {
		return err
	}
	s.AssertRequest = raw.AssertRequest
	s.AssertState = raw.AssertState
	s.Plan = raw.Plan
	s.SkipIf = raw.SkipIf
	if s.AssertRequest == nil && s.AssertState == nil && s.Plan == nil {
		return fmt.Errorf("step must be a verb, assert_request, assert_state or plan")
	}
	return nil
}

// RequestAssert matches an observed OCM request. JSON uses subset semantics:
// extra keys in the actual body are ignored.
type RequestAssert struct {
	Method string         `yaml:"method"`
	Path   string         `yaml:"path"`
	JSON   map[string]any `yaml:"json"`
}

// StateAssert matches a value in `terraform show -json` state.
type StateAssert struct {
	Path   string `yaml:"path"`
	Equals any    `yaml:"equals"`
	Absent bool   `yaml:"absent"`
}

// PlanExpect states what `terraform plan -detailed-exitcode` must report.
type PlanExpect struct {
	Expect string `yaml:"expect"`
}

// SkipIf gates a case or step on the provider version under test.
type SkipIf struct {
	ProviderVersion string `yaml:"provider_version"`
}

// Loader reads cases from a directory tree of YAML files.
type Loader struct {
	Dir string
}

// Load reads every *.yaml under Dir.
func (l Loader) Load() ([]Case, error) {
	var cases []Case
	seen := map[string]string{}
	err := filepath.WalkDir(l.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".yaml") {
			return nil
		}
		c, err := readCase(path)
		if err != nil {
			return err
		}
		if prev, ok := seen[c.ID]; ok {
			return fmt.Errorf("duplicate case id %q in %s and %s", c.ID, prev, path)
		}
		seen[c.ID] = path
		cases = append(cases, c)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return cases, nil
}

// LoadOne reads the case with the given id from Dir.
func (l Loader) LoadOne(id string) (Case, error) {
	cases, err := l.Load()
	if err != nil {
		return Case{}, err
	}
	for _, c := range cases {
		if c.ID == id {
			return c, nil
		}
	}
	return Case{}, fmt.Errorf("case %q not found in %s", id, l.Dir)
}

func readCase(path string) (Case, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Case{}, err
	}
	var c Case
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return Case{}, fmt.Errorf("%s: %w", path, err)
	}
	if c.ID == "" {
		return Case{}, fmt.Errorf("%s: id is required", path)
	}
	if c.Tier < 0 || c.Tier > 4 {
		return Case{}, fmt.Errorf("%s: tier must be 0..4, got %d", path, c.Tier)
	}
	if c.Since != "" {
		if _, err := parseVersion(c.Since); err != nil {
			return Case{}, fmt.Errorf("%s: since: %w", path, err)
		}
	}
	for _, gate := range []SkipIf{c.SkipIf} {
		if _, err := gate.matches(c.Since); err != nil {
			return Case{}, fmt.Errorf("%s: skip_if: %w", path, err)
		}
	}
	for _, s := range c.Steps {
		if _, err := s.SkipIf.matches(""); err != nil {
			return Case{}, fmt.Errorf("%s: step skip_if: %w", path, err)
		}
	}
	c.SourcePath = path
	return c, nil
}

// SkipReason reports why the case cannot run on providerVersion, or "" when it
// must run. A local dev build ("dev") is newer than every gate.
func (c Case) SkipReason(providerVersion string) string {
	if providerVersion == "" || providerVersion == "dev" {
		return ""
	}
	if c.Since != "" {
		if less, err := versionLess(providerVersion, c.Since); err == nil && less {
			return fmt.Sprintf("provider %s older than since %s", providerVersion, c.Since)
		}
	}
	if reason := c.SkipIf.reason(providerVersion); reason != "" {
		return reason
	}
	return ""
}

// EffectiveDriftPaths returns the attributes that count as drift at tier 3:
// the explicit list when set, otherwise every assert_state path.
func (c Case) EffectiveDriftPaths() []string {
	if len(c.DriftPaths) > 0 {
		return c.DriftPaths
	}
	var paths []string
	for _, s := range c.Steps {
		if s.AssertState != nil && s.AssertState.Path != "" {
			paths = append(paths, s.AssertState.Path)
		}
	}
	return paths
}

func (g SkipIf) reason(providerVersion string) string {
	op, version, err := splitGate(g.ProviderVersion)
	if err != nil || op == "" {
		return ""
	}
	less, err := versionLess(providerVersion, version)
	if err != nil {
		return ""
	}
	switch op {
	case "<":
		if less {
			return fmt.Sprintf("provider %s older than %s", providerVersion, version)
		}
	case ">=":
		if !less {
			return fmt.Sprintf("provider %s at or newer than %s", providerVersion, version)
		}
	}
	return ""
}

func (g SkipIf) matches(after string) (bool, error) {
	if g.ProviderVersion == "" {
		return false, nil
	}
	op, version, err := splitGate(g.ProviderVersion)
	if err != nil {
		return false, err
	}
	if op == "" {
		return false, fmt.Errorf("unsupported gate %q, use \"<x.y.z\" or \">=x.y.z\"", g.ProviderVersion)
	}
	if _, err := parseVersion(version); err != nil {
		return false, err
	}
	return true, nil
}

func splitGate(gate string) (op, version string, err error) {
	for _, candidate := range []string{">=", "<"} {
		if strings.HasPrefix(gate, candidate) {
			version = strings.TrimSpace(strings.TrimPrefix(gate, candidate))
			if version == "" {
				return "", "", fmt.Errorf("empty version in gate %q", gate)
			}
			return candidate, version, nil
		}
	}
	if gate == "" {
		return "", "", nil
	}
	return "", "", fmt.Errorf("unsupported gate %q, use \"<x.y.z\" or \">=x.y.z\"", gate)
}

func parseVersion(s string) ([3]int, error) {
	var out [3]int
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	parts := strings.Split(s, ".")
	if s == "" || len(parts) > 3 {
		return out, fmt.Errorf("unparsable version %q", s)
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, fmt.Errorf("unparsable version %q", s)
		}
		out[i] = n
	}
	return out, nil
}

func versionLess(a, b string) (bool, error) {
	av, err := parseVersion(a)
	if err != nil {
		return false, err
	}
	bv, err := parseVersion(b)
	if err != nil {
		return false, err
	}
	for i := 0; i < 3; i++ {
		if av[i] != bv[i] {
			return av[i] < bv[i], nil
		}
	}
	return false, nil
}
