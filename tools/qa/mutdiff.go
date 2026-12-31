package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Statuses of a gremlins mutant.
const (
	mutantKilled     = "KILLED"
	mutantLived      = "LIVED"
	mutantNotCovered = "NOT COVERED"
	mutantTimedOut   = "TIMED OUT"
	mutantNotViable  = "NOT VIABLE"
	mutantSkipped    = "SKIPPED"
)

// mutantReasons maps the status of a mutant on a changed line to the
// reason of its report item. LIVED and NOT COVERED are violations.
var mutantReasons = map[string]string{
	mutantLived:      "mutant_lived",
	mutantNotCovered: "mutant_not_covered",
	mutantTimedOut:   "mutant_timed_out",
	mutantNotViable:  "mutant_not_viable",
	mutantSkipped:    "mutant_skipped",
}

// gremlinsReport is the part of a gremlins JSON report that qa
// mutation-diff reads. FileName is relative to the package directory.
type gremlinsReport struct {
	TestEfficacy      *float64 `json:"test_efficacy"`
	MutationsCoverage *float64 `json:"mutations_coverage"`
	Files             []struct {
		FileName  string `json:"file_name"`
		Mutations []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
			Line   int    `json:"line"`
			Column int    `json:"column"`
		} `json:"mutations"`
	} `json:"files"`
}

// Mutant is one mutant of a gremlins report. File is relative to the
// module root. Text is the normalised text of its line in the head and
// Ordinal counts, from 1, the mutants of the file with the same type and
// text in the order of line and column. File, Type, Ordinal and Text
// identify the mutant independently of its line number. Reapprove marks
// a violation that an unchanged entry of the equivalents file matches.
type Mutant struct {
	Package, File, Type, Status, Text string
	Line, Column, Ordinal             int
	Reapprove                         bool
}

// Equivalent is one entry of the equivalents file.
type Equivalent struct {
	File, Type, Text, Reason string
	Ordinal                  int
	Line                     int // line in the equivalents file
}

// sameEntry reports whether two entries agree in every field but the line.
func sameEntry(a, b Equivalent) bool {
	return a.File == b.File && a.Type == b.Type && a.Ordinal == b.Ordinal && a.Text == b.Text && a.Reason == b.Reason
}

// inPackage reports whether the module-relative file lies below the
// package directory pkg; for the root package, whether it lies in the
// module root itself.
func inPackage(file, pkg string) bool {
	if pkg == "." {
		return !strings.Contains(file, "/")
	}
	return strings.HasPrefix(file, pkg+"/")
}

// MutDiffResult classifies the mutants on changed lines.
type MutDiffResult struct {
	Violations  []Mutant     // LIVED or NOT COVERED
	NonBlocking []Mutant     // TIMED OUT, NOT VIABLE, SKIPPED
	Equivalent  []Mutant     // listed in the equivalents file
	Stale       []Equivalent // entries that match no mutant
}

// pkgRE matches the package directories that the reproduce command of
// the gate report quotes without escaping.
var pkgRE = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

// normaliseLine trims a line and collapses runs of white space inside it
// to one space.
func normaliseLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// BlobFunc returns the content of path at the revision rev and whether
// the path exists there.
type BlobFunc func(rev, path string) ([]byte, bool, error)

// parseGremlinsReport decodes a gremlins report. A report without the
// summary numbers, with an unknown mutant status or with a mutant outside
// a line is invalid.
func parseGremlinsReport(data []byte) (gremlinsReport, error) {
	var r gremlinsReport
	if err := json.Unmarshal(data, &r); err != nil {
		return r, err
	}
	if r.TestEfficacy == nil || r.MutationsCoverage == nil {
		return r, errors.New("test_efficacy or mutations_coverage is missing")
	}
	for _, f := range r.Files {
		if f.FileName == "" || path.IsAbs(f.FileName) || strings.Contains(f.FileName, "\\") ||
			slices.Contains(strings.Split(f.FileName, "/"), "..") {
			return r, fmt.Errorf("invalid file_name %q", f.FileName)
		}
		for _, m := range f.Mutations {
			if m.Status != mutantKilled && mutantReasons[m.Status] == "" {
				return r, fmt.Errorf("%s: unknown mutant status %q", f.FileName, m.Status)
			}
			if m.Type == "" || m.Line < 1 || m.Column < 1 {
				return r, fmt.Errorf("%s: mutant without type or position", f.FileName)
			}
		}
	}
	return r, nil
}

// ParseEquivalents reads the equivalents file: one entry per line with the
// tab-separated fields file, mutator type, ordinal, line text and reason.
// White space in the line text and the reason is normalised, so that a
// change to white space only leaves an entry unchanged. Blank lines and lines that start with "#" are ignored.
func ParseEquivalents(r io.Reader) ([]Equivalent, error) {
	var out []Equivalent
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSuffix(sc.Text(), "\r")
		if t := strings.TrimSpace(line); t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 5 {
			return nil, fmt.Errorf("line %d: want 5 tab-separated fields: file, mutator type, ordinal, line text, reason", n)
		}
		ord, err := strconv.Atoi(f[2])
		if err != nil || ord < 1 {
			return nil, fmt.Errorf("line %d: ordinal %q is not a positive integer", n, f[2])
		}
		e := Equivalent{File: f[0], Type: f[1], Ordinal: ord, Text: normaliseLine(f[3]), Reason: normaliseLine(f[4]), Line: n}
		if e.File == "" || e.Type == "" || e.Text == "" || e.Reason == "" {
			return nil, fmt.Errorf("line %d: empty field", n)
		}
		out = append(out, e)
	}
	return out, sc.Err()
}

// changedLines returns for every line of head, indexed from 0, whether it
// is changed against base: added or edited according to matchLines. A
// file that does not exist in base has only changed lines.
func changedLines(base []byte, baseExists bool, head []byte) []bool {
	lines := strings.Split(string(head), "\n")
	out := make([]bool, len(lines))
	if !baseExists {
		for i := range out {
			out[i] = true
		}
		return out
	}
	for i, j := range matchLines(strings.Split(string(base), "\n"), lines) {
		out[i] = j < 0
	}
	return out
}

// EvaluateMutDiff classifies the mutants of the gremlins report of the
// package pkg ("." for the root) that lie on lines changed between base
// and head. A file that does not exist at base under its head path, such
// as the destination of a rename, has only changed lines.
//
// equivalents is the equivalents file of the head, baseEquivalents that of
// the base. Only an entry that the base does not hold, which needs an
// approval as a change of a policy surface, exempts a mutant on a changed
// line. A mutant that an unchanged entry matches stays a violation with
// Reapprove set: code with the same line text inserted above a listed
// mutant would otherwise inherit its ordinal and its exemption. Every
// entry of the package that matches no mutant is stale.
func EvaluateMutDiff(rep gremlinsReport, pkg string, blob BlobFunc, base, head string, equivalents, baseEquivalents []Equivalent) (MutDiffResult, error) {
	var res MutDiffResult
	var onChanged []Mutant
	matched := make([]bool, len(equivalents))
	isNew := make([]bool, len(equivalents))
	for j, e := range equivalents {
		isNew[j] = !slices.ContainsFunc(baseEquivalents, func(b Equivalent) bool { return sameEntry(e, b) })
	}
	same := func(e Equivalent, m Mutant) bool {
		return e.File == m.File && e.Type == m.Type && e.Ordinal == m.Ordinal && e.Text == m.Text
	}
	for _, f := range rep.Files {
		file := path.Join(pkg, f.FileName)
		h, ok, err := blob(head, file)
		if err != nil {
			return res, err
		}
		if !ok {
			return res, fmt.Errorf("%s: not in the head revision %s", file, head)
		}
		b, baseOK, err := blob(base, file)
		if err != nil {
			return res, err
		}
		lines := strings.Split(string(h), "\n")
		changed := changedLines(b, baseOK, h)
		// A final line feed ends the last line and starts no new one.
		n := len(lines)
		if strings.HasSuffix(string(h), "\n") {
			n--
		}
		var ms []Mutant
		for _, m := range f.Mutations {
			if m.Line > n {
				return res, fmt.Errorf("%s: mutant on line %d, the head has %d lines", file, m.Line, n)
			}
			ms = append(ms, Mutant{Package: pkg, File: file, Type: m.Type, Status: m.Status,
				Text: normaliseLine(lines[m.Line-1]), Line: m.Line, Column: m.Column})
		}
		slices.SortStableFunc(ms, func(a, b Mutant) int {
			if a.Line != b.Line {
				return a.Line - b.Line
			}
			return a.Column - b.Column
		})
		seen := map[[2]string]int{}
		for i := range ms {
			k := [2]string{ms[i].Type, ms[i].Text}
			seen[k]++
			ms[i].Ordinal = seen[k]
			// Every mutant of the file can match an entry, so that an
			// entry for an unchanged line does not read as stale.
			for j, e := range equivalents {
				matched[j] = matched[j] || same(e, ms[i])
			}
			if changed[ms[i].Line-1] {
				onChanged = append(onChanged, ms[i])
			}
		}
	}
	for _, m := range onChanged {
		listed := false
		exempt := false
		for j, e := range equivalents {
			if same(e, m) {
				listed = true
				exempt = exempt || isNew[j]
			}
		}
		switch {
		case m.Status == mutantKilled:
		case exempt:
			res.Equivalent = append(res.Equivalent, m)
		case m.Status == mutantLived || m.Status == mutantNotCovered:
			m.Reapprove = listed
			res.Violations = append(res.Violations, m)
		default:
			res.NonBlocking = append(res.NonBlocking, m)
		}
	}
	for j, e := range equivalents {
		if !matched[j] && inPackage(e.File, pkg) {
			res.Stale = append(res.Stale, e)
		}
	}
	return res, nil
}

// gitBlob reads blobs with git; a path that the tree of rev does not list
// does not exist there.
func gitBlob(repo string) BlobFunc {
	show := gitShow(repo)
	return func(rev, p string) ([]byte, bool, error) {
		cmd := exec.CommandContext(context.Background(), "git", "-C", repo, "ls-tree", "-z", rev, "--", p) //nolint:gosec // G204: revisions are validated hex, paths come from the report
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, false, fmt.Errorf("git ls-tree %s %s: %w: %s", rev, p, err, strings.TrimSpace(stderr.String()))
		}
		if len(out) == 0 {
			return nil, false, nil
		}
		data, err := show(rev, p)
		return data, err == nil, err
	}
}

// equivalentEntry is the line of the equivalents file for m, with the
// reason left to the author.
func equivalentEntry(m Mutant) string {
	return fmt.Sprintf("%s\t%s\t%d\t%s\t<reason>", m.File, m.Type, m.Ordinal, m.Text)
}

// reapproveHint is the note on a violation that an unchanged entry of the
// equivalents file matches.
const reapproveHint = "listed by an unchanged entry of the equivalents file; re-approve the entry"

func mutantItem(m Mutant, reason string) Item {
	actual := fmt.Sprintf("%s at column %d, ordinal %d: %s", m.Status, m.Column, m.Ordinal, m.Text)
	if m.Reapprove {
		actual += " (" + reapproveHint + ")"
	}
	return Item{Package: m.Package, File: m.File, Line: m.Line, Name: m.Type, Reason: reason,
		Expected: mutantKilled, Actual: actual}
}

func mutDiffText(r MutDiffResult, pkg string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Diff mutation: %s\n\n", pkg)
	section := func(title string, ms []Mutant) {
		if len(ms) == 0 {
			return
		}
		fmt.Fprintf(&b, "%s:\n", title)
		for _, m := range ms {
			fmt.Fprintf(&b, "  %s:%d:%d %s %s", m.File, m.Line, m.Column, m.Type, m.Status)
			if m.Reapprove {
				fmt.Fprintf(&b, " (%s)", reapproveHint)
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	section("Violations (LIVED or NOT COVERED on a changed line)", r.Violations)
	section("Not blocking (TIMED OUT, NOT VIABLE or SKIPPED on a changed line)", r.NonBlocking)
	section("Equivalent (listed in the equivalents file)", r.Equivalent)
	if len(r.Stale) > 0 {
		b.WriteString("Stale equivalents entries (match no mutant):\n")
		for _, e := range r.Stale {
			fmt.Fprintf(&b, "  line %d: %s %s %d %s\n", e.Line, e.File, e.Type, e.Ordinal, e.Text)
		}
		b.WriteString("\n")
	}
	if len(r.Violations) > 0 {
		b.WriteString("Add tests that kill these mutants. A mutant that no test can kill is listed in\n")
		b.WriteString(".github/quality/mutation-equivalent.txt with a reason; the change needs an approval.\n")
		b.WriteString("An entry exempts a mutant on a changed line only when the pull request adds or changes it:\n")
		for _, m := range r.Violations {
			fmt.Fprintf(&b, "  %s\n", equivalentEntry(m))
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "%d violations, %d not blocking, %d equivalent, %d stale entries\n",
		len(r.Violations), len(r.NonBlocking), len(r.Equivalent), len(r.Stale))
	return b.String()
}

// equivalentsPath is the default repository path of the equivalents file.
const equivalentsPath = ".github/quality/mutation-equivalent.txt"

// readEquivalents reads the equivalents file at the revision rev. Only a
// path that the tree of rev does not list counts as absent and yields no
// entries; any other git error is an error, so that a failed read never
// turns every entry of the head into a new one.
func readEquivalents(blob BlobFunc, rev, p string) ([]Equivalent, error) {
	data, ok, err := blob(rev, p)
	if err != nil || !ok {
		return nil, err
	}
	eqs, err := ParseEquivalents(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%s at %s: %w", p, rev, err)
	}
	return eqs, nil
}

// runMutDiff writes the result as text to stdout.
func runMutDiff(args []string, stdout io.Writer) (err error) {
	fs := flag.NewFlagSet("mutation-diff", flag.ContinueOnError)
	gate := newGateReport("mutdiff", categoryQualityRegression, "")
	gate.register(fs)
	mutants := fs.String("mutants", "", "gremlins JSON report of one package (required)")
	pkg := fs.String("package", "", "module-relative package directory of the report, \".\" for the root package (required)")
	base := fs.String("base", "", "base revision as a full lowercase hex commit id (required)")
	head := fs.String("head", "", "head revision as a full lowercase hex commit id (required)")
	repo := fs.String("repo", ".", "git working directory at the module root")
	equivalent := fs.String("equivalent", equivalentsPath, "repository path of the equivalents file, read with git at -head and at -base")
	if err := gate.parse(fs, args); err != nil {
		return err
	}
	if gate.enabled() && gate.commit != *head {
		return errors.New("mutation-diff: -commit must be the -head commit")
	}
	defer func() { err = gate.finish(err) }()
	if fs.NArg() > 0 {
		return fmt.Errorf("mutation-diff: unexpected arguments %q", fs.Args())
	}
	if *mutants == "" || *pkg == "" {
		return errors.New("mutation-diff: -mutants and -package are required")
	}
	if !hexRE.MatchString(*base) || !hexRE.MatchString(*head) {
		return errors.New("mutation-diff: -base and -head must be full lowercase hex commit ids")
	}
	p := path.Clean(*pkg)
	if p != *pkg || path.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") {
		return fmt.Errorf("mutation-diff: -package %q is not a clean module-relative directory", *pkg)
	}
	if pkgRE.MatchString(p) {
		gate.rep.Reproduce = fmt.Sprintf(`scripts/mutation.sh %s && go -C tools/qa run . mutation-diff -mutants "$PWD/%s" -package %s -base %s -head %s -repo "$PWD"`,
			p, filepath.Base(*mutants), p, *base, *head)
	}
	eq := path.Clean(*equivalent)
	if *equivalent == "" || eq != *equivalent || path.IsAbs(eq) || eq == "." || eq == ".." || strings.HasPrefix(eq, "../") {
		return fmt.Errorf("mutation-diff: -equivalent %q is not a clean repository path", *equivalent)
	}
	blob := gitBlob(*repo)
	eqs, err := readEquivalents(blob, *head, eq)
	if err != nil {
		return err
	}
	baseEqs, err := readEquivalents(blob, *base, eq)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(*mutants) //nolint:gosec // G304: reading the report named on the command line is the purpose
	if err != nil {
		return err
	}
	rep, err := parseGremlinsReport(data)
	if err != nil {
		return fmt.Errorf("%s: %w", *mutants, err)
	}
	gate.artifact(filepath.Base(*mutants))
	res, err := EvaluateMutDiff(rep, p, blob, *base, *head, eqs, baseEqs)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(stdout, mutDiffText(res, p)); err != nil {
		return err
	}
	for _, m := range res.Violations {
		gate.add(mutantItem(m, mutantReasons[m.Status]))
	}
	for _, m := range res.NonBlocking {
		gate.add(mutantItem(m, mutantReasons[m.Status]))
	}
	for _, m := range res.Equivalent {
		gate.add(mutantItem(m, "equivalent"))
	}
	for _, e := range res.Stale {
		gate.add(Item{Package: p, File: e.File, Name: e.Type, Reason: "stale_equivalent",
			Expected: "a mutant that matches the entry",
			Actual:   fmt.Sprintf("entry on line %d, ordinal %d: %s", e.Line, e.Ordinal, e.Text)})
	}
	if len(res.Violations) > 0 {
		return errGate
	}
	return nil
}
