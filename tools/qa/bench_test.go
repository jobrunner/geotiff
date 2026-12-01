package main

import (
	"os"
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
	_, fails := compareBench(map[string][]Sample{g4: samples("allocs", 56, 56)}, map[string][]Sample{g4: samples("allocs", 57, 56)}, benchCfg)
	if len(fails) != 1 || !strings.Contains(fails[0], "allocs/op") {
		t.Errorf("failures %q, want one allocs/op failure", fails)
	}
}

func TestBytesWithinTolerance(t *testing.T) {
	base := samples("B", 40960, 40960, 40960, 40960, 40960, 40992)
	head := samples("B", 40961, 40961, 40961, 40961, 40961, 40961)
	if _, fails := compareBench(map[string][]Sample{g4: base}, map[string][]Sample{g4: head}, benchCfg); len(fails) != 0 {
		t.Errorf("failures %q, want none", fails)
	}
}

func TestBytesBeyondTolerance(t *testing.T) {
	_, fails := compareBench(map[string][]Sample{g4: samples("B", 40960, 40960, 40960)}, map[string][]Sample{g4: samples("B", 41984, 41984, 41984)}, benchCfg)
	if len(fails) != 1 || !strings.Contains(fails[0], "B/op") {
		t.Errorf("failures %q, want one B/op failure", fails)
	}
}

func TestTimeReportOnly(t *testing.T) {
	report, fails := compareBench(map[string][]Sample{g4: samples("ns", 1000, 1000, 1000)}, map[string][]Sample{g4: samples("ns", 1300, 1300, 1300)}, benchCfg)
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
	_, fails := compareBench(map[string][]Sample{g4: samples("ns", 1000, 1000, 1000)}, map[string][]Sample{g4: samples("ns", 1300, 1300, 1300)}, cfg)
	if len(fails) != 1 || !strings.Contains(fails[0], "ns/op") {
		t.Errorf("failures %q, want one ns/op failure", fails)
	}
}

func TestOneSidedBenchmark(t *testing.T) {
	report, fails := compareBench(map[string][]Sample{}, map[string][]Sample{g4: samples("allocs", 9)}, benchCfg)
	if len(fails) != 0 || !strings.Contains(report, "new") {
		t.Errorf("failures %q, report %q", fails, report)
	}
	report, fails = compareBench(map[string][]Sample{g4: samples("allocs", 9)}, map[string][]Sample{}, benchCfg)
	if len(fails) != 0 || !strings.Contains(report, "removed") {
		t.Errorf("failures %q, report %q", fails, report)
	}
}

func TestExclude(t *testing.T) {
	cfg := benchCfg
	cfg.Exclude = []string{g4}
	_, fails := compareBench(map[string][]Sample{g4: samples("allocs", 1)}, map[string][]Sample{g4: samples("allocs", 5)}, cfg)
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
	_, fails := compareBench(map[string][]Sample{g4: samples("ns", 1000)}, map[string][]Sample{g4: samples("ns", 1120)}, cfg)
	if len(fails) != 0 {
		t.Errorf("rise of exactly 12 %%: failures %q, want none", fails)
	}
	_, fails = compareBench(map[string][]Sample{g4: samples("ns", 1000)}, map[string][]Sample{g4: samples("ns", 1121)}, cfg)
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
