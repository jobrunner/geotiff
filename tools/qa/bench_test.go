package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const g4 = "github.com/jobrunner/geotiff/internal/ccitt/BenchmarkDecodeG4"

func TestParseBench(t *testing.T) {
	f, err := os.Open("testdata/bench-real.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := parseBench(f)
	if err != nil {
		t.Fatal(err)
	}
	want := []Sample{{NsPerOp: 1450462, BytesPerOp: 40960, AllocsPerOp: 1}, {NsPerOp: 1056152, BytesPerOp: 40960, AllocsPerOp: 1}}
	if s := got[g4]; len(s) != 2 || s[0] != want[0] || s[1] != want[1] {
		t.Errorf("%s: %+v, want %+v", g4, s, want)
	}
	utm := got["github.com/jobrunner/geotiff/crs/BenchmarkFromWGS84UTM"]
	if len(utm) != 2 || utm[1] != (Sample{NsPerOp: 382.5, BytesPerOp: 19, AllocsPerOp: 0}) {
		t.Errorf("FromWGS84UTM: %+v", utm)
	}
	if len(got) != 2 {
		t.Errorf("got %d benchmarks, want 2", len(got))
	}
}

func TestParseBenchSubBenchmark(t *testing.T) {
	in := "pkg: example.org/lerc\nBenchmarkDecode/v6_uint8.lerc2-10  100  75733 ns/op  51968 B/op  17 allocs/op\n"
	got, err := parseBench(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if s := got["example.org/lerc/BenchmarkDecode/v6_uint8.lerc2"]; len(s) != 1 || s[0].AllocsPerOp != 17 {
		t.Errorf("got %+v", got)
	}
}

func samples(field string, vals ...float64) []Sample {
	out := make([]Sample, len(vals))
	for i, v := range vals {
		s := Sample{NsPerOp: 1000, BytesPerOp: 40960, AllocsPerOp: 1}
		switch field {
		case "ns":
			s.NsPerOp = v
		case "B":
			s.BytesPerOp = v
		case "allocs":
			s.AllocsPerOp = v
		}
		out[i] = s
	}
	return out
}

var benchCfg = BenchConfig{BytesTolerancePct: 0.1, TimeTolerancePct: 10}

func TestAllocsIncreaseFails(t *testing.T) {
	_, fails := compare(t, map[string][]Sample{g4: samples("allocs", 56, 56)}, map[string][]Sample{g4: samples("allocs", 57, 56)}, benchCfg)
	if len(fails) != 1 || !strings.Contains(fails[0], "allocs/op") {
		t.Errorf("failures %q, want one allocs/op failure", fails)
	}
}

func TestBytesWithinTolerance(t *testing.T) {
	base := samples("B", 40960, 40960, 40960, 40960, 40960, 40992)
	head := samples("B", 40961, 40961, 40961, 40961, 40961, 40961)
	if _, fails := compare(t, map[string][]Sample{g4: base}, map[string][]Sample{g4: head}, benchCfg); len(fails) != 0 {
		t.Errorf("failures %q, want none", fails)
	}
}

func TestBytesBeyondTolerance(t *testing.T) {
	_, fails := compare(t, map[string][]Sample{g4: samples("B", 40960, 40960, 40960)}, map[string][]Sample{g4: samples("B", 41984, 41984, 41984)}, benchCfg)
	if len(fails) != 1 || !strings.Contains(fails[0], "B/op") {
		t.Errorf("failures %q, want one B/op failure", fails)
	}
}

func TestTimeReportOnly(t *testing.T) {
	report, fails := compare(t, map[string][]Sample{g4: samples("ns", 1000, 1000, 1000)}, map[string][]Sample{g4: samples("ns", 1300, 1300, 1300)}, benchCfg)
	if len(fails) != 0 {
		t.Errorf("failures %q, want none while TimeBlocking is false", fails)
	}
	if !strings.Contains(report, "+30.0 %") {
		t.Errorf("report does not show +30.0 %%:\n%s", report)
	}
}

func TestTimeBlocking(t *testing.T) {
	cfg := benchCfg
	cfg.TimeBlocking = true
	_, fails := compare(t, map[string][]Sample{g4: samples("ns", 1000, 1000, 1000)}, map[string][]Sample{g4: samples("ns", 1300, 1300, 1300)}, cfg)
	if len(fails) != 1 || !strings.Contains(fails[0], "ns/op") {
		t.Errorf("failures %q, want one ns/op failure", fails)
	}
}

func TestOneSidedBenchmark(t *testing.T) {
	report, fails := compare(t, map[string][]Sample{}, map[string][]Sample{g4: samples("allocs", 9)}, benchCfg)
	if len(fails) != 0 || !strings.Contains(report, "new") {
		t.Errorf("failures %q, report %q", fails, report)
	}
}

func TestRemovedBenchmark(t *testing.T) {
	const sub = "example.org/lerc/BenchmarkDecode/v6_uint8.lerc2"
	other := "example.org/lerc/BenchmarkDecode/v7_float.lerc2"
	// Removed without an exclusion: fails, also for a sub-benchmark and
	// while the time gate is not blocking.
	base := map[string][]Sample{g4: samples("allocs", 9), sub: samples("allocs", 1), other: samples("allocs", 1)}
	head := map[string][]Sample{other: samples("allocs", 1)}
	report, fails, err := benchFailures(base, head, benchCfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(fails) != 2 {
		t.Fatalf("failures %+v, want two removed benchmarks", fails)
	}
	for i, n := range []string{sub, g4} {
		f := fails[i]
		if f.item.Name != n || f.item.Reason != "removed" || !strings.Contains(f.item.Expected, "add an approved exclude entry") {
			t.Errorf("failure %d: %+v", i, f.item)
		}
	}
	if strings.Count(report, "| removed |") != 2 {
		t.Errorf("report:\n%s", report)
	}
	// Removed with an exclusion: reported, not failed.
	cfg := benchCfg
	cfg.Exclude = []string{g4, sub}
	report, fails, err = benchFailures(base, head, cfg)
	if err != nil || len(fails) != 0 {
		t.Errorf("failures %+v, error %v; want none for excluded benchmarks", fails, err)
	}
	if strings.Count(report, "| removed (excluded) |") != 2 {
		t.Errorf("report:\n%s", report)
	}
	// Renamed: the old name fails as removed, the new one is reported.
	renamed := map[string][]Sample{"example.org/p/BenchmarkNew": samples("allocs", 9)}
	report, fails, err = benchFailures(map[string][]Sample{g4: samples("allocs", 9)}, renamed, benchCfg)
	if err != nil || len(fails) != 1 || fails[0].item.Name != g4 {
		t.Errorf("failures %+v, error %v; want the old name removed", fails, err)
	}
	if !strings.Contains(report, "| example.org/p/BenchmarkNew | new |") {
		t.Errorf("report:\n%s", report)
	}
}

func TestExclude(t *testing.T) {
	cfg := benchCfg
	cfg.Exclude = []string{g4}
	_, fails := compare(t, map[string][]Sample{g4: samples("allocs", 1)}, map[string][]Sample{g4: samples("allocs", 5)}, cfg)
	if len(fails) != 0 {
		t.Errorf("failures %q, want none for an excluded benchmark", fails)
	}
}

func TestReadBenchConfig(t *testing.T) {
	p := t.TempDir() + "/bench.txt"
	os.WriteFile(p, []byte("# comment\nbytes-tolerance-pct 0.5\ntime-tolerance-pct 12\ntime-blocking true\nexclude a/BenchmarkX\nexclude b/BenchmarkY\n"), 0o644)
	cfg, err := readBenchConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BytesTolerancePct != 0.5 || cfg.TimeTolerancePct != 12 || !cfg.TimeBlocking || len(cfg.Exclude) != 2 {
		t.Errorf("config %+v", cfg)
	}
	os.WriteFile(p, []byte("unknown 1\n"), 0o644)
	if _, err := readBenchConfig(p); err == nil {
		t.Error("unknown key: no error")
	}
}

func TestTimeAtToleranceBoundary(t *testing.T) {
	cfg := BenchConfig{BytesTolerancePct: 1, TimeTolerancePct: 12, TimeBlocking: true}
	_, fails := compare(t, map[string][]Sample{g4: samples("ns", 1000)}, map[string][]Sample{g4: samples("ns", 1120)}, cfg)
	if len(fails) != 0 {
		t.Errorf("rise of exactly 12 %%: failures %q, want none", fails)
	}
	_, fails = compare(t, map[string][]Sample{g4: samples("ns", 1000)}, map[string][]Sample{g4: samples("ns", 1121)}, cfg)
	if len(fails) != 1 {
		t.Errorf("rise of 12.1 %%: failures %q, want one", fails)
	}
}

func TestBenchConfigRejectsInvalidTolerances(t *testing.T) {
	p := t.TempDir() + "/bench.txt"
	for _, line := range []string{"bytes-tolerance-pct NaN", "time-tolerance-pct +Inf", "bytes-tolerance-pct -1"} {
		os.WriteFile(p, []byte(line+"\n"), 0o644)
		if _, err := readBenchConfig(p); err == nil {
			t.Errorf("%q: no error", line)
		}
	}
}

func TestRunBenchRejectsEmptySide(t *testing.T) {
	dir := t.TempDir()
	cfg := dir + "/bench.txt"
	os.WriteFile(cfg, []byte("bytes-tolerance-pct 1\ntime-tolerance-pct 12\n"), 0o644)
	full := dir + "/full.txt"
	os.WriteFile(full, []byte("pkg: example.org/p\nBenchmarkX-2  10  100 ns/op  0 B/op  0 allocs/op\n"), 0o644)
	empty := dir + "/empty.txt"
	os.WriteFile(empty, nil, 0o644)
	for _, pair := range [][2]string{{empty, empty}, {empty, full}, {full, empty}} {
		if err := runBench([]string{"-base", pair[0], "-head", pair[1], "-config", cfg}); err == nil {
			t.Errorf("base %s, head %s: no error", pair[0], pair[1])
		}
	}
}

// compare calls compareBench and fails the test on an error.
func compare(t *testing.T, base, head map[string][]Sample, cfg BenchConfig) (string, []string) {
	t.Helper()
	report, fails, err := compareBench(base, head, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return report, fails
}

// mwCfg is a significance-test configuration for the unit tests.
var mwCfg = BenchConfig{BytesTolerancePct: 1, TimeTolerancePct: 22, TimeBlocking: true,
	TimeMethod: "mann-whitney", TimeAlpha: 0.05, TimeMinEffectPct: 5, TimeMinRounds: 10}

// spread returns n ns/op samples around center, 0.1 % apart.
func spread(center float64, n int) []Sample {
	vals := make([]float64, n)
	for i := range vals {
		vals[i] = center * (1 + 0.001*float64(i-n/2))
	}
	return samples("ns", vals...)
}

func TestCompareBenchSignificance(t *testing.T) {
	const other = "example.org/p/BenchmarkOther"
	t.Run("too_few_rounds", func(t *testing.T) {
		_, _, err := compareBench(map[string][]Sample{g4: spread(1000, 9)}, map[string][]Sample{g4: spread(1000, 10)}, mwCfg)
		if err == nil || !strings.Contains(err.Error(), g4) {
			t.Errorf("error %v, want one naming %s", err, g4)
		}
	})
	t.Run("too_few_rounds_excluded", func(t *testing.T) {
		cfg := mwCfg
		cfg.Exclude = []string{g4}
		base := map[string][]Sample{g4: spread(1000, 3), other: spread(1000, 10)}
		head := map[string][]Sample{g4: spread(1000, 3), other: spread(1000, 10)}
		if _, fails, err := compareBench(base, head, cfg); err != nil || len(fails) != 0 {
			t.Errorf("failures %q, error %v, want none for an excluded benchmark", fails, err)
		}
	})
	t.Run("too_few_rounds_not_blocking", func(t *testing.T) {
		// A report-only time gate must not stop the job.
		cfg := mwCfg
		cfg.TimeBlocking = false
		report, fails, err := compareBench(map[string][]Sample{g4: spread(1000, 3)}, map[string][]Sample{g4: spread(1500, 3)}, cfg)
		if err != nil || len(fails) != 0 || !strings.Contains(report, "+50.0 %") {
			t.Errorf("failures %q, error %v, report:\n%s\nwant a report without failures or error", fails, err, report)
		}
	})
	t.Run("zero_base_median", func(t *testing.T) {
		_, _, err := compareBench(map[string][]Sample{g4: spread(0, 10)}, map[string][]Sample{g4: spread(1000, 10)}, mwCfg)
		if err == nil || !strings.Contains(err.Error(), g4) {
			t.Errorf("error %v, want one naming %s", err, g4)
		}
	})
	t.Run("tolerance_method_unchanged", func(t *testing.T) {
		cfg := mwCfg
		cfg.TimeMethod = "tolerance"
		// Three rounds pass, as time-min-rounds applies to mann-whitney only.
		_, fails := compare(t, map[string][]Sample{g4: samples("ns", 1000, 1000, 1000)}, map[string][]Sample{g4: samples("ns", 1230, 1230, 1230)}, cfg)
		if len(fails) != 1 || !strings.Contains(fails[0], "more than 22.0 %") {
			t.Errorf("failures %q, want one tolerance failure", fails)
		}
		_, fails = compare(t, map[string][]Sample{g4: samples("ns", 1000, 1000, 1000)}, map[string][]Sample{g4: samples("ns", 1200, 1200, 1200)}, cfg)
		if len(fails) != 0 {
			t.Errorf("failures %q, want none within the tolerance", fails)
		}
	})
	t.Run("significant_and_large", func(t *testing.T) {
		report, fails := compare(t, map[string][]Sample{g4: spread(1000, 10)}, map[string][]Sample{g4: spread(1100, 10)}, mwCfg)
		if len(fails) != 1 || !strings.Contains(fails[0], "ns/op") {
			t.Errorf("failures %q, want one ns/op failure", fails)
		}
		if !strings.Contains(report, "| p (Holm) | verdict |") || !strings.Contains(report, "regression") {
			t.Errorf("report lacks the p (Holm) and verdict columns:\n%s", report)
		}
	})
	t.Run("significant_but_small", func(t *testing.T) {
		report, fails := compare(t, map[string][]Sample{g4: spread(1000, 10)}, map[string][]Sample{g4: spread(1030, 10)}, mwCfg)
		if len(fails) != 0 {
			t.Errorf("failures %q, want none below the minimum effect", fails)
		}
		if !strings.Contains(report, "below min effect") {
			t.Errorf("report does not mark the rise as below the minimum effect:\n%s", report)
		}
	})
	t.Run("large_but_not_significant", func(t *testing.T) {
		// Interleaved values: the head median is 20 % higher, but the
		// rank sums barely differ.
		base := samples("ns", 1000, 1000, 1000, 1000, 1000, 2000, 2000, 2000, 2000, 2000)
		head := samples("ns", 1000, 1000, 1000, 1000, 1600, 2000, 2000, 2000, 2000, 2000)
		base[0].NsPerOp, head[0].NsPerOp = 1001, 999
		report, fails := compare(t, map[string][]Sample{g4: base}, map[string][]Sample{g4: head}, mwCfg)
		if len(fails) != 0 {
			t.Errorf("failures %q, want none without significance", fails)
		}
		if !strings.Contains(report, "not significant") {
			t.Errorf("report lacks the hint on the non-significant rise:\n%s", report)
		}
	})
	t.Run("not_blocking", func(t *testing.T) {
		cfg := mwCfg
		cfg.TimeBlocking = false
		if _, fails := compare(t, map[string][]Sample{g4: spread(1000, 10)}, map[string][]Sample{g4: spread(1500, 10)}, cfg); len(fails) != 0 {
			t.Errorf("failures %q, want none while time-blocking is false", fails)
		}
	})
	t.Run("allocs_unchanged", func(t *testing.T) {
		head := spread(1000, 10)
		head[3].AllocsPerOp = 2
		_, fails := compare(t, map[string][]Sample{g4: spread(1000, 10)}, map[string][]Sample{g4: head}, mwCfg)
		if len(fails) != 1 || !strings.Contains(fails[0], "allocs/op") {
			t.Errorf("failures %q, want one allocs/op failure", fails)
		}
	})
}

func TestTimeVerdictsHolmFamily(t *testing.T) {
	// The excluded benchmark is not part of the Holm family: two
	// benchmarks with p = 1/184756 each give p (Holm) = 2/184756.
	const a, b, x = "p/BenchmarkA", "p/BenchmarkB", "p/BenchmarkX"
	cfg := mwCfg
	cfg.Exclude = []string{x}
	base := map[string][]Sample{a: spread(1000, 10), b: spread(1000, 10), x: spread(1000, 10)}
	head := map[string][]Sample{a: spread(1100, 10), b: spread(1100, 10), x: spread(1100, 10)}
	v, err := TimeVerdicts(base, head, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(v) != 2 || v[0].Name != a || v[1].Name != b {
		t.Fatalf("verdicts %+v, want A and B", v)
	}
	for _, tv := range v {
		if !near(tv.P, 1.0/184756, 1e-12) || !near(tv.PAdj, 2.0/184756, 1e-12) || !near(tv.Ratio, 1.1, 1e-12) || !tv.Fail {
			t.Errorf("verdict %+v, want P 1/184756, PAdj 2/184756, ratio 1.1, Fail", tv)
		}
	}
}

func TestReadBenchConfigSignificance(t *testing.T) {
	cfg, err := parseBenchConfig("bench.txt", strings.NewReader("time-method mann-whitney\ntime-alpha 0.05\ntime-min-effect-pct 7.5\ntime-min-rounds 10\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TimeMethod != "mann-whitney" || cfg.TimeAlpha != 0.05 || cfg.TimeMinEffectPct != 7.5 || cfg.TimeMinRounds != 10 {
		t.Errorf("config %+v", cfg)
	}
	for _, in := range []string{
		"time-method median\n",
		"time-alpha 0\n", "time-alpha 1\n", "time-alpha NaN\n",
		"time-min-effect-pct -1\n",
		"time-min-rounds 0\n", "time-min-rounds 2.5\n",
		"time-method mann-whitney\ntime-min-rounds 10\n",
		"time-method mann-whitney\ntime-alpha 0.05\n",
	} {
		if _, err := parseBenchConfig("bench.txt", strings.NewReader(in)); err == nil {
			t.Errorf("%q: no error", in)
		}
	}
}

// calibratedCfg holds the parameters of .github/quality/bench.txt with
// the significance-test values calibrated on the A/A runs in
// testdata/bench/aa (TestTimeVerdictAA, TestTimeVerdictInjected).
var calibratedCfg = BenchConfig{BytesTolerancePct: 1, TimeTolerancePct: 22, TimeBlocking: true, TimeMethod: timeMannWhitney,
	TimeAlpha: 0.05, TimeMinEffectPct: 5, TimeMinRounds: 10,
	Exclude: []string{"github.com/jobrunner/geotiff/BenchmarkReadWindowUncached"}}

type aaRun struct {
	id         string
	base, head map[string][]Sample
}

// loadAA reads the five A/A runs of bench.yml (base = head, 10 rounds of
// 200ms per side) from testdata/bench/aa.
func loadAA(t *testing.T) []aaRun {
	t.Helper()
	dirs, err := filepath.Glob("testdata/bench/aa/*")
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 5 {
		t.Fatalf("found %d A/A runs, want 5", len(dirs))
	}
	var runs []aaRun
	for _, d := range dirs {
		var sides [2]map[string][]Sample
		for i, name := range []string{"bench-base.txt", "bench-head.txt"} {
			f, err := os.Open(filepath.Join(d, name))
			if err != nil {
				t.Fatal(err)
			}
			sides[i], err = parseBench(f)
			_ = f.Close()
			if err != nil {
				t.Fatal(err)
			}
			if len(sides[i]) != 23 {
				t.Fatalf("%s/%s: %d benchmarks, want 23", d, name, len(sides[i]))
			}
		}
		runs = append(runs, aaRun{filepath.Base(d), sides[0], sides[1]})
	}
	return runs
}

func TestTimeVerdictAA(t *testing.T) {
	for _, r := range loadAA(t) {
		v, err := TimeVerdicts(r.base, r.head, calibratedCfg)
		if err != nil {
			t.Fatal(err)
		}
		if len(v) != 22 {
			t.Errorf("run %s: %d verdicts, want 22 (23 benchmarks, one excluded)", r.id, len(v))
		}
		for _, tv := range v {
			if tv.Fail {
				t.Errorf("run %s: A/A failure %+v", r.id, tv)
			}
		}
		if _, fails := compare(t, r.base, r.head, calibratedCfg); len(fails) != 0 {
			t.Errorf("run %s: compareBench failures %q", r.id, fails)
		}
	}
}

func TestTimeVerdictInjected(t *testing.T) {
	// Documented detection limit: a slowdown by 25 % of any single
	// benchmark fails in every A/A run; by 15 %, 19 of the 22 benchmarks
	// fail in every run; by 10 %, 12 of them.
	runs := loadAA(t)
	detected := map[float64]int{}
	for _, factor := range []float64{1.10, 1.15, 1.25, 1.50} {
		for _, n := range slices.Sorted(maps.Keys(runs[0].base)) {
			if slices.Contains(calibratedCfg.Exclude, n) {
				continue
			}
			all := true
			for _, r := range runs {
				head := maps.Clone(r.head)
				s := slices.Clone(head[n])
				for i := range s {
					s[i].NsPerOp *= factor
				}
				head[n] = s
				v, err := TimeVerdicts(r.base, head, calibratedCfg)
				if err != nil {
					t.Fatal(err)
				}
				i := slices.IndexFunc(v, func(tv TimeVerdict) bool { return tv.Name == n })
				if !v[i].Fail {
					all = false
					if factor >= 1.25 {
						t.Errorf("run %s: %s ×%.2f not detected: %+v", r.id, n, factor, v[i])
					}
				}
			}
			if all {
				detected[factor]++
			}
		}
	}
	if detected[1.10] < 12 {
		t.Errorf("×1.10 detected in every run for %d benchmarks, want at least 12", detected[1.10])
	}
	if detected[1.15] < 19 {
		t.Errorf("×1.15 detected in every run for %d benchmarks, want at least 19", detected[1.15])
	}
}

// temporaryExclude lists exclude entries of .github/quality/bench.txt that
// are not part of the calibration. BenchmarkSampleUncached is excluded for
// pull request #44 only, whose regenerated fixture lost a stored DEFLATE
// tile; the entry is removed together with the bench.txt line in the pull
// request that follows #44.
var temporaryExclude = []string{"github.com/jobrunner/geotiff/BenchmarkSampleUncached"}

// TestBenchConfigCalibrated keeps .github/quality/bench.txt and the
// calibrated parameters of TestTimeVerdictAA and TestTimeVerdictInjected
// in step. The exclude entries of bench.txt must be exactly the calibrated
// ones followed by temporaryExclude, so neither an unknown exclusion nor a
// stale temporary entry passes.
func TestBenchConfigCalibrated(t *testing.T) {
	cfg, err := readBenchConfig("../../.github/quality/bench.txt")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BytesTolerancePct != calibratedCfg.BytesTolerancePct || cfg.TimeTolerancePct != calibratedCfg.TimeTolerancePct ||
		cfg.TimeBlocking != calibratedCfg.TimeBlocking || cfg.TimeMethod != calibratedCfg.TimeMethod ||
		cfg.TimeAlpha != calibratedCfg.TimeAlpha || cfg.TimeMinEffectPct != calibratedCfg.TimeMinEffectPct ||
		cfg.TimeMinRounds != calibratedCfg.TimeMinRounds ||
		!slices.Equal(cfg.Exclude, slices.Concat(calibratedCfg.Exclude, temporaryExclude)) {
		t.Errorf("bench.txt %+v, calibrated %+v with temporary exclusions %v", cfg, calibratedCfg, temporaryExclude)
	}
}
