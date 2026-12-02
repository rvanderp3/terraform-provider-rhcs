// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"strings"
	"testing"
	"time"
)

func sampleReport() Report {
	return Report{
		ProviderVersion:  "1.7.2",
		TerraformVersion: "1.15.4",
		Started:          time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC),
		Results: []Result{
			{CaseID: "a", Tier: 1, TierReached: 1, Verdict: Pass, Duration: time.Second},
			{CaseID: "b", Tier: 1, TierReached: 3, Verdict: Pass, Duration: 2 * time.Second},
			{CaseID: "c", Tier: 1, TierReached: 1, Verdict: Skip, SkipReason: "older than since 1.7.0"},
			{CaseID: "d", Tier: 1, Verdict: NoBaseline},
		},
	}
}

func TestSummarySeparatesVerifiedFromMappedOnly(t *testing.T) {
	got := sampleReport().Summary()
	if got.Verified != 1 || got.MappedOnly != 1 || got.Skipped != 1 || got.NoBaseline != 1 || got.Failed != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestMarkdownNeverAggregatesTiersAway(t *testing.T) {
	var buf bytes.Buffer
	if err := sampleReport().WriteMarkdown(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"verified", "mapped-only", "no-baseline", "1.7.2", "1.15.4", "| a |"} {
		if !strings.Contains(out, want) {
			t.Fatalf("markdown missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "4 passed") || strings.Contains(out, "4/4 passed") {
		t.Fatalf("markdown aggregated tiers away:\n%s", out)
	}
	if !strings.Contains(out, "older than since 1.7.0") {
		t.Fatalf("skip reason lost:\n%s", out)
	}
}

func TestJUnitIsParseableAndFailedCasesError(t *testing.T) {
	report := sampleReport()
	report.Results = append(report.Results, Result{CaseID: "e", Verdict: Fail, Detail: "boom"})
	var buf bytes.Buffer
	if err := report.WriteJUnit(&buf); err != nil {
		t.Fatal(err)
	}
	var suite struct {
		XMLName  xml.Name `xml:"testsuite"`
		Tests    int      `xml:"tests,attr"`
		Failures int      `xml:"failures,attr"`
		Skipped  int      `xml:"skipped,attr"`
		Cases    []struct {
			Name    string `xml:"name,attr"`
			Failure *struct {
				Message string `xml:"message,attr"`
			} `xml:"failure"`
			Skipped *struct {
				Message string `xml:"message,attr"`
			} `xml:"skipped"`
		} `xml:"testcase"`
	}
	if err := xml.Unmarshal(buf.Bytes(), &suite); err != nil {
		t.Fatalf("junit not parseable: %v\n%s", err, buf.String())
	}
	if suite.Tests != 5 || suite.Failures != 1 || suite.Skipped != 2 {
		t.Fatalf("suite counts %+v", suite)
	}
	for _, c := range suite.Cases {
		if c.Name == "e" && (c.Failure == nil || c.Failure.Message != "boom") {
			t.Fatalf("failure entry %+v", c)
		}
		if c.Name == "c" && (c.Skipped == nil || !strings.Contains(c.Skipped.Message, "since")) {
			t.Fatalf("skipped entry %+v", c)
		}
	}
}

func TestJSONRoundTrip(t *testing.T) {
	report := sampleReport()
	var buf bytes.Buffer
	if err := report.WriteJSON(&buf); err != nil {
		t.Fatal(err)
	}
	var back Report
	if err := json.Unmarshal(buf.Bytes(), &back); err != nil {
		t.Fatal(err)
	}
	if len(back.Results) != len(report.Results) || back.Results[1].TierReached != 3 {
		t.Fatalf("round trip lost data: %+v", back)
	}
	if back.ProviderVersion != "1.7.2" || !back.Started.Equal(report.Started) {
		t.Fatalf("round trip lost header: %+v", back)
	}
}
