package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"unicode/utf8"
)

// Report is the machine-readable result of one gate run, written with
// -report FILE. docs/qa-report-schema.md describes the schema; version 1
// is the only one.
type Report struct {
	SchemaVersion int      `json:"schema_version"`
	Gate          string   `json:"gate"`
	Mode          string   `json:"mode,omitempty"`
	Status        string   `json:"status"`
	Category      string   `json:"category"`
	CommitSHA     string   `json:"commit_sha"`
	ToolVersion   string   `json:"tool_version"`
	Items         []Item   `json:"items"`
	Reproduce     string   `json:"reproduce"`
	Artifacts     []string `json:"artifacts"`
	Complete      bool     `json:"complete"`
}

// Item is one finding of a gate: a violation, a pending check or an
// evaluation error. Name identifies a check, benchmark or mutant. Reason
// is a lower-case code; the other fields are optional. Name, File,
// Expected and Actual can quote paths and content of a pull request, logs
// and API responses and are untrusted data.
type Item struct {
	Package  string `json:"package,omitempty"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Name     string `json:"name,omitempty"`
	Reason   string `json:"reason"`
	Expected string `json:"expected,omitempty"`
	Actual   string `json:"actual,omitempty"`
}

const reportSchemaVersion = 1

// Statuses of a report. pending is reserved for qa mergegate, which exits
// with status 3 while a required check has not completed.
const (
	statusPassed  = "passed"
	statusFailed  = "failed"
	statusError   = "error"
	statusPending = "pending"
)

// Categories of a report.
const (
	categoryCode              = "code"
	categoryQualityRegression = "quality_regression"
	categoryInfrastructure    = "infrastructure"
	categoryFlaky             = "flaky"
	categoryPolicy            = "policy"
	categorySecurity          = "security"
)

var (
	reportStatuses   = []string{statusPassed, statusFailed, statusError, statusPending}
	reportCategories = []string{categoryCode, categoryQualityRegression, categoryInfrastructure, categoryFlaky, categoryPolicy, categorySecurity}
	// reportGates are the gates that write reports: the commands of qa,
	// with "report" for qa report check, "mutdiff" for qa mutation-diff,
	// "architecture" for qa imports and "platform" for qa skips.
	reportGates = []string{"architecture", "bench", "breaking", "coverage", "differential", "fuzz", "listed", "mergegate", "mutation", "mutdiff", "platform", "policy", "report", "ruleset", "select"}
	// defaultExpectedGates are the reports that qa report check expects
	// without -expect: the gates whose reports CI uploads.
	defaultExpectedGates = []string{"policy", "mergegate", "select", "coverage", "bench", "mutation", "mutdiff", "ruleset", "fuzz", "differential", "architecture"}
)

// Limits that keep a report small. A gate with more items, or a longer
// field, is cut and the report marked incomplete.
const (
	maxReportItems = 200
	maxReportField = 2048
)

var (
	// errReportSecret reports that a report contains text that looks like
	// a token or a private key. The message never repeats the text.
	errReportSecret = errors.New("report contains a secret pattern")

	reasonRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	// secretRE matches GitHub tokens, fine-grained personal access tokens,
	// PEM blocks and JSON Web Tokens. A token needs a tail of at least 20
	// characters, so that words such as "highs_value" do not match.
	secretRE = regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|-----BEGIN|eyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.`)
)

// reportFileName is the name of the report file of gate, which qa report
// check looks for.
func reportFileName(gate string) string { return "report-" + gate + ".json" }

// validateReport checks the fields of r against schema version 1. It does
// not look for secrets; encodeReport and decodeReport do.
func validateReport(r Report) error {
	switch {
	case r.SchemaVersion != reportSchemaVersion:
		return fmt.Errorf("schema_version %d, want %d", r.SchemaVersion, reportSchemaVersion)
	case !slices.Contains(reportGates, r.Gate):
		return fmt.Errorf("unknown gate %q", r.Gate)
	case !slices.Contains(reportStatuses, r.Status):
		return fmt.Errorf("unknown status %q", r.Status)
	case r.Status == statusPending && r.Gate != "mergegate":
		return fmt.Errorf("status pending is reserved for the gate mergegate, not %s", r.Gate)
	case !slices.Contains(reportCategories, r.Category):
		return fmt.Errorf("unknown category %q", r.Category)
	case !hexRE.MatchString(r.CommitSHA):
		return errors.New("commit_sha is not a full lowercase hex commit id")
	case r.ToolVersion == "":
		return errors.New("tool_version is empty")
	case r.Items == nil:
		return errors.New("items is missing")
	case r.Artifacts == nil:
		return errors.New("artifacts is missing")
	case len(r.Items) > maxReportItems:
		return fmt.Errorf("%d items, at most %d", len(r.Items), maxReportItems)
	case r.Status == statusError && r.Complete:
		return errors.New("a report with status error is not complete")
	case r.Mode != "" && (r.Gate != "differential" || r.Mode != "external"):
		return fmt.Errorf("mode %q is not a mode of the gate %s", r.Mode, r.Gate)
	}
	fields := []string{r.ToolVersion, r.Reproduce}
	for i, it := range r.Items {
		if !reasonRE.MatchString(it.Reason) {
			return fmt.Errorf("item %d: reason %q is not a lower-case code", i, it.Reason)
		}
		if it.Line < 0 {
			return fmt.Errorf("item %d: negative line", i)
		}
		fields = append(fields, it.Package, it.File, it.Name, it.Expected, it.Actual)
	}
	for _, a := range r.Artifacts {
		if a == "" {
			return errors.New("an artifact name is empty")
		}
		fields = append(fields, a)
	}
	for _, f := range fields {
		if len(f) > maxReportField {
			return fmt.Errorf("a field has %d bytes, at most %d", len(f), maxReportField)
		}
	}
	return nil
}

// encodeReport validates r and returns it as indented JSON with a final
// newline. HTML characters are not escaped.
func encodeReport(r Report) ([]byte, error) {
	if err := validateReport(r); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(r); err != nil {
		return nil, err
	}
	if secretRE.Match(b.Bytes()) {
		return nil, errReportSecret
	}
	return b.Bytes(), nil
}

// decodeReport parses and validates one report. Unknown fields and
// trailing data are errors.
func decodeReport(data []byte) (Report, error) {
	var r Report
	if secretRE.Match(data) {
		return r, errReportSecret
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return r, errors.New("trailing data after the report")
	}
	if err := validateReport(r); err != nil {
		return r, err
	}
	// A secret can hide behind JSON escapes such as \u0067hp_; the decoded
	// strings are scanned in their plain form.
	plain, err := json.Marshal(r)
	if err != nil {
		return r, err
	}
	if secretRE.Match(plain) {
		return r, errReportSecret
	}
	return r, nil
}

// toolVersion is the module version of qa and the Go version it was built
// with, or "devel" without build information.
func toolVersion() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "devel"
	}
	v := bi.Main.Version
	if v == "" || v == "(devel)" {
		v = "devel"
	}
	return strings.TrimSpace(v + " " + bi.GoVersion)
}

// gateReport collects the report of one gate run. A command registers
// its flags, adds items while it evaluates and calls finish with its
// result. Without -report, finish writes nothing.
type gateReport struct {
	path, commit string
	rep          Report
	truncated    bool
	// partial marks a report whose gate read incomplete input.
	partial bool
}

// newGateReport starts the report of gate. category is the category of a
// failure of the gate; reproduce is a command that repeats the gate
// locally, or empty.
func newGateReport(gate, category, reproduce string) *gateReport {
	return &gateReport{rep: Report{Gate: gate, Category: category, Reproduce: reproduce, Items: []Item{}, Artifacts: []string{}}}
}

func (g *gateReport) register(fs *flag.FlagSet) {
	fs.StringVar(&g.path, "report", "", "file for the gate report as JSON (docs/qa-report-schema.md)")
	fs.StringVar(&g.commit, "commit", "", "revision the gate evaluated, as a full lowercase hex commit id (required with -report)")
}

// parse parses args and checks the report flags.
func (g *gateReport) parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch {
	case g.path == "" && g.commit != "":
		return fmt.Errorf("%s: -commit needs -report", fs.Name())
	case g.path != "" && !hexRE.MatchString(g.commit):
		return fmt.Errorf("%s: -report needs -commit with a full lowercase hex commit id", fs.Name())
	}
	return nil
}

// enabled reports whether a report is written.
func (g *gateReport) enabled() bool { return g.path != "" }

func (g *gateReport) setCategory(c string) { g.rep.Category = c }

// incomplete marks the report as not complete: the gate evaluated, but an
// input it needed was missing or unusable.
func (g *gateReport) incomplete() { g.partial = true }

// artifact records the base names of files the gate read or wrote. Call it
// only once a file was read or written; empty names and "." are skipped.
func (g *gateReport) artifact(names ...string) {
	for _, n := range names {
		if n != "" && n != "." && n != string(filepath.Separator) {
			g.rep.Artifacts = append(g.rep.Artifacts, n)
		}
	}
}

// add appends items; beyond maxReportItems they are dropped and the
// report is marked incomplete.
func (g *gateReport) add(items ...Item) {
	for _, it := range items {
		if len(g.rep.Items) >= maxReportItems {
			g.truncated = true
			return
		}
		g.rep.Items = append(g.rep.Items, it)
	}
}

// cut shortens s to at most maxReportField bytes at a rune boundary.
func cut(s string, truncated *bool) string {
	if len(s) <= maxReportField {
		return s
	}
	*truncated = true
	s = s[:maxReportField]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// finish writes the report for the result err of the command and returns
// err unchanged, or an error if the report cannot be written. errGate
// yields failed, errPending pending, any other error the status error
// with the category infrastructure. A report that contains a secret is
// replaced by an error report of the category security, and the command
// fails.
func (g *gateReport) finish(err error) error {
	if !g.enabled() {
		return err
	}
	r := g.rep
	r.SchemaVersion = reportSchemaVersion
	r.CommitSHA = g.commit
	r.ToolVersion = toolVersion()
	r.Complete = !g.truncated && !g.partial
	switch {
	case err == nil:
		r.Status = statusPassed
	case errors.Is(err, errGate):
		r.Status = statusFailed
	case errors.Is(err, errPending):
		r.Status = statusPending
	default:
		r.Status, r.Category, r.Complete = statusError, categoryInfrastructure, false
		r.Items = []Item{{Reason: "evaluation_error", Actual: err.Error()}}
	}
	truncated := false
	r.Reproduce = cut(r.Reproduce, &truncated)
	for i := range r.Items {
		it := &r.Items[i]
		it.Package, it.File, it.Name = cut(it.Package, &truncated), cut(it.File, &truncated), cut(it.Name, &truncated)
		it.Expected, it.Actual = cut(it.Expected, &truncated), cut(it.Actual, &truncated)
	}
	for i := range r.Artifacts {
		r.Artifacts[i] = cut(r.Artifacts[i], &truncated)
	}
	if truncated {
		r.Complete = false
	}
	data, verr := encodeReport(r)
	if verr != nil {
		category := categoryInfrastructure
		if errors.Is(verr, errReportSecret) {
			category = categorySecurity
		}
		r = Report{SchemaVersion: reportSchemaVersion, Gate: r.Gate, Mode: r.Mode, Status: statusError, Category: category,
			CommitSHA: r.CommitSHA, ToolVersion: r.ToolVersion, Artifacts: []string{},
			Items: []Item{{Reason: "report_rejected", Actual: verr.Error()}}}
		data, eerr := encodeReport(r)
		if eerr != nil {
			return reportError(eerr, err)
		}
		if werr := os.WriteFile(g.path, data, 0o600); werr != nil {
			return reportError(werr, err)
		}
		return reportError(verr, err)
	}
	if werr := os.WriteFile(g.path, data, 0o600); werr != nil {
		return reportError(werr, err)
	}
	return err
}

// reportError is the error of a report that was rejected or could not be
// written, with the result of the gate in the message. It does not wrap
// the gate result, so the command exits with status 2.
func reportError(rerr, gate error) error {
	if gate == nil {
		return fmt.Errorf("report: %w", rerr)
	}
	return fmt.Errorf("report: %w (gate result: %v)", rerr, gate)
}

// runReportCheck looks for the report of every expected gate in a
// directory tree, such as the downloaded artifacts of a run, and checks
// each report file it finds. A missing or invalid report fails the check.
func runReportCheck(args []string, stdout io.Writer) (err error) {
	flags := flag.NewFlagSet("report check", flag.ContinueOnError)
	dir := flags.String("dir", "", "directory to search for report-<gate>.json files (required)")
	expect := flags.String("expect", strings.Join(defaultExpectedGates, ","), "comma-separated gates whose reports must be present")
	rep := newGateReport("report", categoryInfrastructure, "")
	rep.register(flags)
	if err := rep.parse(flags, args); err != nil {
		return err
	}
	defer func() { err = rep.finish(err) }()
	if flags.NArg() > 0 {
		return fmt.Errorf("report check: unexpected arguments %q", flags.Args())
	}
	if *dir == "" {
		return errors.New("report check: -dir is required")
	}
	var gates []string
	for g := range strings.SplitSeq(*expect, ",") {
		g = strings.TrimSpace(g)
		if !slices.Contains(reportGates, g) {
			return fmt.Errorf("report check: unknown gate %q in -expect", g)
		}
		gates = append(gates, g)
	}
	found := map[string][]string{}
	werr := filepath.WalkDir(*dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if !d.IsDir() && strings.HasPrefix(name, "report-") && strings.HasSuffix(name, ".json") {
			found[name] = append(found[name], p)
		}
		return nil
	})
	if werr != nil {
		return fmt.Errorf("report check: %w", werr)
	}
	fail := func(it Item, msg string) error {
		rep.add(it)
		_, err := fmt.Fprintln(stdout, "FAIL", msg)
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(found)) {
		for _, p := range found[name] {
			data, rerr := os.ReadFile(p) //nolint:gosec // G304: reading the reports of the given directory is the purpose
			var r Report
			if rerr == nil {
				r, rerr = decodeReport(data)
			}
			if rerr == nil && reportFileName(r.Gate) != name {
				rerr = fmt.Errorf("gate %s in a file named %s", r.Gate, name)
			}
			if rerr != nil {
				if err := fail(Item{File: p, Reason: "report_invalid", Actual: rerr.Error()}, fmt.Sprintf("%s: invalid: %v", p, rerr)); err != nil {
					return err
				}
				continue
			}
			if _, err := fmt.Fprintf(stdout, "%s: %s %s (%s)\n", p, r.Gate, r.Status, r.Category); err != nil {
				return err
			}
		}
	}
	for _, g := range gates {
		if len(found[reportFileName(g)]) == 0 {
			if err := fail(Item{Reason: "report_missing", Expected: reportFileName(g)}, g+": no report "+reportFileName(g)); err != nil {
				return err
			}
		}
	}
	if len(rep.rep.Items) > 0 || rep.truncated {
		return errGate
	}
	return nil
}

// runReport dispatches the subcommands of qa report.
func runReport(args []string) error {
	if len(args) == 0 || args[0] != "check" {
		return errors.New("usage: qa report check -dir DIR [-expect gate,...]")
	}
	return runReportCheck(args[1:], os.Stdout)
}
