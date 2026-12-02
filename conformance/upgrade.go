// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// RequestLog is the committed record of what a baseline provider sent.
type RequestLog struct {
	Requests []LoggedRequest `json:"requests"`
}

// LoggedRequest is one request in a baseline log. Body is base64 so the file
// stays valid JSON.
type LoggedRequest struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Body   string `json:"body,omitempty"`
}

// Baseline runs every case with one released provider and commits the state it
// produced, plus the requests it sent.
func Baseline(cfg Config, version string) (Report, error) {
	cases, err := (Loader{Dir: cfg.CasesDir}).Load()
	if err != nil {
		return Report{}, err
	}
	cfg.Source = Source{Kind: Registry, Version: version}
	cfg.ProviderVersion = version
	report := Report{ProviderVersion: version, Started: time.Now().UTC()}
	for _, c := range cases {
		if cfg.Only != "" && c.ID != cfg.Only {
			continue
		}
		result, stateData, requests, refreshRequests := baselineCase(cfg, c)
		report.Results = append(report.Results, result)
		if result.Verdict != Pass {
			continue
		}
		target := filepath.Join(cfg.CorpusDir, c.ID, version)
		if err := os.MkdirAll(target, 0o755); err != nil {
			result.Verdict = Fail
			result.Detail = err.Error()
			report.Results[len(report.Results)-1] = result
			continue
		}
		if err := os.WriteFile(filepath.Join(target, "state.json"), stateData, 0o644); err != nil {
			return report, err
		}
		data, err := json.MarshalIndent(RequestLog{Requests: requests}, "", "  ")
		if err != nil {
			return report, err
		}
		if err := os.WriteFile(filepath.Join(target, "requests.json"), append(data, '\n'), 0o644); err != nil {
			return report, err
		}
		refreshData, err := json.MarshalIndent(RequestLog{Requests: refreshRequests}, "", "  ")
		if err != nil {
			return report, err
		}
		if err := os.WriteFile(filepath.Join(target, "refresh_requests.json"), append(refreshData, '\n'), 0o644); err != nil {
			return report, err
		}
	}
	return report, nil
}

func baselineCase(cfg Config, c Case) (Result, []byte, []LoggedRequest, []LoggedRequest) {
	started := time.Now()
	result := Result{CaseID: c.ID, Tier: c.Tier, TierReached: cfg.Tier, ProviderVersion: cfg.ProviderVersion}
	finish := func(verdict, detail string) Result {
		result.Verdict = verdict
		result.Detail = detail
		result.Duration = time.Since(started)
		return result
	}
	stub, runner, statePath, cleanup, err := setupCase(cfg, c)
	if err != nil {
		return finish(Fail, err.Error()), nil, nil, nil
	}
	defer cleanup()
	for _, step := range c.Steps {
		if reason := step.SkipIf.reason(cfg.ProviderVersion); reason != "" {
			continue
		}
		if detail := runStep(runner, stub, step); detail != "" {
			return finish(Fail, detail), nil, nil, nil
		}
	}
	state, err := os.ReadFile(statePath)
	if err != nil {
		return finish(Fail, "no state written by the provider: "+err.Error()), nil, nil, nil
	}
	applyRequests := loggedRequests(stub.Recorder.Requests())
	// The upgrade gate can only replay reads, so it is compared against a
	// refresh-only request log, not the apply log.
	stub.Recorder.Reset()
	if _, err := runner.RefreshOnly(); err != nil {
		return finish(Fail, "refresh during baseline: "+err.Error()), nil, nil, nil
	}
	return finish(Pass, ""), state, applyRequests, loggedRequests(stub.Recorder.Requests())
}

// Upgrade replays the committed baseline state of each case with the candidate
// provider. A non-empty plan is a break candidate: the run says whether the
// provider's requests moved (provider-changed) or the world did (drift).
func Upgrade(cfg Config, fromVersion string) []Result {
	cases, err := (Loader{Dir: cfg.CasesDir}).Load()
	if err != nil {
		return []Result{{CaseID: "<load>", Verdict: Fail, Detail: err.Error()}}
	}
	var results []Result
	for _, c := range cases {
		if cfg.Only != "" && c.ID != cfg.Only {
			continue
		}
		results = append(results, upgradeCase(cfg, fromVersion, c))
	}
	return results
}

func upgradeCase(cfg Config, fromVersion string, c Case) Result {
	started := time.Now()
	result := Result{CaseID: c.ID, Tier: c.Tier, TierReached: cfg.Tier, ProviderVersion: cfg.ProviderVersion}
	finish := func(verdict, detail string) Result {
		result.Verdict = verdict
		result.Detail = detail
		result.Duration = time.Since(started)
		return result
	}
	baselineDir := filepath.Join(cfg.CorpusDir, c.ID, fromVersion)
	stateData, err := os.ReadFile(filepath.Join(baselineDir, "state.json"))
	if err != nil {
		return finish(NoBaseline, "no committed state for "+fromVersion)
	}
	if reason := c.SkipReason(cfg.ProviderVersion); reason != "" {
		result.SkipReason = reason
		return finish(Skip, "")
	}

	stub, runner, _, cleanup, err := setupCase(cfg, c)
	if err != nil {
		return finish(Fail, err.Error())
	}
	defer cleanup()
	if err := os.WriteFile(filepath.Join(runner.Dir, "terraform.tfstate"), stateData, 0o600); err != nil {
		return finish(Fail, err.Error())
	}
	if _, err := runner.Init(true); err != nil {
		return finish(Fail, err.Error())
	}
	if out, err := runner.Validate(); err != nil {
		return finish(Fail, out)
	}
	if out, err := runner.RefreshOnly(); err != nil {
		return finish(Fail, out)
	}
	exit, out, err := runner.Plan()
	if err != nil {
		return finish(Fail, out)
	}
	if exit == 0 {
		return finish(Pass, "")
	}

	baseline := readRequestLog(filepath.Join(baselineDir, "refresh_requests.json"))
	current := loggedRequests(stub.Recorder.Requests())
	if sameRequestSet(baseline, current) {
		return finish(DriftSuspected, out)
	}
	return finish(ProviderChanged, out)
}

// ClassifyPlan splits plan changes into configured attributes (drift) and
// everything else (volatile churn a live refresh always produces).
func ClassifyPlan(plan map[string]any, driftPaths []string) (volatile, drift []string) {
	changes, _ := plan["resource_changes"].([]any)
	for _, item := range changes {
		change, _ := item.(map[string]any)
		address, _ := change["address"].(string)
		body, _ := change["change"].(map[string]any)
		before, _ := body["before"].(map[string]any)
		after, _ := body["after"].(map[string]any)
		for key := range after {
			if equalJSON(before[key], after[key]) {
				continue
			}
			if isDriftPath(driftPaths, address, key) {
				drift = append(drift, address+"."+key)
				continue
			}
			volatile = append(volatile, address+"."+key)
		}
	}
	sort.Strings(drift)
	sort.Strings(volatile)
	return volatile, drift
}

func isDriftPath(paths []string, address, attribute string) bool {
	for _, p := range paths {
		// Accept both `resource.<type>.<name>.<attr>` and a bare attribute name.
		if p == attribute {
			return true
		}
		if p == address+"."+attribute || strings.HasSuffix(p, "."+address+"."+attribute) {
			return true
		}
	}
	return false
}

// UnimportedResources lists plan entries with no prior state: at tier 3 that
// means the harness failed to import them, not that the world drifted.
func UnimportedResources(plan map[string]any) []string {
	var out []string
	changes, _ := plan["resource_changes"].([]any)
	for _, item := range changes {
		change, _ := item.(map[string]any)
		body, _ := change["change"].(map[string]any)
		if body["before"] != nil {
			continue
		}
		address, _ := change["address"].(string)
		if address != "" {
			out = append(out, address)
		}
	}
	sort.Strings(out)
	return out
}

func loggedRequests(reqs []Request) []LoggedRequest {
	out := make([]LoggedRequest, 0, len(reqs))
	for _, req := range reqs {
		sum := sha256.Sum256(req.Body)
		out = append(out, LoggedRequest{
			Method: req.Method,
			Path:   req.Path,
			Body:   base64.StdEncoding.EncodeToString(sum[:]),
		})
	}
	return out
}

func readRequestLog(path string) []LoggedRequest {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var log RequestLog
	if err := json.Unmarshal(data, &log); err != nil {
		return nil
	}
	return log.Requests
}

func sameRequestSet(a, b []LoggedRequest) bool {
	key := func(reqs []LoggedRequest) []string {
		out := make([]string, 0, len(reqs))
		for _, req := range reqs {
			out = append(out, req.Method+" "+req.Path+" "+req.Body)
		}
		sort.Strings(out)
		return out
	}
	left, right := key(a), key(b)
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

// setupCase prepares a stub and a terraform runner for one case, with the
// caller responsible for the returned cleanup.
func setupCase(cfg Config, c Case) (*Stub, *Runner, string, func(), error) {
	stub, err := StartStub(c.Fixtures, filepath.Dir(c.SourcePath))
	if err != nil {
		return nil, nil, "", func() {}, err
	}
	return setupCaseWithStub(cfg, c, stub)
}

// setupCaseWithStub wires a terraform runner to an already running stub.
func setupCaseWithStub(cfg Config, c Case, stub *Stub) (*Stub, *Runner, string, func(), error) {
	noop := func() {}
	dir, err := os.MkdirTemp("", "conformance-case-*")
	if err != nil {
		stub.Close()
		return nil, nil, "", noop, err
	}
	cleanup := func() {
		stub.Close()
		_ = os.RemoveAll(dir)
	}
	runner, err := runnerFor(cfg, dir, stub)
	if err != nil {
		cleanup()
		return nil, nil, "", noop, err
	}
	if err := runner.WriteConfig(mainTF(cfg.Source, stub), c.HCL); err != nil {
		cleanup()
		return nil, nil, "", noop, err
	}
	if _, err := runner.Init(false); err != nil {
		cleanup()
		return nil, nil, "", noop, err
	}
	statePath := filepath.Join(dir, "terraform.tfstate")
	return stub, runner, statePath, cleanup, nil
}
