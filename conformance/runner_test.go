// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"os"
	"testing"
)

// TestRunAgainstDevBuild exercises the real terraform binary against the
// provider installed by `make install`. It is the tier-1 proof that the factory
// works end to end.
func TestRunAgainstDevBuild(t *testing.T) {
	if _, err := lookTerraform(); err != nil {
		t.Skip("terraform not installed")
	}
	if os.Getenv("RHCS_CONFORMANCE_INTEGRATION") == "" {
		t.Skip("set RHCS_CONFORMANCE_INTEGRATION=1 to run against a dev build")
	}
	report, err := Run(Config{
		CasesDir: "cases",
		Source:   Source{Kind: Local},
		Tier:     1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Results) == 0 {
		t.Fatal("no cases found")
	}
	for _, res := range report.Results {
		if res.Verdict != Pass {
			t.Fatalf("%s: %s %s\n%s", res.CaseID, res.Verdict, res.SkipReason, res.Detail)
		}
	}
}
