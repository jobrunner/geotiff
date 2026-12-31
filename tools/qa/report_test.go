package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testSHA = "0123456789abcdef0123456789abcdef01234567"

// validReport returns a report that passes validateReport.
func validReport() Report {
	return Report{
		SchemaVersion: reportSchemaVersion,
		Gate:          "coverage",
		Status:        statusFailed,
		Category:      categoryQualityRegression,
		CommitSHA:     testSHA,
		ToolVersion:   "devel go1.26.0",
		Items:         []Item{{Package: "codec", Reason: "below_baseline", Expected: ">= 80.0 %", Actual: "79.9 %"}},
		Reproduce:     "make coverage",
		Artifacts:     []string{"coverage.out"},
		Complete:      true,
	}
}

// TestReportExamplesRoundTrip validates the documented examples: each
// decodes strictly, passes validation and encodes to the same bytes.
func TestReportExamplesRoundTrip(t *testing.T) {
	files, err := filepath.Glob("testdata/report/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no examples: %v", err)
	}
	var gates []string
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		r, err := decodeReport(data)
		if err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		if filepath.Base(f) != reportFileName(r.Gate) {
			t.Errorf("%s: gate %s belongs in %s", f, r.Gate, reportFileName(r.Gate))
		}
		gates = append(gates, r.Gate)
		got, err := encodeReport(r)
		if err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		if !bytes.Equal(got, data) {
			t.Errorf("%s: does not round-trip:\n%s", f, got)
		}
	}
	for _, g := range defaultExpectedGates {
		if !slices.Contains(gates, g) {
			t.Errorf("no example for gate %s", g)
		}
	}
}

func TestValidateReport(t *testing.T) {
	if err := validateReport(validReport()); err != nil {
		t.Fatalf("valid report rejected: %v", err)
	}
	for name, modify := range map[string]func(r *Report){
		"unknown category":     func(r *Report) { r.Category = "weather" },
		"empty category":       func(r *Report) { r.Category = "" },
		"unknown status":       func(r *Report) { r.Status = "skipped" },
		"schema version 2":     func(r *Report) { r.SchemaVersion = 2 },
		"unknown gate":         func(r *Report) { r.Gate = "lint" },
		"short commit":         func(r *Report) { r.CommitSHA = "0123456" },
		"upper case commit":    func(r *Report) { r.CommitSHA = strings.ToUpper(testSHA) },
		"empty tool version":   func(r *Report) { r.ToolVersion = "" },
		"item without reason":  func(r *Report) { r.Items[0].Reason = "" },
		"item reason not code": func(r *Report) { r.Items[0].Reason = "below the baseline" },
		"negative line":        func(r *Report) { r.Items[0].Line = -1 },
		"nil items":            func(r *Report) { r.Items = nil },
		"nil artifacts":        func(r *Report) { r.Artifacts = nil },
		"empty artifact":       func(r *Report) { r.Artifacts = []string{""} },
		"too many items":       func(r *Report) { r.Items = make([]Item, maxReportItems+1) },
		"field too long":       func(r *Report) { r.Items[0].Actual = strings.Repeat("x", maxReportField+1) },
		"name too long":        func(r *Report) { r.Items[0].Name = strings.Repeat("x", maxReportField+1) },
		"error but complete":   func(r *Report) { r.Status = statusError; r.Category = categoryInfrastructure },
		"pending not mergegate": func(r *Report) {
			r.Status = statusPending
		},
	} {
		r := validReport()
		r.Items = slices.Clone(r.Items)
		modify(&r)
		if err := validateReport(r); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDecodeReportStrict(t *testing.T) {
	data, err := encodeReport(validReport())
	if err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"unknown field":    strings.Replace(string(data), `"gate"`, `"extra": 1, "gate"`, 1),
		"trailing value":   string(data) + "{}",
		"not an object":    "[]",
		"unknown category": strings.Replace(string(data), `"quality_regression"`, `"weather"`, 1),
	} {
		if _, err := decodeReport([]byte(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestReportSecrets checks that a report that contains a token or a key
// is rejected, wherever the text appears. The samples are assembled at run
// time so that no secret scanner flags this file.
func TestReportSecrets(t *testing.T) {
	tail := strings.Repeat("A1b2", 9)
	jwt := "eyJ" + "hbGciOiJIUzI1NiJ9" + ".eyJ" + "zdWIiOiIxIn0" + ".c2ln"
	for _, secret := range []string{
		"ghp_" + tail,
		"gho_" + tail,
		"ghs_" + tail,
		"github_pat_" + tail + "_" + tail,
		"-----BEGIN " + "RSA PRIVATE KEY-----",
		jwt,
	} {
		for field, set := range map[string]func(r *Report, s string){
			"actual":    func(r *Report, s string) { r.Items[0].Actual = "token " + s + " leaked" },
			"file":      func(r *Report, s string) { r.Items[0].File = s },
			"name":      func(r *Report, s string) { r.Items[0].Name = s },
			"reproduce": func(r *Report, s string) { r.Reproduce = "run " + s },
			"artifact":  func(r *Report, s string) { r.Artifacts = []string{s} },
		} {
			r := validReport()
			r.Items = slices.Clone(r.Items)
			set(&r, secret)
			if _, err := encodeReport(r); !errors.Is(err, errReportSecret) {
				t.Errorf("%.10s in %s: encode error %v, want errReportSecret", secret, field, err)
			}
			raw, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := decodeReport(raw); !errors.Is(err, errReportSecret) {
				t.Errorf("%.10s in %s: decode error %v, want errReportSecret", secret, field, err)
			}
		}
	}
	// Words that merely contain the prefixes are not tokens.
	r := validReport()
	r.Items[0].Actual = "highs_value ghp_ gho_x -----END eyJhbGc"
	if _, err := encodeReport(r); err != nil {
		t.Errorf("harmless text rejected: %v", err)
	}
}

func TestToolVersion(t *testing.T) {
	if v := toolVersion(); v == "" || !strings.Contains(v, "go") && v != "devel" {
		t.Errorf("toolVersion() = %q", v)
	}
}

// finishGate runs a gate report through finish with the flags given and
// returns the error and the written report, if any.
func finishGate(t *testing.T, g *gateReport, args []string, gateErr error) (*Report, error) {
	t.Helper()
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	g.register(fs)
	if err := g.parse(fs, args); err != nil {
		t.Fatal(err)
	}
	err := g.finish(gateErr)
	if g.path == "" {
		return nil, err
	}
	data, rerr := os.ReadFile(g.path)
	if rerr != nil {
		t.Fatalf("no report: %v", rerr)
	}
	r, derr := decodeReport(data)
	if derr != nil {
		t.Fatalf("invalid report: %v\n%s", derr, data)
	}
	return &r, err
}

func TestGateReportStatus(t *testing.T) {
	other := errors.New("cannot read " + "input")
	for _, c := range []struct {
		name     string
		gate     string
		err      error
		status   string
		category string
		complete bool
	}{
		{"passed", "coverage", nil, statusPassed, categoryQualityRegression, true},
		{"failed", "coverage", errGate, statusFailed, categoryQualityRegression, true},
		{"error", "coverage", other, statusError, categoryInfrastructure, false},
		{"pending", "mergegate", errPending, statusPending, categoryPolicy, true},
		{"policy failed", "policy", errGate, statusFailed, categoryPolicy, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "r.json")
			cat := categoryQualityRegression
			if c.gate == "mergegate" || c.gate == "policy" {
				cat = categoryPolicy
			}
			g := newGateReport(c.gate, cat, "make x")
			r, err := finishGate(t, g, []string{"-report", path, "-commit", testSHA}, c.err)
			if err != c.err {
				t.Errorf("finish returned %v, want %v", err, c.err)
			}
			if r.Status != c.status || r.Category != c.category || r.Complete != c.complete ||
				r.Gate != c.gate || r.CommitSHA != testSHA || r.ToolVersion == "" || r.SchemaVersion != 1 {
				t.Errorf("%+v", *r)
			}
			if c.err == other && (len(r.Items) != 1 || r.Items[0].Reason != "evaluation_error" || r.Items[0].Actual != other.Error()) {
				t.Errorf("error items %+v", r.Items)
			}
		})
	}
}

func TestGateReportOptional(t *testing.T) {
	g := newGateReport("coverage", categoryQualityRegression, "")
	g.add(Item{Reason: "below_baseline"})
	if r, err := finishGate(t, g, nil, errGate); err != errGate || r != nil {
		t.Errorf("without -report: %v, %v", err, r)
	}
}

func TestGateReportFlags(t *testing.T) {
	for name, args := range map[string][]string{
		"report without commit": {"-report", "r.json"},
		"commit not hex":        {"-report", "r.json", "-commit", "HEAD"},
		"commit without report": {"-commit", testSHA},
	} {
		g := newGateReport("coverage", categoryQualityRegression, "")
		fs := flag.NewFlagSet("x", flag.ContinueOnError)
		g.register(fs)
		if err := g.parse(fs, args); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestGateReportTruncates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.json")
	g := newGateReport("ruleset", categoryPolicy, "")
	for range maxReportItems + 5 {
		g.add(Item{Reason: "ruleset_drift", Actual: strings.Repeat("é", maxReportField)})
	}
	r, _ := finishGate(t, g, []string{"-report", path, "-commit", testSHA}, errGate)
	if len(r.Items) != maxReportItems || r.Complete {
		t.Errorf("%d items, complete %t", len(r.Items), r.Complete)
	}
	if len(r.Items[0].Actual) > maxReportField || !strings.HasSuffix(r.Items[0].Actual, "é") {
		t.Errorf("field not cut at a rune boundary: %d bytes", len(r.Items[0].Actual))
	}
}

// TestGateReportSecretRejected checks that a report with a secret is
// replaced by an error report of category security that does not repeat
// the secret, and that the command fails with an error.
func TestGateReportSecretRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.json")
	secret := "ghp_" + strings.Repeat("Z9", 18)
	g := newGateReport("ruleset", categoryPolicy, "")
	g.add(Item{Reason: "ruleset_drift", Actual: secret})
	r, err := finishGate(t, g, []string{"-report", path, "-commit", testSHA}, nil)
	if err == nil || errors.Is(err, errGate) || !errors.Is(err, errReportSecret) {
		t.Errorf("error %v, want errReportSecret", err)
	}
	if r.Status != statusError || r.Category != categorySecurity || r.Complete {
		t.Errorf("%+v", *r)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), secret) || strings.Contains(err.Error(), secret) {
		t.Error("the secret is repeated")
	}
}

func TestReportCheck(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, r Report) {
		t.Helper()
		data, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cov := validReport()
	write("report-coverage.json", cov)
	pol := validReport()
	pol.Gate, pol.Category = "policy", categoryPolicy
	// Downloaded artifacts land in one directory per artifact.
	write("qa-report-policy/report-policy.json", pol)

	var out bytes.Buffer
	if err := runReportCheck([]string{"-dir", dir, "-expect", "coverage,policy"}, &out); err != nil {
		t.Fatalf("complete set: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := runReportCheck([]string{"-dir", dir, "-expect", "coverage,policy,bench"}, &out); !errors.Is(err, errGate) {
		t.Errorf("missing bench: %v", err)
	}
	if !strings.Contains(out.String(), "FAIL bench: no report") {
		t.Errorf("output %q", out.String())
	}

	// The default set of gates.
	out.Reset()
	if err := runReportCheck([]string{"-dir", dir}, &out); !errors.Is(err, errGate) {
		t.Errorf("default set: %v", err)
	}
	if err := runReportCheck([]string{"-dir", "testdata/report"}, &out); err != nil {
		t.Errorf("examples: %v", err)
	}

	bad := validReport()
	bad.Category = "weather"
	write("report-bench.json", bad)
	out.Reset()
	if err := runReportCheck([]string{"-dir", dir, "-expect", "coverage,policy,bench"}, &out); !errors.Is(err, errGate) {
		t.Errorf("invalid bench: %v", err)
	}
	if !strings.Contains(out.String(), "report-bench.json: invalid") {
		t.Errorf("output %q", out.String())
	}

	// A report under the wrong name.
	misnamed := validReport()
	misnamed.Gate = "select"
	write("report-bench.json", misnamed)
	out.Reset()
	if err := runReportCheck([]string{"-dir", dir, "-expect", "bench"}, &out); !errors.Is(err, errGate) {
		t.Errorf("misnamed report: %v", err)
	}

	for name, args := range map[string][]string{
		"no dir":       {"-expect", "coverage"},
		"unknown gate": {"-dir", dir, "-expect", "lint"},
		"missing dir":  {"-dir", filepath.Join(dir, "none"), "-expect", "coverage"},
		"empty expect": {"-dir", dir, "-expect", ""},
		"extra":        {"-dir", dir, "x"},
	} {
		if err := runReportCheck(args, &out); err == nil || errors.Is(err, errGate) {
			t.Errorf("%s: error %v, want a usage error", name, err)
		}
	}
}

// TestReportCheckOwnReport checks that qa report check writes a report of
// its own with the category infrastructure when reports are missing.
func TestReportCheckOwnReport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "check.json")
	var out bytes.Buffer
	err := runReportCheck([]string{"-dir", t.TempDir(), "-expect", "coverage", "-report", path, "-commit", testSHA}, &out)
	if !errors.Is(err, errGate) {
		t.Fatalf("error %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := decodeReport(data)
	if err != nil {
		t.Fatal(err)
	}
	if r.Gate != "report" || r.Status != statusFailed || r.Category != categoryInfrastructure ||
		len(r.Items) != 1 || r.Items[0].Reason != "report_missing" || r.Items[0].Expected != reportFileName("coverage") {
		t.Errorf("%+v", r)
	}
}

// TestReportSchemaDoc checks that the example in docs/qa-report-schema.md
// is the coverage example of testdata/report and that the document names
// every gate, status and category.
func TestReportSchemaDoc(t *testing.T) {
	doc, err := os.ReadFile("../../docs/qa-report-schema.md")
	if err != nil {
		t.Fatal(err)
	}
	example, err := os.ReadFile("testdata/report/report-coverage.json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), "```json\n"+string(example)+"```\n") {
		t.Error("the example in docs/qa-report-schema.md differs from testdata/report/report-coverage.json")
	}
	for _, names := range [][]string{reportGates, reportStatuses, reportCategories} {
		for _, n := range names {
			if !strings.Contains(string(doc), "`"+n+"`") {
				t.Errorf("docs/qa-report-schema.md does not name %q", n)
			}
		}
	}
}

// TestGateReportKeepsGateResult checks that a rejected or unwritable
// report keeps the result of the gate in the message and exits with
// status 2, not 1.
func TestGateReportKeepsGateResult(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.json")
	g := newGateReport("ruleset", categoryPolicy, "")
	g.add(Item{Reason: "ruleset_drift", Actual: "ghp_" + strings.Repeat("Q7", 18)})
	_, err := finishGate(t, g, []string{"-report", path, "-commit", testSHA}, errGate)
	if errors.Is(err, errGate) || !errors.Is(err, errReportSecret) || !strings.Contains(err.Error(), errGate.Error()) {
		t.Errorf("rejected report: error %v", err)
	}

	original := errors.New("cannot parse the " + "input")
	g = newGateReport("coverage", categoryQualityRegression, "")
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	g.register(fs)
	if err := g.parse(fs, []string{"-report", filepath.Join(t.TempDir(), "none", "r.json"), "-commit", testSHA}); err != nil {
		t.Fatal(err)
	}
	err = g.finish(original)
	if err == nil || errors.Is(err, original) || !strings.Contains(err.Error(), original.Error()) {
		t.Errorf("unwritable report: error %v", err)
	}
	if err := g.finish(errGate); err == nil || errors.Is(err, errGate) || !strings.Contains(err.Error(), errGate.Error()) {
		t.Errorf("unwritable report of a failed gate: error %v", err)
	}
}

// TestDecodeReportEscapedSecret checks that qa report check sees a secret
// hidden behind JSON escapes.
func TestDecodeReportEscapedSecret(t *testing.T) {
	data, err := encodeReport(validReport())
	if err != nil {
		t.Fatal(err)
	}
	escaped := `\u0067hp_` + strings.Repeat("Q7", 18)
	bad := strings.Replace(string(data), `"79.9 %"`, `"`+escaped+`"`, 1)
	if bad == string(data) || strings.Contains(bad, "ghp_") || !strings.Contains(bad, `\u0067hp_`) {
		t.Fatal("the report does not carry the token as a JSON escape")
	}
	if _, err := decodeReport([]byte(bad)); !errors.Is(err, errReportSecret) {
		t.Errorf("escaped token: error %v, want errReportSecret", err)
	}
}
