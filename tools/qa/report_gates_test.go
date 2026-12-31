package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// readGateReport reads and validates the report at path.
func readGateReport(t *testing.T, path string) Report {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no report: %v", err)
	}
	r, err := decodeReport(data)
	if err != nil {
		t.Fatalf("invalid report: %v\n%s", err, data)
	}
	return r
}

// wantReport checks gate, status and category of the report at path and
// returns it.
func wantReport(t *testing.T, path, gate, status, category string) Report {
	t.Helper()
	r := readGateReport(t, path)
	if r.Gate != gate || r.Status != status || r.Category != category || r.CommitSHA != testSHA {
		t.Errorf("report %s %s %s %s, want %s %s %s %s", r.Gate, r.Status, r.Category, r.CommitSHA, gate, status, category, testSHA)
	}
	return r
}

func reasons(r Report) []string {
	var out []string
	for _, it := range r.Items {
		out = append(out, it.Reason)
	}
	return out
}

// writeFiles writes name/content pairs to dir and returns the paths.
func writeFiles(t *testing.T, dir string, pairs ...string) []string {
	t.Helper()
	var out []string
	for i := 0; i < len(pairs); i += 2 {
		p := filepath.Join(dir, pairs[i])
		if err := os.WriteFile(p, []byte(pairs[i+1]), 0o600); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func TestCoverageReport(t *testing.T) {
	dir := t.TempDir()
	f := writeFiles(t, dir,
		"cover.out", "mode: set\ngithub.com/jobrunner/geotiff/codec/x.go:1.1,2.2 10 0\ngithub.com/jobrunner/geotiff/codec/x.go:3.1,4.2 10 1\n",
		"coverage.txt", "codec 80\n")
	rp := filepath.Join(dir, "report.json")
	args := []string{"-profile", f[0], "-baseline", f[1], "-report", rp, "-commit", testSHA}
	if err := runCoverage(args); err != errGate {
		t.Fatalf("error %v", err)
	}
	r := wantReport(t, rp, "coverage", statusFailed, categoryQualityRegression)
	if len(r.Items) != 1 || r.Items[0] != (Item{Package: "codec", Reason: "below_baseline", Expected: ">= 80.0 %", Actual: "50.0 %"}) {
		t.Errorf("items %+v", r.Items)
	}
	if r.Reproduce != "make coverage" || !slices.Equal(r.Artifacts, []string{"cover.out"}) || !r.Complete {
		t.Errorf("%+v", r)
	}

	if err := runCoverage([]string{"-profile", filepath.Join(dir, "none"), "-baseline", f[1], "-report", rp, "-commit", testSHA}); err == nil || errors.Is(err, errGate) {
		t.Fatalf("missing profile: error %v", err)
	}
	if r := wantReport(t, rp, "coverage", statusError, categoryInfrastructure); len(r.Artifacts) != 0 {
		t.Errorf("unread profile recorded: %q", r.Artifacts)
	}

	// The reasons of the other coverage failures.
	writeFiles(t, dir, "coverage.txt", "codec 40\ncrs 50\n")
	args = []string{"-profile", f[0], "-baseline", f[1], "-packages", "github.com/jobrunner/geotiff/codec github.com/jobrunner/geotiff/tile",
		"-tested", "github.com/jobrunner/geotiff/sidecar", "-report", rp, "-commit", testSHA}
	if err := runCoverage(args); err != errGate {
		t.Fatalf("error %v", err)
	}
	r = wantReport(t, rp, "coverage", statusFailed, categoryQualityRegression)
	if got := reasons(r); !slices.Equal(got, []string{"not_measured", "missing_from_baseline", "no_tests"}) {
		t.Errorf("reasons %q", got)
	}
}

func TestBenchReport(t *testing.T) {
	dir := t.TempDir()
	f := writeFiles(t, dir,
		"bench.txt", "bytes-tolerance-pct 1\ntime-tolerance-pct 12\n",
		"base.txt", "pkg: example.org/p\nBenchmarkX-2  10  100 ns/op  0 B/op  0 allocs/op\n",
		"head.txt", "pkg: example.org/p\nBenchmarkX-2  10  100 ns/op  0 B/op  2 allocs/op\n",
		"empty.txt", "")
	rp := filepath.Join(dir, "report.json")
	if err := runBench([]string{"-config", f[0], "-base", f[1], "-head", f[2], "-report", rp, "-commit", testSHA}); err != errGate {
		t.Fatalf("error %v", err)
	}
	r := wantReport(t, rp, "bench", statusFailed, categoryQualityRegression)
	if len(r.Items) != 1 || r.Items[0] != (Item{Name: "example.org/p/BenchmarkX", Reason: "allocs_increased", Expected: "allocs/op <= 0", Actual: "allocs/op 2"}) {
		t.Errorf("items %+v", r.Items)
	}
	if !slices.Equal(r.Artifacts, []string{"base.txt", "head.txt"}) {
		t.Errorf("artifacts %q", r.Artifacts)
	}
	if err := runBench([]string{"-config", f[0], "-base", f[1], "-head", f[1], "-report", rp, "-commit", testSHA}); err != nil {
		t.Fatalf("error %v", err)
	}
	wantReport(t, rp, "bench", statusPassed, categoryQualityRegression)
	if err := runBench([]string{"-config", f[0], "-base", f[3], "-head", f[1], "-report", rp, "-commit", testSHA}); err == nil || errors.Is(err, errGate) {
		t.Fatalf("empty base: error %v", err)
	}
	if r := wantReport(t, rp, "bench", statusError, categoryInfrastructure); len(r.Artifacts) != 0 {
		t.Errorf("unread inputs recorded: %q", r.Artifacts)
	}
}

func TestMutationReport(t *testing.T) {
	dir := t.TempDir()
	f := writeFiles(t, dir, "mutation.txt", "codec 82 58\n")
	rp := filepath.Join(dir, "report.json")
	if err := runMutation([]string{"-baseline", f[0], "-reports", t.TempDir(), "-sha", testSHA, "-margin", "0", "-report", rp, "-commit", testSHA}); err != nil {
		t.Fatal(err)
	}
	// A missing measurement of the current run is an infrastructure
	// failure: the gate passes, its report is incomplete.
	r := wantReport(t, rp, "mutation", statusPassed, categoryInfrastructure)
	want := Item{Package: "codec", Reason: "no_report", Expected: "a complete measurement of " + testSHA + " in mutation-codec.json", Actual: "no report, floors unchanged"}
	if r.Complete || len(r.Items) != 1 || r.Items[0] != want {
		t.Errorf("complete %v, items %+v", r.Complete, r.Items)
	}
	if err := runMutation([]string{"-baseline", f[0], "-reports", t.TempDir(), "-sha", testSHA, "-report", rp, "-commit", testSHA}); err == nil {
		t.Fatal("missing margin accepted")
	}
	wantReport(t, rp, "mutation", statusError, categoryInfrastructure)
}

func TestListedReport(t *testing.T) {
	dir := t.TempDir()
	f := writeFiles(t, dir, "mutation.txt", "codec 82 58\n")
	rp := filepath.Join(dir, "report.json")
	err := runListed([]string{"-baseline", f[0], "-packages", "github.com/jobrunner/geotiff/codec github.com/jobrunner/geotiff/crs", "-report", rp, "-commit", testSHA})
	if err != errGate {
		t.Fatalf("error %v", err)
	}
	r := wantReport(t, rp, "listed", statusFailed, categoryQualityRegression)
	if len(r.Items) != 1 || r.Items[0] != (Item{Package: "crs", Reason: "floors_missing", Expected: "an entry in mutation.txt"}) {
		t.Errorf("items %+v", r.Items)
	}
}

func TestSelectReport(t *testing.T) {
	dir := t.TempDir()
	f := writeFiles(t, dir, "changes.z", "M\x00a/a.go\x00", "rules.txt", "", "mutation.txt", "a 80 70\n")
	rp, out := filepath.Join(dir, "report.json"), filepath.Join(dir, "selection.json")
	args := []string{"-changes", f[0], "-rules", f[1], "-baseline", f[2], "-module", "testdata/select", "-out", out, "-report", rp, "-commit", testSHA}
	if err := runSelect(args); err != nil {
		t.Fatal(err)
	}
	r := wantReport(t, rp, "select", statusPassed, categoryQualityRegression)
	if !slices.Equal(r.Artifacts, []string{"selection.json"}) || r.Reproduce != "make mutation-changed" {
		t.Errorf("%+v", r)
	}
	args[1] = filepath.Join(dir, "none")
	if err := runSelect(args); err == nil {
		t.Fatal("missing changes accepted")
	}
	if r := wantReport(t, rp, "select", statusError, categoryInfrastructure); len(r.Artifacts) != 0 {
		t.Errorf("unwritten selection recorded: %q", r.Artifacts)
	}
	args[1], args[9] = f[0], ""
	if err := runSelect(args); err == nil {
		t.Fatal("empty -out accepted")
	}
	if r := wantReport(t, rp, "select", statusError, categoryInfrastructure); len(r.Artifacts) != 0 {
		t.Errorf("empty name recorded: %q", r.Artifacts)
	}
}

func TestReportArtifactNames(t *testing.T) {
	g := newGateReport("select", categoryQualityRegression, "")
	g.artifact("", ".", string(filepath.Separator), filepath.Base(""), "selection.json")
	if !slices.Equal(g.rep.Artifacts, []string{"selection.json"}) {
		t.Errorf("artifacts %q", g.rep.Artifacts)
	}
}

func TestRulesetReport(t *testing.T) {
	rp := filepath.Join(t.TempDir(), "report.json")
	var out bytes.Buffer
	args := []string{"-want", wantFixture, "-got", "testdata/ruleset/got.json", "-history", "testdata/ruleset/history.json", "-report", rp, "-commit", testSHA}
	if err := runRuleset(args, &out); err != errGate {
		t.Fatalf("error %v", err)
	}
	r := wantReport(t, rp, "ruleset", statusFailed, categoryPolicy)
	if len(r.Items) != 16 || r.Items[0] != (Item{Reason: "ruleset_drift", Actual: "check SBOM not bound to integration 15368"}) {
		t.Errorf("items %+v", r.Items)
	}
	args[3] = "testdata/ruleset/live.json"
	if err := runRuleset(args, &out); err != nil {
		t.Fatal(err)
	}
	wantReport(t, rp, "ruleset", statusPassed, categoryPolicy)
	args[3] = "nonexistent.json"
	if err := runRuleset(args, &out); err == nil || errors.Is(err, errGate) {
		t.Fatalf("error %v", err)
	}
	wantReport(t, rp, "ruleset", statusError, categoryInfrastructure)
}

func TestBreakingReport(t *testing.T) {
	dir := t.TempDir()
	rp := filepath.Join(dir, "report.json")
	for _, c := range []struct {
		msgs   string
		err    error
		status string
	}{
		{"fix: x\x00feat!: y\x00", nil, statusPassed},
		{"fix: x\x00", errGate, statusFailed},
	} {
		in := writeFiles(t, dir, "msgs", c.msgs)[0]
		f, err := os.Open(in)
		if err != nil {
			t.Fatal(err)
		}
		stdin := os.Stdin
		os.Stdin = f
		err = runBreaking([]string{"-report", rp, "-commit", testSHA})
		os.Stdin = stdin
		_ = f.Close()
		if err != c.err {
			t.Fatalf("error %v, want %v", err, c.err)
		}
		r := wantReport(t, rp, "breaking", c.status, categoryPolicy)
		if c.err != nil && (len(r.Items) != 1 || r.Items[0].Reason != "breaking_marker_missing") {
			t.Errorf("items %+v", r.Items)
		}
	}
}

// TestMergeGateReport checks the status and category of the merge gate
// report: a failed job is a policy failure, a missing job an
// infrastructure failure, and an undecided gate is pending.
func TestMergeGateReport(t *testing.T) {
	expect := "../../.github/policy/required-checks.txt"
	for _, c := range []struct {
		name     string
		modify   func(g *gateInputs)
		wantErr  error
		status   string
		category string
		reason   string
	}{
		{"success", nil, nil, statusPassed, categoryPolicy, ""},
		{"failure", func(g *gateInputs) { g.jobs[0].Conclusion = "failure" }, errGate, statusFailed, categoryPolicy, "check_failed"},
		{"missing job", func(g *gateInputs) { g.dropJob(ciPR, "coverage") }, errGate, statusFailed, categoryInfrastructure, "job_missing"},
		{"missing and failed", func(g *gateInputs) {
			g.dropJob(ciPR, "coverage")
			g.jobs[0].Conclusion = "failure"
		}, errGate, statusFailed, categoryPolicy, ""},
		{"pending", func(g *gateInputs) { g.checks = nil }, errPending, statusPending, categoryPolicy, "check_pending"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := loadGateInputs(t)
			if c.modify != nil {
				c.modify(&g)
			}
			runs, jobs, checks := writeGateInputs(t, t.TempDir(), g)
			rp := filepath.Join(t.TempDir(), "report.json")
			var out bytes.Buffer
			err := runMergeGate([]string{"-expect", expect, "-head", mgHead, "-runs", runs, "-jobs", jobs, "-checks", checks,
				"-controller-app", "6026593", "-report", rp, "-commit", mgHead}, &out)
			if !errors.Is(err, c.wantErr) || (c.wantErr == nil && err != nil) {
				t.Fatalf("error %v, want %v", err, c.wantErr)
			}
			r := readGateReport(t, rp)
			if r.Gate != "mergegate" || r.Status != c.status || r.Category != c.category || r.CommitSHA != mgHead {
				t.Errorf("%+v", r)
			}
			if c.reason != "" && !slices.Contains(reasons(r), c.reason) {
				t.Errorf("reasons %q lack %s", reasons(r), c.reason)
			}
			if c.status == statusPassed && len(r.Items) != 0 {
				t.Errorf("items %+v", r.Items)
			}
			for _, it := range r.Items {
				if it.Name == "" || it.Expected != "success" || strings.HasPrefix(it.Actual, it.Name) {
					t.Errorf("item %+v", it)
				}
			}
		})
	}

	// The report names the evaluated head commit.
	g := loadGateInputs(t)
	runs, jobs, checks := writeGateInputs(t, t.TempDir(), g)
	var out bytes.Buffer
	err := runMergeGate([]string{"-expect", expect, "-head", mgHead, "-runs", runs, "-jobs", jobs, "-checks", checks,
		"-controller-app", "6026593", "-report", filepath.Join(t.TempDir(), "r.json"), "-commit", testSHA}, &out)
	if err == nil || errors.Is(err, errGate) || !strings.Contains(err.Error(), "-commit") {
		t.Errorf("commit other than head: error %v", err)
	}
}
