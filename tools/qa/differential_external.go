package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// deviationMarker starts the output line with which the tests of the
// library report a deviation from the reference (external_test.go and
// extended_test.go, func deviation); a JSON object with the keys file,
// case, field, expected and actual follows on the same line.
const deviationMarker = "differential-deviation: "

// infrastructureMarker starts the output line with which the tests report
// an infrastructure problem (func infrastructure in external_test.go): a
// missing reference tool or missing data, or an outcome of the external
// corpus other than testdata/external.expected. The object has the same
// keys as that of a deviation.
const infrastructureMarker = "differential-infrastructure: "

// externalTests are the tests that a run of the external corpus must
// pass: both must run, neither may be skipped.
var externalTests = []string{"TestExternalCorpus", "TestExtendedCorpus"}

// externalCorpusDir is the directory of testdata/fetch.sh in the checkout.
const externalCorpusDir = "testdata/external"

// ExternalFinding is one failure of a run of the external tests. A
// deviation has the Reason reference_mismatch and names the input File
// (below testdata/external, or extended/<file> for the extended corpus),
// the Case, the Field and the Expected (reference)
// and Actual (library) values. A failed test without a deviation has the
// Reason test_failed, test_panicked or test_timed_out and its first line
// of output in Actual.
type ExternalFinding struct {
	Test, Reason, File, Case, Field, Expected, Actual string
	// Private marks a finding that must not be published (G5): a crash, a
	// failed test and every deviation of a test with crash text.
	Private bool
}

// testEvent is one event of go test -json.
type testEvent struct {
	Action string
	Test   string
	Output string
}

// EvaluateExternalEvents reads the events of go test -json for a run of
// the external tests and returns their failures. Crash text (see crashRE)
// in the output of any test, with or without a final event, or of the
// package is a private finding, and once crash text appears anywhere in
// the run every deviation is private as well; with crash text the findings are returned even when a test
// did not finish or the package has no result, since a goroutine panic or
// the timeout of go test leaves the running test without a final event.
// Otherwise it is an error, never a pass, when a test of tests did not run
// or was skipped, when go test did not report a result for the package
// (the run was cut short or did not build), or when the package failed
// without a failed test.
func EvaluateExternalEvents(r io.Reader, tests []string) ([]ExternalFinding, error) {
	final := map[string]string{}
	output := map[string]*strings.Builder{}
	var order []string // tests in the order of their first event
	pkgOutput := &strings.Builder{}
	pkg := ""
	seen := func(test string) {
		if _, ok := final[test]; ok {
			return
		}
		if _, ok := output[test]; ok {
			return
		}
		order = append(order, test)
	}
	dec := json.NewDecoder(r)
	for {
		var ev testEvent
		err := dec.Decode(&ev)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("test events: %w", err)
		}
		switch ev.Action {
		case "output":
			if ev.Test == "" {
				pkgOutput.WriteString(ev.Output)
				continue
			}
			seen(ev.Test)
			b := output[ev.Test]
			if b == nil {
				b = &strings.Builder{}
				output[ev.Test] = b
			}
			b.WriteString(ev.Output)
		case "pass", "fail", "skip":
			if ev.Test == "" {
				pkg = ev.Action
				continue
			}
			seen(ev.Test)
			final[ev.Test] = ev.Action
		}
	}

	var out []ExternalFinding
	crashed := false
	seenCrash := map[string]bool{}
	failedLeaf := false
	for _, name := range order {
		reason, line := crashLine(output[name])
		devs, err := deviations(output[name])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		for _, d := range devs {
			d.Test = name
			out = append(out, d)
		}
		if reason != "" {
			crashed = true
			if !seenCrash[line] {
				seenCrash[line] = true
				out = append(out, ExternalFinding{Test: name, Reason: reason, Actual: line, Private: true})
			}
		}
		if final[name] != "fail" || hasFailedChild(name, final) {
			continue
		}
		failedLeaf = true
		if len(devs) == 0 && reason == "" {
			out = append(out, ExternalFinding{Test: name, Reason: "test_failed", Actual: firstOutputLine(output[name]), Private: true})
		}
	}
	if reason, line := crashLine(pkgOutput); reason != "" {
		crashed = true
		if !seenCrash[line] {
			seenCrash[line] = true
			out = append(out, ExternalFinding{Test: "(package)", Reason: reason, Actual: line, Private: true})
		}
	}
	if crashed {
		// go test files the panic of a subtest under its parent, so the
		// crash cannot be matched to a test reliably: once crash text
		// appears anywhere in the run, every finding is private.
		for i := range out {
			out[i].Private = true
		}
		return out, nil
	}
	if pkg == "" {
		return nil, errors.New("go test did not report a result for the package; the run was cut short or did not build")
	}
	for _, name := range tests {
		switch final[name] {
		case "":
			return nil, fmt.Errorf("%s did not run", name)
		case "skip":
			return nil, fmt.Errorf("%s was skipped: %s", name, firstOutputLine(output[name]))
		}
	}
	if pkg == "fail" && !failedLeaf {
		return nil, errors.New("the package failed without a failed test; see the test events")
	}
	return out, nil
}

// crashRE matches the output of a panic, a fatal runtime error, the
// timeout of go test, a killed test binary and a goroutine dump.
var crashRE = regexp.MustCompile(`panic:|fatal error:|test timed out|SIGQUIT|Test killed|(?m)^goroutine \d+ \[`)

// crashLine returns test_timed_out or test_panicked and the first line
// with crash text in b, or "" when b has none.
func crashLine(b *strings.Builder) (reason, line string) {
	if b == nil {
		return "", ""
	}
	for l := range strings.Lines(b.String()) {
		if crashRE.MatchString(l) {
			reason = "test_panicked"
			if strings.Contains(l, "test timed out") || strings.Contains(l, "Test killed") || strings.Contains(l, "SIGQUIT") {
				reason = "test_timed_out"
			}
			return reason, strings.TrimSpace(l)
		}
	}
	return "", ""
}

// eventsShowCrash reports whether the output of the events in data, joined
// per test and for the package, holds crash text; unreadable events count
// as crash text. It guards plain-ok independently of the classification.
func eventsShowCrash(data []byte) bool {
	outputs := map[string]*strings.Builder{}
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var ev testEvent
		err := dec.Decode(&ev)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return true
		}
		b := outputs[ev.Test]
		if b == nil {
			b = &strings.Builder{}
			outputs[ev.Test] = b
		}
		b.WriteString(ev.Output)
	}
	for _, b := range outputs {
		if crashRE.MatchString(b.String()) {
			return true
		}
	}
	return false
}

// hasFailedChild reports whether a subtest of name failed.
func hasFailedChild(name string, final map[string]string) bool {
	for t, a := range final {
		if a == "fail" && strings.HasPrefix(t, name+"/") {
			return true
		}
	}
	return false
}

// deviations parses the deviation and infrastructure markers in the
// output of one test. An infrastructure marker becomes outcome_changed
// for the field outcome and reference_unavailable otherwise.
func deviations(b *strings.Builder) ([]ExternalFinding, error) {
	if b == nil {
		return nil, nil
	}
	var out []ExternalFinding
	for line := range strings.Lines(b.String()) {
		_, rest, ok := strings.Cut(line, deviationMarker)
		infra := false
		if !ok {
			_, rest, ok = strings.Cut(line, infrastructureMarker)
			infra = ok
		}
		reason := "reference_mismatch"
		if !ok {
			continue
		}
		var d struct{ File, Case, Field, Expected, Actual string }
		dec := json.NewDecoder(strings.NewReader(rest))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&d); err != nil {
			return nil, fmt.Errorf("malformed deviation %q: %w", strings.TrimSpace(rest), err)
		}
		if infra {
			reason = "reference_unavailable"
			if d.Field == "outcome" {
				reason = "outcome_changed"
			}
		}
		out = append(out, ExternalFinding{Reason: reason, File: d.File, Case: d.Case, Field: d.Field,
			Expected: d.Expected, Actual: d.Actual})
	}
	return out, nil
}

// firstOutputLine returns the first line of test output that is not a line of
// go test itself (=== RUN, --- FAIL and the like), trimmed.
func firstOutputLine(b *strings.Builder) string {
	if b == nil {
		return "(no output)"
	}
	for line := range strings.Lines(b.String()) {
		l := strings.TrimSpace(line)
		if l == "" || strings.HasPrefix(l, "=== ") || strings.HasPrefix(l, "--- ") {
			continue
		}
		return l
	}
	return "(no output)"
}

// externalOptions are the inputs of qa differential -mode external.
type externalOptions struct {
	want, events, extended, seed, versions, expectEnv, copyInputs, privateDir, plainOK string
}

// libraryErrorFields are the deviation fields in which the library failed
// on an input instead of returning a wrong value.
var libraryErrorFields = []string{"open", "read", "read overview 1", "decode"}

// sensitiveReason returns the public reason of a finding that may show how
// a hostile input breaks the library (a panic, a hang, a failed test or an
// error of the library), or "" for a finding that may be published: a
// wrong value against GDAL and the infrastructure findings. G5: such
// findings of scheduled runs are never public.
func sensitiveReason(f ExternalFinding) string {
	switch {
	case f.Private && f.Reason == "reference_mismatch" && !slices.Contains(libraryErrorFields, f.Field):
		return "reference_mismatch"
	case f.Private && f.Reason != "reference_mismatch":
		return f.Reason
	case f.Reason == "reference_mismatch" && slices.Contains(libraryErrorFields, f.Field):
		return "library_error"
	case f.Reason == "test_failed" || f.Reason == "test_panicked" || f.Reason == "test_timed_out":
		return f.Reason
	}
	return ""
}

// privateFinding is one entry of findings.json in the private directory.
type privateFinding struct {
	ID       string `json:"id"`
	Reason   string `json:"reason"`
	Test     string `json:"test"`
	File     string `json:"file,omitempty"`
	Case     string `json:"case,omitempty"`
	Field    string `json:"field,omitempty"`
	Expected string `json:"expected,omitempty"`
	Actual   string `json:"actual,omitempty"`
}

// extendedManifest reads the seed and the number of cases of the extended
// corpus that testdata/gen.py --extended wrote into dir.
func extendedManifest(dir string) (seed uint64, cases int, err error) {
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json")) //nolint:gosec // G304: the extended corpus named on the command line is the input
	if err != nil {
		return 0, 0, err
	}
	var m struct {
		Seed     *uint64           `json:"seed"`
		Extended bool              `json:"extended"`
		Cases    []json.RawMessage `json:"cases"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return 0, 0, fmt.Errorf("%s: %w", filepath.Join(dir, "manifest.json"), err)
	}
	if m.Seed == nil || !m.Extended {
		return 0, 0, fmt.Errorf("%s is not the manifest of an extended corpus", filepath.Join(dir, "manifest.json"))
	}
	return *m.Seed, len(m.Cases), nil
}

// versionProblems compares the tool versions of versions with the
// reference environment expected; see EvaluateDifferential.
func versionProblems(versions, expected map[string]string) ([]string, error) {
	var out []string
	for _, tool := range referenceTools {
		e, ok := expected[tool]
		if !ok {
			return nil, fmt.Errorf("reference environment names no version of %s", tool)
		}
		switch g, ok := versions[tool]; {
		case !ok:
			out = append(out, fmt.Sprintf("%s not recorded in %s, want %s", tool, versionsFile, e))
		case g != e:
			out = append(out, fmt.Sprintf("%s %s, want %s", tool, g, e))
		}
	}
	return out, nil
}

// inputPath maps the input file of a deviation to the file to copy, as a
// root and a slash-separated path below it: a path extended/<name> to the
// extended corpus, a path below testdata/external to the checkout, with
// testdata/external as the first components of rel. Other paths are not
// copied (root is empty).
func inputPath(file string, o externalOptions) (root, rel string) {
	if !filepath.IsLocal(file) {
		return "", ""
	}
	clean := filepath.ToSlash(filepath.Clean(file))
	switch {
	case strings.HasPrefix(clean, "extended/"):
		return o.extended, strings.TrimPrefix(clean, "extended/")
	case strings.HasPrefix(clean, externalCorpusDir+"/"):
		return o.want, clean
	}
	return "", ""
}

// copyInput copies the file rel below root to dst. It copies nothing, with
// a note, when any component of rel is a symbolic link or the file is not
// a regular file, so a link cannot lead the copy out of the corpus.
func copyInput(root, rel, dst string) error {
	p := root
	segs := strings.Split(rel, "/")
	for i, seg := range segs {
		p = filepath.Join(p, seg)
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		last := i == len(segs)-1
		if st.Mode()&os.ModeSymlink != 0 || (last && !st.Mode().IsRegular()) || (!last && !st.IsDir()) {
			fmt.Printf("note: %s is not a regular file below plain directories; not copied\n", rel)
			return nil
		}
	}
	data, err := os.ReadFile(p) //nolint:gosec // G304: an input of the external corpus, checked above
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o600) //nolint:gosec // G703: dst is -copy-inputs joined with a local path that inputPath checked
}

// externalReproduce returns the command that repeats a run of the
// external corpus and the extended corpus with seed.
func externalReproduce(seed string) string {
	return "sh testdata/fetch.sh && python3 -I testdata/gen.py --extended --seed " + seed + " --out .extended && " +
		"GEOTIFF_REQUIRE_EXTERNAL=1 GEOTIFF_EXTENDED_DIR=\"$PWD/.extended\" go test -count=1 -run '^(TestExternalCorpus|TestExtendedCorpus)$' . " +
		"(in the reference environment, see CONTRIBUTING.md, External corpus)"
}

// runDifferentialExternal evaluates a run of the external corpus and the
// extended corpus (qa differential -mode external).
func runDifferentialExternal(rep *gateReport, o externalOptions) error {
	rep.rep.Mode = "external"
	if o.plainOK != "" {
		if err := os.Remove(o.plainOK); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if o.want == "" || o.events == "" || o.extended == "" || o.seed == "" || o.versions == "" || o.expectEnv == "" || o.privateDir == "" {
		return errors.New("differential: -mode external needs -want, -events, -extended, -seed, -versions, -expect-env and -private-dir")
	}
	seed, err := strconv.ParseUint(o.seed, 10, 63)
	if err != nil {
		return fmt.Errorf("differential: -seed %q is not a decimal seed", o.seed)
	}
	rep.rep.Reproduce = externalReproduce(strconv.FormatUint(seed, 10))
	expected, err := readReferenceEnv(o.expectEnv)
	if err != nil {
		return err
	}
	versions, err := readVersions(o.versions)
	if err != nil {
		return err
	}
	rep.artifact(filepath.Base(o.versions))
	problems, err := versionProblems(versions, expected)
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		return fmt.Errorf("differential: reference environment: %s", strings.Join(problems, "; "))
	}
	got, n, err := extendedManifest(o.extended)
	if err != nil {
		return err
	}
	switch {
	case got != seed:
		return fmt.Errorf("differential: -seed %d, the extended corpus has seed %d", seed, got)
	case n == 0:
		return fmt.Errorf("differential: the extended corpus in %s has no cases", o.extended)
	}
	rep.artifact("manifest.json")
	data, err := os.ReadFile(o.events)
	if err != nil {
		return err
	}
	rep.artifact(filepath.Base(o.events))
	findings, err := EvaluateExternalEvents(bytes.NewReader(data), externalTests)
	if err != nil {
		return fmt.Errorf("differential: %w", err)
	}
	if len(findings) == 0 {
		fmt.Printf("differential: the external corpus and the extended corpus (seed %d, %d cases) match the references\n", seed, n)
		return markPlain(o, data)
	}
	copied := false
	var private []privateFinding
	for _, f := range findings {
		root, rel := inputPath(f.File, o)
		copyTo := o.copyInputs
		if reason := sensitiveReason(f); reason != "" {
			// Only an opaque identifier and the reason are public; the
			// details and the input go to the private directory, which
			// the workflow encrypts.
			id := fmt.Sprintf("finding-%d", len(private)+1)
			fmt.Printf("FAIL %s: %s (details only in the sealed bundle)\n", id, reason)
			rep.add(Item{Name: id, Reason: reason})
			private = append(private, privateFinding{ID: id, Reason: reason, Test: f.Test, File: f.File, Case: f.Case,
				Field: f.Field, Expected: f.Expected, Actual: f.Actual})
			copyTo = filepath.Join(o.privateDir, "inputs")
		} else {
			name := strings.Join(slices.DeleteFunc([]string{f.Test, f.Case, f.Field}, func(s string) bool { return s == "" }), " ")
			fmt.Printf("FAIL %s: %s: expected %s, got %s\n", f.File, name, f.Expected, f.Actual)
			rep.add(Item{File: f.File, Name: name, Reason: f.Reason, Expected: f.Expected, Actual: f.Actual})
		}
		if root == "" || copyTo == "" {
			continue
		}
		dst := filepath.Join(copyTo, filepath.FromSlash(filepath.ToSlash(filepath.Clean(f.File))))
		if err := copyInput(root, rel, dst); err != nil {
			fmt.Println("note: an input was not copied")
			continue
		}
		copied = copied || copyTo == o.copyInputs
	}
	if copied {
		rep.artifact(filepath.Base(o.copyInputs))
	}
	switch {
	case len(private) > 0:
		rep.setCategory(categorySecurity)
		if err := writePrivate(o.privateDir, seed, private); err != nil {
			return err
		}
		return errGate
	case !slices.ContainsFunc(findings, func(f ExternalFinding) bool {
		return f.Reason != "outcome_changed" && f.Reason != "reference_unavailable"
	}):
		rep.setCategory(categoryInfrastructure)
	}
	if err := markPlain(o, data); err != nil {
		return err
	}
	return errGate
}

// markPlain writes the file -plain-ok: the run has no finding that must
// stay private, so the workflow may publish its events and inputs. Without
// the file, the workflow encrypts them. As a second guard, events whose
// output holds crash text never get the file.
func markPlain(o externalOptions, events []byte) error {
	if o.plainOK == "" {
		return nil
	}
	if eventsShowCrash(events) {
		fmt.Println("note: the test events hold crash text; they stay private")
		return nil
	}
	return os.WriteFile(o.plainOK, []byte("only reference mismatches and infrastructure findings\n"), 0o600)
}

// writePrivate writes findings.json with the details of the private
// findings into dir.
func writePrivate(dir string, seed uint64, findings []privateFinding) error {
	data, err := json.MarshalIndent(struct {
		Seed     uint64           `json:"seed"`
		Findings []privateFinding `json:"findings"`
	}{seed, findings}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "findings.json"), append(data, '\n'), 0o600)
}
