package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const mutDiffBase = `package codec

func A(x int) bool {
	return x > 0
}

func B(x int) bool {
	return x < 10
}
`

// mutDiffRepo commits base and then head, each a map of path to content
// (an empty content deletes the path), and returns the directory and both
// commits.
func mutDiffRepo(t *testing.T, base, head map[string]string) (dir, b, h string) {
	t.Helper()
	dir = t.TempDir()
	gitCmd(t, dir, "init", "-q")
	commit := func(files map[string]string) string {
		for p, c := range files {
			full := filepath.Join(dir, p)
			if c == "" {
				gitCmd(t, dir, "rm", "-q", p)
				continue
			}
			if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(c), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		gitCmd(t, dir, "add", "-A")
		gitCmd(t, dir, "commit", "-q", "--allow-empty", "-m", "x")
		return gitRev(t, dir)
	}
	return dir, commit(base), commit(head)
}

type testMutation struct {
	Type   string `json:"type"`
	Status string `json:"status"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
}

// gremlinsJSON returns a gremlins report with the mutations per file name.
func gremlinsJSON(t *testing.T, files map[string][]testMutation) string {
	t.Helper()
	type file struct {
		FileName  string         `json:"file_name"`
		Mutations []testMutation `json:"mutations"`
	}
	r := struct {
		TestEfficacy      float64 `json:"test_efficacy"`
		MutationsCoverage float64 `json:"mutations_coverage"`
		Files             []file  `json:"files"`
	}{TestEfficacy: 80, MutationsCoverage: 90}
	for name, ms := range files {
		r.Files = append(r.Files, file{name, ms})
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRunMutDiff(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}
	shifted := "package codec\n\n// A reports a positive x.\n// It has no other use.\n" + strings.TrimPrefix(mutDiffBase, "package codec\n")
	changedA := strings.Replace(mutDiffBase, "x > 0", "x >= 0", 1)
	reordered := "package codec\n\nfunc B(x int) bool {\n\treturn x < 10\n}\n\nfunc A(x int) bool {\n\treturn x > 0\n}\n"
	inserted := "package codec\n\nfunc Z(x int) bool {\n\treturn x > 0\n}\n\n" + strings.TrimPrefix(mutDiffBase, "package codec\n\n")
	reformatted := strings.Replace(mutDiffBase, "\treturn x > 0", "\treturn  x > 0", 1)
	approvedEntry := "codec/a.go\tCONDITIONALS_BOUNDARY\t1\treturn x > 0\tapproved\n"
	staleEntries := "codec/a.go\tCONDITIONALS_BOUNDARY\t1\treturn x > 0\tgone\n" +
		"codec/a.go\tCONDITIONALS_BOUNDARY\t1\treturn x < 10\tunchanged line, still matches\n" +
		"tile/t.go\tCONDITIONALS_BOUNDARY\t1\treturn x\tother package\n" +
		"codec/sub/x.go\tCONDITIONALS_BOUNDARY\t1\treturn x\tnested\n"
	lived := func(line int) []testMutation {
		return []testMutation{{"CONDITIONALS_BOUNDARY", "LIVED", line, 11}}
	}
	for _, tc := range []struct {
		name       string
		pkg        string
		base, head map[string]string
		report     map[string][]testMutation // nil: no report file
		equivalent string
		// equivalentBase is the equivalents file of the base. An empty
		// string leaves the file out of that revision.
		equivalentBase string
		wantErr        string // "gate" for errGate, "" for none, else a substring
		reasons        []string
		out            []string
	}{
		{
			// The function moves down by two lines; its code is unchanged.
			name: "shifted_code", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": shifted},
			report: map[string][]testMutation{"a.go": lived(7)},
			out:    []string{"0 violations"},
		},
		{
			// B moves above A: the line diff keeps one of them, the other
			// counts as changed (docs/ci-policy.md).
			name: "reordered_function", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": reordered},
			report:  map[string][]testMutation{"a.go": {{"CONDITIONALS_BOUNDARY", "LIVED", 4, 11}, {"CONDITIONALS_BOUNDARY", "LIVED", 8, 11}}},
			wantErr: "gate", reasons: []string{"mutant_lived"},
			out: []string{"1 violations"},
		},
		{
			name: "new_lived_in_changed_line", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": changedA},
			report:  map[string][]testMutation{"a.go": lived(4)},
			wantErr: "gate", reasons: []string{"mutant_lived"},
			out: []string{"codec/a.go:4:11 CONDITIONALS_BOUNDARY LIVED", "codec/a.go\tCONDITIONALS_BOUNDARY\t1\treturn x >= 0\t<reason>"},
		},
		{
			name: "not_covered_in_changed_line", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": changedA},
			report:  map[string][]testMutation{"a.go": {{"CONDITIONALS_NEGATION", "NOT COVERED", 4, 11}}},
			wantErr: "gate", reasons: []string{"mutant_not_covered"},
		},
		{
			name: "lived_in_unchanged_line", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": changedA},
			report: map[string][]testMutation{"a.go": lived(8)},
		},
		{
			name: "new_file_all_lines_changed", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/b.go": mutDiffBase},
			report: map[string][]testMutation{
				"a.go": lived(4),
				"b.go": {{"CONDITIONALS_BOUNDARY", "LIVED", 4, 11}, {"CONDITIONALS_BOUNDARY", "KILLED", 8, 11}},
			},
			wantErr: "gate", reasons: []string{"mutant_lived"},
			out: []string{"codec/b.go:4:11"},
		},
		{
			name: "missing_report", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": changedA},
			wantErr: "no such file",
		},
		{
			name: "equivalent_listed", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": changedA},
			report: map[string][]testMutation{"a.go": lived(4)},
			// The entry is new in the pull request; policy requires the
			// approval.
			equivalent:     "# header\ncodec/a.go\tCONDITIONALS_BOUNDARY\t1\treturn  x >= 0\tx is never 0 here\n",
			equivalentBase: "# header\n",
			reasons:        []string{"equivalent"},
			out:            []string{"Equivalent", "0 violations"},
		},
		{
			// Without a file at the base, every entry of the head is new.
			name: "equivalents_absent_at_base", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": changedA},
			report:     map[string][]testMutation{"a.go": lived(4)},
			equivalent: "codec/a.go\tCONDITIONALS_BOUNDARY\t1\treturn x >= 0\tx is never 0 here\n",
			reasons:    []string{"equivalent"},
		},
		{
			// Without a file at the head, there are no entries.
			name: "equivalents_absent_at_head", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": changedA},
			report:         map[string][]testMutation{"a.go": lived(4)},
			equivalentBase: "codec/a.go\tCONDITIONALS_BOUNDARY\t1\treturn x >= 0\tx is never 0 here\n",
			wantErr:        "gate", reasons: []string{"mutant_lived"},
			out: []string{"0 stale entries"},
		},
		{
			// A change to white space only is not a re-approval.
			name: "entry_whitespace_only_change", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": reformatted},
			report:         map[string][]testMutation{"a.go": lived(4)},
			equivalent:     "codec/a.go\tCONDITIONALS_BOUNDARY\t1\treturn   x > 0\t approved \n",
			equivalentBase: approvedEntry,
			wantErr:        "gate", reasons: []string{"mutant_lived"},
			out: []string{"re-approve the entry"},
		},
		{
			name: "stale_equivalent_entry", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": changedA},
			report: map[string][]testMutation{"a.go": lived(8)},
			// Unchanged entries; the one for a nested file counts for the
			// package by its prefix.
			equivalent: staleEntries, equivalentBase: staleEntries,
			reasons: []string{"stale_equivalent", "stale_equivalent"},
			out:     []string{"Stale", "line 1: codec/a.go", "line 4: codec/sub/x.go"},
		},
		{
			// The reviewer's exploit: an approved entry for A's mutant; the
			// pull request inserts Z with the same line above A, whose new
			// mutant takes ordinal 1 while A's mutant moves to an
			// unchanged line.
			name: "approved_entry_inherited_by_inserted_code", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": inserted},
			report:     map[string][]testMutation{"a.go": {{"CONDITIONALS_BOUNDARY", "LIVED", 4, 11}, {"CONDITIONALS_BOUNDARY", "LIVED", 8, 11}}},
			equivalent: approvedEntry, equivalentBase: approvedEntry,
			wantErr: "gate", reasons: []string{"mutant_lived"},
			out: []string{"codec/a.go:4:11 CONDITIONALS_BOUNDARY LIVED", "re-approve the entry", "0 stale entries"},
		},
		{
			// Reformatting keeps the normalised text but changes the line:
			// the unchanged entry no longer exempts the mutant.
			name: "unchanged_entry_reformatted_line", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": reformatted},
			report:     map[string][]testMutation{"a.go": lived(4)},
			equivalent: approvedEntry, equivalentBase: approvedEntry,
			wantErr: "gate", reasons: []string{"mutant_lived"},
			out: []string{"re-approve the entry"},
		},
		{
			name: "timeout_not_blocking", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": changedA},
			report:  map[string][]testMutation{"a.go": {{"CONDITIONALS_BOUNDARY", "TIMED OUT", 4, 11}, {"ARITHMETIC_BASE", "NOT VIABLE", 4, 3}}},
			reasons: []string{"mutant_not_viable", "mutant_timed_out"},
			out:     []string{"Not blocking"},
		},
		{
			name: "root_package", pkg: ".",
			base:    map[string]string{"a.go": mutDiffBase, "codec/a.go": mutDiffBase},
			head:    map[string]string{"a.go": changedA, "codec/a.go": mutDiffBase},
			report:  map[string][]testMutation{"a.go": lived(4)},
			wantErr: "gate", reasons: []string{"mutant_lived"},
			out: []string{"a.go:4:11"},
		},
		{
			name: "unknown_status", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": changedA},
			report:  map[string][]testMutation{"a.go": {{"CONDITIONALS_BOUNDARY", "RUNNABLE", 4, 11}}},
			wantErr: "unknown mutant status",
		},
		{
			name: "file_not_in_head", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": changedA},
			report:  map[string][]testMutation{"x.go": lived(4)},
			wantErr: "not in the head",
		},
		{
			name: "line_beyond_head", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": changedA},
			report:  map[string][]testMutation{"a.go": lived(40)},
			wantErr: "the head has",
		},
		{
			// changedA has 9 lines and a final line feed.
			name: "line_after_final_newline", pkg: "codec",
			base: map[string]string{"codec/a.go": mutDiffBase}, head: map[string]string{"codec/a.go": changedA},
			report:  map[string][]testMutation{"a.go": lived(10)},
			wantErr: "the head has 9 lines",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			baseFiles, headFiles := maps.Clone(tc.base), maps.Clone(tc.head)
			if tc.equivalentBase != "" {
				baseFiles[equivalentsPath] = tc.equivalentBase
			}
			switch {
			case tc.equivalent != "":
				headFiles[equivalentsPath] = tc.equivalent
			case tc.equivalentBase != "":
				headFiles[equivalentsPath] = "" // deleted in the head
			}
			dir, base, head := mutDiffRepo(t, baseFiles, headFiles)
			tmp := t.TempDir()
			mutants := filepath.Join(tmp, "mutation.json")
			if tc.report != nil {
				writeFiles(t, tmp, "mutation.json", gremlinsJSON(t, tc.report))
			}
			rp := filepath.Join(tmp, "report.json")
			args := []string{"-mutants", mutants, "-package", tc.pkg, "-base", base, "-head", head, "-repo", dir,
				"-report", rp, "-commit", head}
			var out bytes.Buffer
			err := runMutDiff(args, &out)
			data, rerr := os.ReadFile(rp)
			if rerr != nil {
				t.Fatalf("no report: %v", rerr)
			}
			r, derr := decodeReport(data)
			if derr != nil {
				t.Fatalf("invalid report: %v", derr)
			}
			if r.Gate != "mutdiff" || r.CommitSHA != head {
				t.Errorf("report gate %s commit %s", r.Gate, r.CommitSHA)
			}
			switch tc.wantErr {
			case "":
				if err != nil {
					t.Fatalf("error %v\n%s", err, out.String())
				}
				if r.Status != statusPassed || r.Category != categoryQualityRegression {
					t.Errorf("status %s category %s", r.Status, r.Category)
				}
			case "gate":
				if !errors.Is(err, errGate) {
					t.Fatalf("error %v, want the gate to fail\n%s", err, out.String())
				}
				if r.Status != statusFailed || r.Category != categoryQualityRegression {
					t.Errorf("status %s category %s", r.Status, r.Category)
				}
			default:
				if err == nil || errors.Is(err, errGate) || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %v, want an evaluation error with %q", err, tc.wantErr)
				}
				if r.Status != statusError || r.Category != categoryInfrastructure || r.Complete {
					t.Errorf("status %s category %s complete %t", r.Status, r.Category, r.Complete)
				}
				return
			}
			got := reasons(r)
			slices.Sort(got)
			if !slices.Equal(got, tc.reasons) {
				t.Errorf("reasons %q, want %q", got, tc.reasons)
			}
			for _, it := range r.Items {
				if it.Package != tc.pkg || it.File == "" || it.Name == "" {
					t.Errorf("item %+v", it)
				}
			}
			for _, want := range tc.out {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output lacks %q:\n%s", want, out.String())
				}
			}
		})
	}
}

// TestRunMutDiffEquivalentsReadError checks that a git error while
// reading the equivalents file is an evaluation error and never stands
// for an absent file: the tree of the head lists the file, but its blob
// object is gone.
func TestRunMutDiffEquivalentsReadError(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}
	entry := "codec/a.go\tCONDITIONALS_BOUNDARY\t1\treturn x >= 0\tunique to this test\n"
	dir, base, head := mutDiffRepo(t, map[string]string{"codec/a.go": mutDiffBase},
		map[string]string{"codec/a.go": strings.Replace(mutDiffBase, "x > 0", "x >= 0", 1), equivalentsPath: entry})
	out, err := exec.Command("git", "-C", dir, "rev-parse", head+":"+equivalentsPath).Output()
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSpace(string(out))
	if err := os.Remove(filepath.Join(dir, ".git", "objects", id[:2], id[2:])); err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	mutants := writeFiles(t, tmp, "mutation.json", gremlinsJSON(t, map[string][]testMutation{"a.go": {{"CONDITIONALS_BOUNDARY", "LIVED", 4, 11}}}))[0]
	rp := filepath.Join(tmp, "report.json")
	err = runMutDiff([]string{"-mutants", mutants, "-package", "codec", "-base", base, "-head", head, "-repo", dir,
		"-report", rp, "-commit", head}, &bytes.Buffer{})
	if err == nil || errors.Is(err, errGate) || !strings.Contains(err.Error(), "git show") {
		t.Fatalf("error %v, want a git error", err)
	}
	if r := readGateReport(t, rp); r.Status != statusError || r.Category != categoryInfrastructure {
		t.Errorf("status %s category %s", r.Status, r.Category)
	}
}

func TestMutantOrdinal(t *testing.T) {
	head := "package p\n\nfunc f(a, b int) bool {\n\tif a > 0 {\n\t\treturn true\n\t}\n\tif a > 0 {\n\t\treturn b > 0\n\t}\n\treturn false\n}\n"
	blob := func(rev, p string) ([]byte, bool, error) {
		if rev == "B" {
			return nil, false, nil
		}
		return []byte(head), true, nil
	}
	rep, err := parseGremlinsReport([]byte(gremlinsJSON(t, map[string][]testMutation{"p.go": {
		{"CONDITIONALS_BOUNDARY", "LIVED", 7, 7},
		{"CONDITIONALS_BOUNDARY", "LIVED", 4, 7},
		{"CONDITIONALS_NEGATION", "LIVED", 4, 7},
		{"CONDITIONALS_BOUNDARY", "LIVED", 8, 12},
	}})))
	if err != nil {
		t.Fatal(err)
	}
	res, err := EvaluateMutDiff(rep, "p", blob, "B", "H", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range res.Violations {
		got = append(got, equivalentEntry(m))
	}
	want := []string{
		"p/p.go\tCONDITIONALS_BOUNDARY\t1\tif a > 0 {\t<reason>",
		"p/p.go\tCONDITIONALS_NEGATION\t1\tif a > 0 {\t<reason>",
		"p/p.go\tCONDITIONALS_BOUNDARY\t2\tif a > 0 {\t<reason>",
		"p/p.go\tCONDITIONALS_BOUNDARY\t1\treturn b > 0\t<reason>",
	}
	if !slices.Equal(got, want) {
		t.Errorf("entries\n%q\nwant\n%q", got, want)
	}
}

func TestParseEquivalents(t *testing.T) {
	for _, bad := range []string{
		"a.go\tX\t1\ttext\n",
		"a.go\tX\t0\ttext\treason\n",
		"a.go\tX\tone\ttext\treason\n",
		"a.go\tX\t1\ttext\t \n",
		"a.go X 1 text reason\n",
	} {
		if _, err := ParseEquivalents(strings.NewReader(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	got, err := ParseEquivalents(strings.NewReader("# c\n\n  # indented\na.go\tX\t2\t  x  :=  y \twhy\r\n"))
	if err != nil || len(got) != 1 || got[0] != (Equivalent{File: "a.go", Type: "X", Ordinal: 2, Text: "x := y", Reason: "why", Line: 4}) {
		t.Errorf("%+v %v", got, err)
	}
}

func TestParseGremlinsMutants(t *testing.T) {
	for _, bad := range []string{
		`{}`,
		`{"test_efficacy": 1}`,
		`not json`,
		`{"test_efficacy": 1, "mutations_coverage": 1, "files": [{"file_name": "../x.go", "mutations": []}]}`,
		`{"test_efficacy": 1, "mutations_coverage": 1, "files": [{"file_name": "/x.go", "mutations": []}]}`,
		`{"test_efficacy": 1, "mutations_coverage": 1, "files": [{"file_name": "x.go", "mutations": [{"type": "X", "status": "LIVED", "line": 0, "column": 1}]}]}`,
		`{"test_efficacy": 1, "mutations_coverage": 1, "files": [{"file_name": "x.go", "mutations": [{"type": "", "status": "LIVED", "line": 1, "column": 1}]}]}`,
	} {
		if _, err := parseGremlinsReport([]byte(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if _, err := parseGremlinsReport([]byte(`{"test_efficacy": 0, "mutations_coverage": 0}`)); err != nil {
		t.Errorf("report without files: %v", err)
	}
}

func TestInPackage(t *testing.T) {
	for _, c := range []struct {
		file, pkg string
		want      bool
	}{
		{"codec/a.go", "codec", true},
		{"codec/sub/x.go", "codec", true},
		{"codecs/a.go", "codec", false},
		{"a.go", ".", true},
		{"codec/a.go", ".", false},
		{"internal/ccitt/ccitt.go", "internal/ccitt", true},
	} {
		if got := inPackage(c.file, c.pkg); got != c.want {
			t.Errorf("inPackage(%q, %q) = %t", c.file, c.pkg, got)
		}
	}
}

func TestRunMutDiffFlags(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for _, args := range [][]string{
		{"-package", "codec", "-base", sha, "-head", sha},
		{"-mutants", "x.json", "-base", sha, "-head", sha},
		{"-mutants", "x.json", "-package", "codec", "-base", "main", "-head", sha},
		{"-mutants", "x.json", "-package", "../codec", "-base", sha, "-head", sha},
		{"-mutants", "x.json", "-package", "codec/", "-base", sha, "-head", sha},
		{"-mutants", "x.json", "-package", "codec", "-base", sha, "-head", sha, "extra"},
		{"-mutants", "x.json", "-package", "codec", "-base", sha, "-head", sha, "-equivalent", ""},
		{"-mutants", "x.json", "-package", "codec", "-base", sha, "-head", sha, "-equivalent", "/abs/eq.txt"},
		{"-mutants", "x.json", "-package", "codec", "-base", sha, "-head", sha, "-equivalent", "../eq.txt"},
		{"-mutants", "x.json", "-package", "codec", "-base", sha, "-head", sha, "-report", "r.json", "-commit", strings.Repeat("b", 40)},
	} {
		if err := runMutDiff(args, &bytes.Buffer{}); err == nil || errors.Is(err, errGate) {
			t.Errorf("%q: error %v", args, err)
		}
	}
}

// TestRepoEquivalentsFile checks that the equivalents file of the
// repository parses, is a policy surface and does not select mutation
// testing.
func TestRepoEquivalentsFile(t *testing.T) {
	data, err := os.ReadFile("../../.github/quality/mutation-equivalent.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseEquivalents(bytes.NewReader(data)); err != nil {
		t.Error(err)
	}
	f, err := os.Open("../../.github/policy/surfaces.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	s, err := ParseSurfaces(f)
	if err != nil {
		t.Fatal(err)
	}
	if k := surfaceKind(s, ".github/quality/mutation-equivalent.txt"); k != "policy" {
		t.Errorf("surface kind %q, want policy", k)
	}
}
