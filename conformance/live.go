// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// RunLive is tier 3: read-only against real OCM with a real cluster. It imports
// the case's resource, refreshes, and plans. A change inside a case's
// drift_paths is drift; anything else is volatile churn and is reported but
// never alerts.
func RunLive(cfg Config) (Report, error) {
	if cfg.OCMToken == "" {
		return Report{}, fmt.Errorf("tier 3 needs --ocm-token or OCM_TOKEN")
	}
	if cfg.OCMURL == "" {
		return Report{}, fmt.Errorf("tier 3 needs --ocm-url or OCM_URL")
	}
	if cfg.ClusterID == "" || cfg.ClusterID == syntheticClusterID {
		return Report{}, fmt.Errorf("tier 3 needs a real cluster id via --cluster-id or RHCS_CLUSTER_ID")
	}
	cases, err := (Loader{Dir: cfg.CasesDir}).Load()
	if err != nil {
		return Report{}, err
	}
	report := Report{ProviderVersion: cfg.Source.Label(), Started: time.Now().UTC()}
	for _, c := range cases {
		if cfg.Only != "" && c.ID != cfg.Only {
			continue
		}
		report.Results = append(report.Results, liveCase(cfg, c))
	}
	return report, nil
}

func liveCase(cfg Config, c Case) Result {
	started := time.Now()
	result := Result{CaseID: c.ID, Tier: c.Tier, TierReached: 3, ProviderVersion: cfg.Source.Label()}
	finish := func(verdict, detail string) Result {
		result.Verdict = verdict
		result.Detail = detail
		result.Duration = time.Since(started)
		return result
	}
	if reason := c.SkipReason(cfg.Source.Label()); reason != "" {
		result.SkipReason = reason
		return finish(Skip, "")
	}

	dir, err := os.MkdirTemp("", "conformance-live-*")
	if err != nil {
		return finish(Fail, err.Error())
	}
	defer os.RemoveAll(dir)
	runner, err := runnerFor(cfg, dir, &Stub{})
	if err != nil {
		return finish(Fail, err.Error())
	}
	mainTF := fmt.Sprintf(`terraform {
  %s
}

provider "rhcs" {
  url   = %q
  token = %q
}
`, cfg.Source.RequiredProviders(), cfg.OCMURL, cfg.OCMToken)
	if err := runner.WriteConfig(mainTF, c.HCL); err != nil {
		return finish(Fail, err.Error())
	}
	if _, err := runner.Init(false); err != nil {
		return finish(Fail, err.Error())
	}
	address := resourceAddress(c.HCL)
	if _, err := runner.runOK("import", "-input=false", "-no-color", address, cfg.ClusterID); err != nil {
		return finish(Fail, "import failed: "+err.Error())
	}
	if out, err := runner.RefreshOnly(); err != nil {
		return finish(Fail, out)
	}
	exit, out, plan, err := runner.PlanOut("plan.tfplan")
	if err != nil {
		return finish(Fail, out)
	}
	if missing := UnimportedResources(plan); len(missing) > 0 {
		return finish(Fail, "tier 3 imported only one resource; unimported: "+strings.Join(missing, ", "))
	}
	volatile, drift := ClassifyPlan(plan, c.EffectiveDriftPaths())
	detail := ""
	if len(volatile) > 0 {
		detail = "volatile: " + strings.Join(volatile, ", ")
	}
	switch {
	case exit == 0:
		return finish(Pass, detail)
	case len(drift) > 0:
		return finish(DriftSuspected, "drift: "+strings.Join(drift, ", ")+"; "+out)
	default:
		return finish(Volatile, detail)
	}
}

// VolatilePaths lists plan changes outside the given drift paths.
func VolatilePaths(plan map[string]any, driftPaths []string) []string {
	volatile, _ := ClassifyPlan(plan, driftPaths)
	return volatile
}

// RunCluster is tier 4: it selects existing tests/e2e specs by label and
// records the outcome, rather than re-implementing the e2e suite.
func RunCluster(cfg Config) (Report, error) {
	bin := cfg.GinkgoBin
	if bin == "" {
		var err error
		bin, err = exec.LookPath("ginkgo")
		if err != nil {
			return Report{}, fmt.Errorf("ginkgo not found; run make install-tools: %w", err)
		}
	}
	dir := cfg.E2EDir
	if dir == "" {
		dir = "tests/e2e"
	}
	args := []string{"run", "-r", dir, "--timeout", cfg.LabelFilterTimeout()}
	if cfg.LabelFilter != "" {
		args = append(args, "--label-filter="+cfg.LabelFilter)
	}
	started := time.Now()
	out, _, err := runBinary(bin, args...)
	result := Result{CaseID: "e2e:" + cfg.LabelFilter, Tier: 4, TierReached: 4,
		ProviderVersion: cfg.Source.Label(), Duration: time.Since(started)}
	if err != nil {
		result.Verdict = Fail
		result.Detail = tail(out, 4000)
	} else {
		result.Verdict = Pass
		result.Detail = "selected specs passed"
	}
	return Report{ProviderVersion: cfg.Source.Label(), Started: started, Results: []Result{result}}, nil
}

// LabelFilterTimeout returns the ginkgo timeout, defaulting to 3h.
func (cfg Config) LabelFilterTimeout() string {
	if cfg.Timeout != "" {
		return cfg.Timeout
	}
	return "3h"
}

func resourceAddress(hcl string) string {
	fields := strings.Fields(strings.ReplaceAll(hcl, "\"", " "))
	for i, field := range fields {
		if field == "resource" && i+2 < len(fields) {
			return fields[i+1] + "." + fields[i+2]
		}
	}
	return ""
}
