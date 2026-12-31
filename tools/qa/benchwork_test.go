package main

import (
	"encoding/json"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeModule writes a module example.org/m with the given files (path
// relative to the module root and content) to a new temporary directory.
func writeModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files["go.mod"] = "module example.org/m\n\ngo 1.26\n"
	for p, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const benchBaseSrc = `package a

import "testing"

func BenchmarkSame(b *testing.B) {
	for b.Loop() {
		_ = 1 + 1
	}
}

func BenchmarkChanged(b *testing.B) {
	for b.Loop() {
		_ = make([]byte, 16)
	}
}

func BenchmarkComment(b *testing.B) {
	for b.Loop() {
		_ = 2
	}
}

func BenchmarkOld(b *testing.B) {
	for b.Loop() {
	}
}

func helper(b *testing.B) {}
`

const benchHeadSrc = `package a

import "testing"

func BenchmarkSame(b *testing.B) {
	for b.Loop() {
		_ = 1 + 1
	}
}

func BenchmarkChanged(b *testing.B) {
	for b.Loop() {
		_ = make([]byte, 4096)
	}
}

// BenchmarkComment gained a comment, a blank line and nothing else.
func BenchmarkComment(b *testing.B) {
	// The loop is unchanged.

	for b.Loop() {
		_ = 2 // two
	}
}

func BenchmarkNew(b *testing.B) {
	for b.Loop() {
	}
}

func helper(b *testing.B) { b.Helper() }
`

func TestRunBenchWork(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"a/a.go":       "package a\n",
		"a/a_test.go":  benchBaseSrc,
		"x/x_test.go":  "package x_test\n\nimport \"testing\"\n\nfunc BenchmarkX(b *testing.B) {\n\tfor b.Loop() {\n\t}\n}\n",
		"root_test.go": "package m\n\nimport \"testing\"\n\nfunc BenchmarkR(b *testing.B) {\n\tfor b.Loop() {\n\t}\n}\n",
	})
	gitCmd(t, dir, "init", "-q")
	gitCmd(t, dir, "add", ".")
	gitCmd(t, dir, "commit", "-q", "-m", "base")
	base := gitRev(t, dir)
	// The head is the working tree, without a commit.
	for p, src := range map[string]string{
		"a/a_test.go":  benchHeadSrc,
		"x/x_test.go":  "package x_test\n\nimport \"testing\"\n\nfunc BenchmarkX(b *testing.B) {\n\tb.ReportAllocs()\n\tfor b.Loop() {\n\t}\n}\n",
		"root_test.go": "package m\n\nimport \"testing\"\n\nfunc BenchmarkR(b *testing.B) {\n\tfor b.Loop() {\n\t\t_ = 1\n\t}\n}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, p), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(t.TempDir(), "workload.txt")
	if err := runBenchWork([]string{"-base", base, "-repo", dir, "-out", out}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	names, err := parseWorkload(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	// BenchmarkSame and BenchmarkComment are unchanged, BenchmarkOld and
	// BenchmarkNew (a rename) are removed and new, helper is no benchmark.
	want := []string{"example.org/m/BenchmarkR", "example.org/m/a/BenchmarkChanged", "example.org/m/x/BenchmarkX"}
	if !slices.Equal(names, want) {
		t.Errorf("workload file %q, want %q", data, want)
	}
	if err := runBenchWork([]string{"-repo", dir, "-out", out}); err == nil {
		t.Error("no error without -base")
	}
}

func TestParseWorkload(t *testing.T) {
	got, err := parseWorkload(strings.NewReader("# comment\n\nexample.org/m/BenchmarkA\n  example.org/m/BenchmarkB  \n"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"example.org/m/BenchmarkA", "example.org/m/BenchmarkB"}) {
		t.Errorf("got %q", got)
	}
	for _, bad := range []string{"example.org/m/BenchmarkA extra\n", "example.org/m/TestA\n"} {
		if _, err := parseWorkload(strings.NewReader(bad)); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestCompareBenchWorkloadChanged(t *testing.T) {
	const sub = "example.org/lerc/BenchmarkDecode/v6_uint8.lerc2"
	base := map[string][]Sample{g4: samples("allocs", 1), sub: samples("B", 100)}
	head := map[string][]Sample{g4: samples("allocs", 5), sub: samples("B", 900)}
	_, fails := compare(t, base, head, benchCfg)
	if len(fails) != 2 {
		t.Fatalf("failures %q without workload changes, want 2", fails)
	}
	cfg := benchCfg
	cfg.WorkloadChanged = []string{g4, "example.org/lerc/BenchmarkDecode"}
	report, fails := compare(t, base, head, cfg)
	if len(fails) != 0 {
		t.Errorf("failures %q, want none for changed workloads", fails)
	}
	if strings.Count(report, "| workload_changed |") != 2 {
		t.Errorf("report does not mark both benchmarks workload_changed:\n%s", report)
	}
	// A name prefix that is not a whole benchmark name does not match.
	cfg.WorkloadChanged = []string{"example.org/lerc/BenchmarkDec"}
	if _, fails := compare(t, base, head, cfg); len(fails) != 2 {
		t.Errorf("failures %q, want 2 for a partial name", fails)
	}
}

func TestCompareBenchWorkloadChangedTime(t *testing.T) {
	cfg := mwCfg
	cfg.WorkloadChanged = []string{g4}
	report, fails := compare(t, map[string][]Sample{g4: spread(1000, 10)}, map[string][]Sample{g4: spread(2000, 10)}, cfg)
	if len(fails) != 0 || !strings.Contains(report, "workload_changed") {
		t.Errorf("failures %q, report:\n%s", fails, report)
	}
	// A changed workload leaves the Holm family, like an excluded benchmark.
	vs, err := TimeVerdicts(map[string][]Sample{g4: spread(1000, 10)}, map[string][]Sample{g4: spread(2000, 10)}, cfg)
	if err != nil || len(vs) != 0 {
		t.Errorf("verdicts %+v, error %v; want none", vs, err)
	}
}

func TestRunBenchWorkload(t *testing.T) {
	dir := t.TempDir()
	cfg := dir + "/bench.txt"
	os.WriteFile(cfg, []byte("bytes-tolerance-pct 1\ntime-tolerance-pct 12\n"), 0o644)
	base := dir + "/base.txt"
	os.WriteFile(base, []byte("pkg: example.org/p\nBenchmarkX-2  10  100 ns/op  0 B/op  0 allocs/op\n"), 0o644)
	head := dir + "/head.txt"
	os.WriteFile(head, []byte("pkg: example.org/p\nBenchmarkX-2  10  100 ns/op  0 B/op  3 allocs/op\n"), 0o644)
	if err := runBench([]string{"-base", base, "-head", head, "-config", cfg}); err == nil {
		t.Error("no failure without the workload file")
	}
	work := dir + "/workload.txt"
	os.WriteFile(work, []byte("example.org/p/BenchmarkX\n"), 0o644)
	report := dir + "/report-bench.json"
	if err := runBench([]string{"-base", base, "-head", head, "-config", cfg, "-workload", work, "-report", report, "-commit", strings.Repeat("a", 40)}); err != nil {
		t.Errorf("error %v with the workload file", err)
	}
	data, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var r Report
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	if r.Status != statusPassed || len(r.Items) != 1 || r.Items[0].Reason != "workload_changed" || r.Items[0].Name != "example.org/p/BenchmarkX" {
		t.Errorf("report status %s, items %+v; want passed with one workload_changed item", r.Status, r.Items)
	}
	if err := runBench([]string{"-base", base, "-head", head, "-config", cfg, "-workload", dir + "/missing.txt"}); err == nil {
		t.Error("no error for a missing workload file")
	}
}

func TestBenchSourceBodiesTestingQualifier(t *testing.T) {
	for _, tt := range []struct {
		name, src string
		want      []string
	}{
		{"plain", "package a\n\nimport \"testing\"\n\nfunc BenchmarkA(b *testing.B) {}\n", []string{"BenchmarkA"}},
		{"alias", "package a\n\nimport tt \"testing\"\n\nfunc BenchmarkA(b *tt.B) {}\n", []string{"BenchmarkA"}},
		{"dot", "package a\n\nimport . \"testing\"\n\nfunc BenchmarkA(b *B) {}\n", []string{"BenchmarkA"}},
		// Another package's B, a lower-case suffix, a method and a missing
		// import of testing are no benchmarks.
		{"other", "package a\n\nimport (\n\t\"testing\"\n\tx \"example.org/x\"\n)\n\nvar _ testing.TB\n\nfunc BenchmarkA(b *x.B) {}\n", nil},
		{"lower", "package a\n\nimport \"testing\"\n\nfunc Benchmarka(b *testing.B) {}\n", nil},
		{"method", "package a\n\nimport \"testing\"\n\ntype T struct{}\n\nfunc (T) BenchmarkA(b *testing.B) {}\n", nil},
		{"unimported", "package a\n\nfunc BenchmarkA(b *testing.B) {}\n", nil},
	} {
		got, err := benchSourceBodies(tt.name, []byte(tt.src))
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if names := slices.Sorted(maps.Keys(got)); !slices.Equal(names, tt.want) {
			t.Errorf("%s: benchmarks %q, want %q", tt.name, names, tt.want)
		}
	}
}

func TestBenchChanges(t *testing.T) {
	files := map[string]string{
		"B:a/a_test.go": benchBaseSrc, "H:a/a_test.go": benchHeadSrc,
		"B:d/d_test.go": benchBaseSrc,
		"H:n/n_test.go": benchHeadSrc,
	}
	got, err := benchChanges([]Change{{'M', "a/a_test.go", ""}, {'D', "d/d_test.go", ""}, {'A', "n/n_test.go", ""}}, memRead(files), "B", "H")
	if err != nil {
		t.Fatal(err)
	}
	want := []benchChange{
		{Path: "a/a_test.go", Func: "BenchmarkChanged"},
		{Path: "a/a_test.go", Func: "BenchmarkOld", Removed: true},
		{Path: "d/d_test.go", Func: "BenchmarkChanged", Removed: true},
		{Path: "d/d_test.go", Func: "BenchmarkComment", Removed: true},
		{Path: "d/d_test.go", Func: "BenchmarkOld", Removed: true},
		{Path: "d/d_test.go", Func: "BenchmarkSame", Removed: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("changes %+v, want %+v", got, want)
	}
	if _, err := benchChanges([]Change{{'M', "a/a_test.go", ""}}, memRead(map[string]string{}), "B", "H"); err == nil {
		t.Error("no error for a file that cannot be read")
	}
}

// TestWorkloadKeysSubsetOfPolicy checks the invariant between qa benchwork
// and qa policy: every benchmark that qa bench treats as workload_changed
// has a policy finding, also for changes that try to avoid one.
func TestWorkloadKeysSubsetOfPolicy(t *testing.T) {
	surfaces, _ := ParseSurfaces(strings.NewReader(testSurfaces))
	files := map[string]string{
		"B:a/a_test.go": benchBaseSrc, "H:a/a_test.go": benchHeadSrc,
		// A rename between test files with a changed body.
		"B:r/old_test.go": benchBaseSrc, "H:s/new_test.go": benchHeadSrc,
		// A rename to a file that is no test file and into an ignored
		// directory: the benchmarks are removed.
		"B:t/t_test.go": benchBaseSrc, "H:t/t.go": benchHeadSrc,
		"B:u/u_test.go": benchBaseSrc, "H:_u/u_test.go": benchHeadSrc,
		// A rename out of an ignored directory: only new benchmarks.
		"B:_v/v_test.go": benchBaseSrc, "H:v/v_test.go": benchHeadSrc,
		// A head that does not parse removes the benchmarks of the base.
		"B:w/w_test.go": benchBaseSrc, "H:w/w_test.go": "package w\n\nfunc BenchmarkSame(b *testing.B) {\n",
		"B:c/c_test.go": benchBaseSrc, "H:c/c_test.go": benchBaseSrc + "\n// comment\n",
	}
	changes := []Change{
		{'M', "a/a_test.go", ""}, {'R', "s/new_test.go", "r/old_test.go"}, {'R', "t/t.go", "t/t_test.go"},
		{'R', "_u/u_test.go", "u/u_test.go"}, {'R', "v/v_test.go", "_v/v_test.go"}, {'M', "w/w_test.go", ""},
		{'M', "c/c_test.go", ""},
	}
	read := memRead(files)
	keys, err := workloadKeys(changes, read, "B", "H", "example.org/m")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"example.org/m/a/BenchmarkChanged", "example.org/m/s/BenchmarkChanged"}; !slices.Equal(keys, want) {
		t.Errorf("workload keys %q, want %q", keys, want)
	}
	findings, err := EvaluatePolicy(changes, read, regularMode, surfaces, "B", "H")
	if err != nil {
		t.Fatal(err)
	}
	covered := map[string]bool{}
	removed := 0
	for _, f := range findings {
		if f.Reason != "bench_workload_changed" || !f.NeedsAuth {
			continue
		}
		if fn, ok := strings.CutSuffix(f.Detail, ": body changed"); ok {
			covered["example.org/m/"+path.Dir(f.Path)+"/"+fn] = true
		} else {
			removed++
		}
	}
	for _, k := range keys {
		if !covered[k] {
			t.Errorf("%s is workload_changed in qa bench but has no policy finding", k)
		}
	}
	// a, r->s, t, u and w each remove BenchmarkOld or all four benchmarks.
	if removed != 1+1+4+4+4 {
		t.Errorf("%d removal findings, want 14: %+v", removed, findings)
	}
}

func TestModulePath(t *testing.T) {
	if m, err := modulePath([]byte("// x\nmodule example.org/m\n\ngo 1.26\n")); err != nil || m != "example.org/m" {
		t.Errorf("module %q, error %v", m, err)
	}
	if _, err := modulePath([]byte("go 1.26\n")); err == nil {
		t.Error("no error without a module line")
	}
}
