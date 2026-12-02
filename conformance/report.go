// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"time"
)

// Verdicts. A case is only "verified" when it passed at tier 3 or above; a
// passing stub-tier case is "mapped-only" and the report always says so.
const (
	Pass            = "pass"
	Fail            = "fail"
	Skip            = "skip"
	NoBaseline      = "no-baseline"
	DriftSuspected  = "drift-suspected"
	ProviderChanged = "provider-changed"
	Volatile        = "volatile"
)

// Result is one case's outcome.
type Result struct {
	CaseID           string        `json:"case_id"`
	Tier             int           `json:"tier"`
	TierReached      int           `json:"tier_reached"`
	ProviderVersion  string        `json:"provider_version"`
	TerraformVersion string        `json:"terraform_version"`
	Duration         time.Duration `json:"duration_ns"`
	Verdict          string        `json:"verdict"`
	SkipReason       string        `json:"skip_reason,omitempty"`
	Detail           string        `json:"detail,omitempty"`
}

// Report is the outcome of one run.
type Report struct {
	ProviderVersion  string    `json:"provider_version"`
	TerraformVersion string    `json:"terraform_version"`
	Started          time.Time `json:"started"`
	Results          []Result  `json:"results"`
}

// Summary counts by what the run actually proved.
type Summary struct {
	Verified   int
	MappedOnly int
	Skipped    int
	Failed     int
	NoBaseline int
	Volatile   int
}

// Summary rolls the results up without hiding the tier reached.
func (r Report) Summary() Summary {
	var s Summary
	for _, res := range r.Results {
		switch res.Verdict {
		case Pass:
			if res.TierReached >= 3 {
				s.Verified++
			} else {
				s.MappedOnly++
			}
		case Skip:
			s.Skipped++
		case NoBaseline:
			s.NoBaseline++
		case Volatile:
			s.Volatile++
		default:
			s.Failed++
		}
	}
	return s
}

// WriteJSON writes the machine-readable result.
func (r Report) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// WriteJUnit writes a JUnit XML suite for CI reporters.
func (r Report) WriteJUnit(w io.Writer) error {
	type failure struct {
		Message string `xml:"message,attr"`
		Body    string `xml:",chardata"`
	}
	type skipped struct {
		Message string `xml:"message,attr"`
	}
	type testcase struct {
		Name      string   `xml:"name,attr"`
		Classname string   `xml:"classname,attr"`
		Time      string   `xml:"time,attr"`
		Failure   *failure `xml:"failure,omitempty"`
		Skipped   *skipped `xml:"skipped,omitempty"`
	}
	type testsuite struct {
		XMLName  xml.Name   `xml:"testsuite"`
		Name     string     `xml:"name,attr"`
		Tests    int        `xml:"tests,attr"`
		Failures int        `xml:"failures,attr"`
		Skipped  int        `xml:"skipped,attr"`
		Time     string     `xml:"time,attr"`
		Cases    []testcase `xml:"testcase"`
	}
	suite := testsuite{Name: "conformance", Tests: len(r.Results)}
	var total time.Duration
	for _, res := range r.Results {
		total += res.Duration
		tc := testcase{
			Name:      res.CaseID,
			Classname: fmt.Sprintf("conformance.tier%d", res.TierReached),
			Time:      fmt.Sprintf("%.3f", res.Duration.Seconds()),
		}
		switch res.Verdict {
		case Pass:
		case Skip, NoBaseline:
			suite.Skipped++
			message := res.SkipReason
			if message == "" {
				message = res.Verdict
			}
			tc.Skipped = &skipped{Message: message}
		default:
			suite.Failures++
			message := res.Verdict
			if res.Detail != "" {
				message = res.Detail
			}
			tc.Failure = &failure{Message: message, Body: res.Detail}
		}
		suite.Cases = append(suite.Cases, tc)
	}
	suite.Time = fmt.Sprintf("%.3f", total.Seconds())
	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(suite); err != nil {
		return err
	}
	return enc.Flush()
}

// WriteMarkdown writes the report as the body of a `/verified` comment.
func (r Report) WriteMarkdown(w io.Writer) error {
	s := r.Summary()
	if _, err := fmt.Fprintf(w, "## Conformance run\n\n"); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "- provider: `%s`\n- terraform: `%s`\n- started: %s\n\n",
		r.ProviderVersion, r.TerraformVersion, r.Started.UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w,
		"**%d verified** (tier >= 3) · **%d mapped-only** (stub tier) · **%d skipped** · **%d no-baseline** · **%d volatile** · **%d failed**\n\n",
		s.Verified, s.MappedOnly, s.Skipped, s.NoBaseline, s.Volatile, s.Failed); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "`mapped-only` proves the Terraform-to-request mapping, not that OCM honours the field."); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "\n| case | tier | verdict | detail |"); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "|------|------|---------|--------|"); err != nil {
		return err
	}
	for _, res := range r.Results {
		detail := res.SkipReason
		if detail == "" {
			detail = res.Detail
		}
		if _, err := fmt.Fprintf(w, "| %s | %d | %s | %s |\n", res.CaseID, res.TierReached, res.Verdict, oneLine(detail)); err != nil {
			return err
		}
	}
	return nil
}

func oneLine(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r == '\n' {
			r = ' '
		}
		out = append(out, r)
	}
	if len(out) > 200 {
		out = append(out[:200], []rune("...")...)
	}
	return string(out)
}
