// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

// Command conformance runs Terraform provider conformance cases offline or
// against live OCM.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/terraform-redhat/terraform-provider-rhcs/conformance"
)

func main() {
	os.Exit(runMain(os.Args[1:], os.Stdout, os.Stderr))
}

func runMain(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return usage(stderr)
	}
	switch args[0] {
	case "run":
		return cmdRun(args[1:], stdout, stderr)
	case "schema":
		return cmdSchema(args[1:], stdout, stderr)
	case "report":
		return cmdReport(args[1:], stdout, stderr)
	case "baseline":
		return cmdBaseline(args[1:], stdout, stderr)
	case "upgrade":
		return cmdUpgrade(args[1:], stdout, stderr)
	case "record":
		return cmdRecord(args[1:], stdout, stderr)
	default:
		return usage(stderr)
	}
}

func usage(w io.Writer) int {
	fmt.Fprint(w, `usage: conformance <command> [flags]

commands:
  run       --cases DIR --tier N [--provider local|registry] [--version V]
            [--case ID] [--out DIR] [--terraform BIN]
  schema    --baseline V --candidate local|V [--out DIR]
  report    --in results.json [--format json|junit|markdown]
  baseline  --version V [--cases DIR] [--corpus DIR]
  record    --case ID --out PATH [--ocm-url URL] [--ocm-token T] [--cluster-id ID]
  upgrade   --from V [--candidate local|V] [--cases DIR] [--corpus DIR] [--out DIR]

exit codes: 0 all pass/skip/no-baseline, 1 any failure or drift, 2 usage error
`)
	return 2
}

type sourceFlag struct {
	kind    string
	version string
}

func (s sourceFlag) source() (conformance.Source, error) {
	switch s.kind {
	case "local":
		return conformance.Source{Kind: conformance.Local}, nil
	case "registry":
		if s.version == "" {
			return conformance.Source{}, fmt.Errorf("--version is required for --provider=registry")
		}
		return conformance.Source{Kind: conformance.Registry, Version: s.version}, nil
	default:
		return conformance.Source{}, fmt.Errorf("unknown --provider %q, use local or registry", s.kind)
	}
}

func cmdRun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cases := fs.String("cases", "conformance/cases", "case directory")
	tier := fs.Int("tier", 1, "highest tier to execute")
	provider := fs.String("provider", "local", "provider source: local or registry")
	version := fs.String("version", "", "provider version, for --provider=registry")
	only := fs.String("case", "", "run only this case id")
	out := fs.String("out", "", "write results.json, results.xml and results.md here")
	tfBin := fs.String("terraform", "", "terraform binary (default: from PATH)")
	ocmURL := fs.String("ocm-url", envOr("OCM_URL", "https://api.openshift.com"), "OCM API URL (tier 3)")
	ocmToken := fs.String("ocm-token", os.Getenv("OCM_TOKEN"), "OCM token (tier 3)")
	clusterID := fs.String("cluster-id", os.Getenv("RHCS_CLUSTER_ID"), "real cluster id (tier 3)")
	cassetteDir := fs.String("cassette-dir", "conformance/cassettes", "directory of recorded cassettes (tier 2)")
	cassetteMaxAge := fs.Duration("cassette-max-age", 30*24*time.Hour, "fail tier 2 when a cassette is older than this")
	labelFilter := fs.String("label-filter", "", "ginkgo label filter (tier 4)")
	ginkgoBin := fs.String("ginkgo", "", "ginkgo binary (tier 4)")
	e2eDir := fs.String("e2e-dir", "tests/e2e", "e2e directory (tier 4)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	src, err := sourceFlag{*provider, *version}.source()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if *tier < 0 || *tier > 4 {
		fmt.Fprintln(stderr, "--tier must be 0..4")
		return 2
	}
	cfg := conformance.Config{
		CasesDir:        *cases,
		Source:          src,
		Tier:            *tier,
		Only:            *only,
		OutDir:          *out,
		ProviderVersion: src.Label(),
		TerraformBin:    *tfBin,
		CassetteDir:     *cassetteDir,
		CassetteMaxAge:  *cassetteMaxAge,
		OCMURL:          *ocmURL,
		OCMToken:        *ocmToken,
		ClusterID:       *clusterID,
		LabelFilter:     *labelFilter,
		GinkgoBin:       *ginkgoBin,
		E2EDir:          *e2eDir,
	}
	var report conformance.Report
	switch *tier {
	case 3:
		report, err = conformance.RunLive(cfg)
	case 4:
		report, err = conformance.RunCluster(cfg)
	default:
		report, err = conformance.Run(cfg)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := writeReports(report, *out, stdout); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return verdictCode(report)
}

func cmdSchema(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("schema", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseline := fs.String("baseline", "", "released version to compare against")
	candidate := fs.String("candidate", "local", "candidate source: local or a version")
	out := fs.String("out", "", "write schema-report.json and schema.diff here")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *baseline == "" || *candidate == "" {
		fmt.Fprintln(stderr, "schema requires --baseline and --candidate")
		return 2
	}
	baseSource := conformance.Source{Kind: conformance.Registry, Version: *baseline}
	candSource := conformance.Source{Kind: conformance.Registry, Version: *candidate}
	if *candidate == "local" {
		candSource = conformance.Source{Kind: conformance.Local}
	}
	baseRaw, err := dumpSchema(baseSource)
	if err != nil {
		fmt.Fprintf(stderr, "baseline %s: %v\n", *baseline, err)
		return 1
	}
	candRaw, err := dumpSchema(candSource)
	if err != nil {
		fmt.Fprintf(stderr, "candidate: %v\n", err)
		return 1
	}
	changes := conformance.DiffSchema(conformance.NormalizeSchema(baseRaw), conformance.NormalizeSchema(candRaw))
	breaking := 0
	for _, change := range changes {
		if change.Breaking() {
			breaking++
		}
	}
	if err := conformance.WriteSchemaDiff(stdout, changes); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "\n%d changes, %d breaking\n", len(changes), breaking)
	if *out != "" {
		if err := os.MkdirAll(*out, 0o755); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		data, err := json.MarshalIndent(changes, "", "  ")
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if err := os.WriteFile(filepath.Join(*out, "schema-report.json"), data, 0o644); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		file, err := os.Create(filepath.Join(*out, "schema.diff"))
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		defer file.Close()
		if err := conformance.WriteSchemaDiff(file, changes); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	if breaking > 0 {
		return 1
	}
	return 0
}

func dumpSchema(src conformance.Source) (map[string]any, error) {
	runner, err := conformance.NewRunner("", src)
	if err != nil {
		return nil, err
	}
	defer runner.Close()
	if err := runner.WriteConfig(fmt.Sprintf(`terraform {
  %s
}
`, src.RequiredProviders()), ""); err != nil {
		return nil, err
	}
	if _, err := runner.Init(false); err != nil {
		return nil, err
	}
	return runner.Schema()
}

func cmdReport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.SetOutput(stderr)
	in := fs.String("in", "", "results.json written by run")
	format := fs.String("format", "markdown", "json, junit or markdown")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *in == "" {
		fmt.Fprintln(stderr, "report requires --in")
		return 2
	}
	data, err := os.ReadFile(*in)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	var report conformance.Report
	if err := json.Unmarshal(data, &report); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	switch *format {
	case "json":
		err = report.WriteJSON(stdout)
	case "junit":
		err = report.WriteJUnit(stdout)
	case "markdown":
		err = report.WriteMarkdown(stdout)
	default:
		fmt.Fprintf(stderr, "unknown --format %q\n", *format)
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return verdictCode(report)
}

func cmdBaseline(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("baseline", flag.ContinueOnError)
	fs.SetOutput(stderr)
	version := fs.String("version", "", "released provider version to record")
	cases := fs.String("cases", "conformance/cases", "case directory")
	corpus := fs.String("corpus", "conformance/corpus", "corpus directory")
	only := fs.String("case", "", "record only this case id")
	out := fs.String("out", "", "write reports here")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *version == "" {
		fmt.Fprintln(stderr, "baseline requires --version")
		return 2
	}
	report, err := conformance.Baseline(conformance.Config{
		CasesDir:  *cases,
		CorpusDir: *corpus,
		Only:      *only,
		Tier:      1,
	}, *version)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := writeReports(report, *out, stdout); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return verdictCode(report)
}

func cmdUpgrade(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("upgrade", flag.ContinueOnError)
	fs.SetOutput(stderr)
	from := fs.String("from", "", "baseline version to upgrade from")
	candidate := fs.String("candidate", "local", "candidate source: local or a version")
	cases := fs.String("cases", "conformance/cases", "case directory")
	corpus := fs.String("corpus", "conformance/corpus", "corpus directory")
	only := fs.String("case", "", "check only this case id")
	out := fs.String("out", "", "write reports here")
	tfBin := fs.String("terraform", "", "terraform binary (default: from PATH)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *from == "" {
		fmt.Fprintln(stderr, "upgrade requires --from")
		return 2
	}
	src := conformance.Source{Kind: conformance.Registry, Version: *candidate}
	if *candidate == "local" {
		src = conformance.Source{Kind: conformance.Local}
	}
	results := conformance.Upgrade(conformance.Config{
		CasesDir:        *cases,
		CorpusDir:       *corpus,
		Source:          src,
		Tier:            1,
		Only:            *only,
		ProviderVersion: src.Label(),
		TerraformBin:    *tfBin,
	}, *from)
	report := conformance.Report{ProviderVersion: src.Label(), Started: time.Now().UTC(), Results: results}
	if err := writeReports(report, *out, stdout); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return verdictCode(report)
}

func writeReports(report conformance.Report, out string, stdout io.Writer) error {
	if out == "" {
		return report.WriteMarkdown(stdout)
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	files := map[string]func(io.Writer) error{
		"results.json": report.WriteJSON,
		"results.xml":  report.WriteJUnit,
		"results.md":   report.WriteMarkdown,
	}
	for name, write := range files {
		file, err := os.Create(filepath.Join(out, name))
		if err != nil {
			return err
		}
		if err := write(file); err != nil {
			file.Close()
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
	}
	return report.WriteMarkdown(stdout)
}

func verdictCode(report conformance.Report) int {
	for _, result := range report.Results {
		switch result.Verdict {
		case conformance.Pass, conformance.Skip, conformance.NoBaseline, conformance.Volatile:
		default:
			return 1
		}
	}
	return 0
}

func cmdRecord(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("record", flag.ContinueOnError)
	fs.SetOutput(stderr)
	caseID := fs.String("case", "", "case id to record")
	out := fs.String("out", "", "cassette path to write")
	cases := fs.String("cases", "conformance/cases", "case directory")
	ocmURL := fs.String("ocm-url", envOr("OCM_URL", "https://api.openshift.com"), "OCM API URL")
	ocmToken := fs.String("ocm-token", os.Getenv("OCM_TOKEN"), "OCM access token")
	clusterID := fs.String("cluster-id", os.Getenv("RHCS_CLUSTER_ID"), "real cluster id")
	tfBin := fs.String("terraform", "", "terraform binary (default: from PATH)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *caseID == "" || *out == "" {
		fmt.Fprintln(stderr, "record requires --case and --out")
		return 2
	}
	c, err := (conformance.Loader{Dir: *cases}).LoadOne(*caseID)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	cfg := conformance.Config{
		CasesDir:        *cases,
		Source:          conformance.Source{Kind: conformance.Local},
		Tier:            4,
		ProviderVersion: "dev",
		TerraformBin:    *tfBin,
		OCMURL:          *ocmURL,
		OCMToken:        *ocmToken,
		ClusterID:       *clusterID,
	}
	if err := conformance.RecordCassette(cfg, c, *out); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "recorded %s to %s\n", *caseID, *out)
	return 0
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
