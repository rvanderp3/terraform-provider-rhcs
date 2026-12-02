// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Config is one run.
type Config struct {
	CasesDir        string
	Source          Source
	Tier            int
	Only            string
	OutDir          string
	ProviderVersion string
	TerraformBin    string

	CorpusDir      string
	CassetteDir    string
	CassetteMaxAge time.Duration
	GinkgoBin      string
	E2EDir         string
	LabelFilter    string
	Timeout        string

	OCMURL    string
	OCMToken  string
	ClusterID string
}

// Run executes every case in cfg.CasesDir that is not gated out, and returns
// one report.
func Run(cfg Config) (Report, error) {
	cases, err := (Loader{Dir: cfg.CasesDir}).Load()
	if err != nil {
		return Report{}, err
	}
	version := cfg.ProviderVersion
	if version == "" {
		version = cfg.Source.Label()
	}
	report := Report{
		ProviderVersion: version,
		Started:         time.Now().UTC(),
	}
	for _, c := range cases {
		if cfg.Only != "" && c.ID != cfg.Only {
			continue
		}
		report.Results = append(report.Results, RunCase(cfg, c))
	}
	return report, nil
}

// RunCase executes one case at the configured tier.
func RunCase(cfg Config, c Case) Result {
	started := time.Now()
	result := Result{
		CaseID:          c.ID,
		Tier:            c.Tier,
		TierReached:     cfg.Tier,
		ProviderVersion: cfg.ProviderVersion,
	}
	finish := func(verdict, detail string) Result {
		result.Verdict = verdict
		result.Detail = detail
		result.Duration = time.Since(started)
		return result
	}
	if result.ProviderVersion == "" {
		result.ProviderVersion = cfg.Source.Label()
	}
	// Gate before touching terraform: a skipped case must not spawn a process.
	if reason := c.SkipReason(result.ProviderVersion); reason != "" {
		result.SkipReason = reason
		return finish(Skip, "")
	}
	if cfg.Tier < c.Tier {
		result.SkipReason = fmt.Sprintf("case needs tier %d, run is tier %d", c.Tier, cfg.Tier)
		return finish(Skip, "")
	}
	result.TerraformVersion = terraformVersion(cfg)

	stub, runner, _, cleanup, err := setupCaseForTier(cfg, c)
	if err != nil {
		return finish(Fail, err.Error())
	}
	defer cleanup()

	for _, step := range c.Steps {
		if reason := step.SkipIf.reason(result.ProviderVersion); reason != "" {
			continue
		}
		if detail := runStep(runner, stub, step); detail != "" {
			return finish(Fail, detail)
		}
	}
	return finish(Pass, "")
}

func runnerFor(cfg Config, dir string, stub *Stub) (*Runner, error) {
	if cfg.TerraformBin == "" {
		return NewRunner(dir, cfg.Source)
	}
	env, err := cfg.Source.Env(dir)
	if err != nil {
		return nil, err
	}
	return &Runner{Bin: cfg.TerraformBin, Dir: dir, Env: env, Source: cfg.Source}, nil
}

func runStep(runner *Runner, stub *Stub, step Step) string {
	switch {
	case step.Verb == "apply":
		if out, err := runner.Apply(); err != nil {
			return out
		}
	case step.Verb == "refresh":
		if out, err := runner.RefreshOnly(); err != nil {
			return out
		}
	case step.Verb == "destroy":
		if out, err := runner.Destroy(); err != nil {
			return out
		}
	case step.AssertRequest != nil:
		want := *step.AssertRequest
		candidates := FindRequests(stub.Recorder.Requests(), want)
		if len(candidates) == 0 {
			return fmt.Sprintf("no request matched %s %s; recorded: %s", want.Method, want.Path, summariseRequests(stub.Recorder.Requests()))
		}
		var lastErr error
		for _, req := range candidates {
			if err := MatchRequest(req, want); err == nil {
				return ""
			} else {
				lastErr = err
			}
		}
		return fmt.Sprintf("%s %s: %v", want.Method, want.Path, lastErr)
	case step.AssertState != nil:
		state, err := runner.Show()
		if err != nil {
			return err.Error()
		}
		if err := MatchState(state, *step.AssertState); err != nil {
			return err.Error()
		}
	case step.Plan != nil:
		exit, out, err := runner.Plan()
		if err != nil {
			return out
		}
		switch step.Plan.Expect {
		case "empty":
			if exit != 0 {
				return fmt.Sprintf("plan expected empty, exit %d\n%s", exit, out)
			}
		case "nonempty":
			if exit != 2 {
				return fmt.Sprintf("plan expected changes, exit %d\n%s", exit, out)
			}
		default:
			return fmt.Sprintf("unknown plan expectation %q", step.Plan.Expect)
		}
	}
	return ""
}

func summariseRequests(reqs []Request) string {
	if len(reqs) == 0 {
		return "<none>"
	}
	parts := make([]string, 0, len(reqs))
	for _, req := range reqs {
		parts = append(parts, req.Method+" "+req.Path)
	}
	return strings.Join(parts, ", ")
}

func mainTF(src Source, stub *Stub) string {
	return fmt.Sprintf(`terraform {
  %s
}

provider "rhcs" {
  url         = %q
  token       = %q
  token_url   = %q
  trusted_cas = file(%q)
}
`, src.RequiredProviders(), stub.URL, stubJWT, stub.URL+ssoTokenPath, stub.CAFile)
}

func terraformVersion(cfg Config) string {
	bin := cfg.TerraformBin
	if bin == "" {
		var err error
		bin, err = lookTerraform()
		if err != nil {
			return ""
		}
	}
	out, _, err := runBinary(bin, "version", "-json")
	if err != nil {
		return ""
	}
	var parsed struct {
		TerraformVersion string `json:"terraform_version"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		return ""
	}
	return parsed.TerraformVersion
}

// setupCaseForTier picks the response source for the run's tier: tier 2 and
// above replay a recorded cassette, everything else uses the case fixtures. A
// missing or stale cassette is a loud failure, never a silent fixture run.
func setupCaseForTier(cfg Config, c Case) (*Stub, *Runner, string, func(), error) {
	if cfg.Tier < 2 {
		return setupCase(cfg, c)
	}
	cassetteDir := cfg.CassetteDir
	if cassetteDir == "" {
		cassetteDir = "conformance/cassettes"
	}
	path := filepath.Join(cassetteDir, c.ID+".jsonl")
	if _, err := os.Stat(path); err != nil {
		return nil, nil, "", func() {}, fmt.Errorf(
			"tier %d needs a cassette at %s; record it with: conformance record --case %s --out %s",
			cfg.Tier, path, c.ID, path)
	}
	stub, err := StartCassette(path, cfg.CassetteMaxAge)
	if err != nil {
		return nil, nil, "", func() {}, err
	}
	return setupCaseWithStub(cfg, c, stub)
}
