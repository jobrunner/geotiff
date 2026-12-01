package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Sample is one result line of a benchmark.
type Sample struct {
	NsPerOp, BytesPerOp, AllocsPerOp float64
}

// BenchConfig holds the tolerances of the benchmark gate, read from
// .github/quality/bench.txt.
type BenchConfig struct {
	BytesTolerancePct float64
	TimeTolerancePct  float64
	TimeBlocking      bool
	Exclude           []string
}

var procsSuffix = regexp.MustCompile(`-\d+$`)

// parseBench reads the output of go test -bench -benchmem. The key of a
// benchmark is its package and name without the GOMAXPROCS suffix, for
// example "github.com/jobrunner/geotiff/crs/BenchmarkToWGS84UTM".
func parseBench(r io.Reader) (map[string][]Sample, error) {
	out := map[string][]Sample{}
	pkg := ""
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		if p, ok := strings.CutPrefix(line, "pkg: "); ok {
			pkg = strings.TrimSpace(p)
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 || !strings.HasPrefix(fields[0], "Benchmark") {
			continue
		}
		var s Sample
		for i := 2; i+1 < len(fields); i += 2 {
			v, err := strconv.ParseFloat(fields[i], 64)
			if err != nil {
				return nil, fmt.Errorf("benchmark output: malformed line %q", line)
			}
			switch fields[i+1] {
			case "ns/op":
				s.NsPerOp = v
			case "B/op":
				s.BytesPerOp = v
			case "allocs/op":
				s.AllocsPerOp = v
			}
		}
		key := procsSuffix.ReplaceAllString(fields[0], "")
		if pkg != "" {
			key = pkg + "/" + key
		}
		out[key] = append(out[key], s)
	}
	return out, sc.Err()
}

func median(samples []Sample, field func(Sample) float64) float64 {
	v := make([]float64, len(samples))
	for i, s := range samples {
		v[i] = field(s)
	}
	slices.Sort(v)
	n := len(v)
	if n%2 == 1 {
		return v[n/2]
	}
	return (v[n/2-1] + v[n/2]) / 2
}

func maxOf(samples []Sample, field func(Sample) float64) float64 {
	m := field(samples[0])
	for _, s := range samples[1:] {
		m = max(m, field(s))
	}
	return m
}

func ns(s Sample) float64      { return s.NsPerOp }
func bytesOf(s Sample) float64 { return s.BytesPerOp }
func allocs(s Sample) float64  { return s.AllocsPerOp }

// compareBench compares the head samples of each benchmark with the base
// samples. allocs/op must not rise (maximum over the samples); B/op must
// not rise by more than BytesTolerancePct (medians); ns/op is reported and
// fails only with TimeBlocking when it rises by more than TimeTolerancePct
// (medians). Excluded benchmarks and benchmarks present on one side only
// are reported, never failed.
func compareBench(base, head map[string][]Sample, cfg BenchConfig) (report string, failures []string) {
	var b strings.Builder
	b.WriteString("| benchmark | ns/op | B/op | allocs/op |\n|---|---:|---:|---:|\n")
	names := slices.Sorted(maps.Keys(base))
	for n := range maps.Keys(head) {
		if _, ok := base[n]; !ok {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	for _, n := range names {
		bs, hs := base[n], head[n]
		switch {
		case len(bs) == 0:
			fmt.Fprintf(&b, "| %s | new | | |\n", n)
			continue
		case len(hs) == 0:
			fmt.Fprintf(&b, "| %s | removed | | |\n", n)
			continue
		}
		bt, ht := median(bs, ns), median(hs, ns)
		bb, hb := median(bs, bytesOf), median(hs, bytesOf)
		ba, ha := maxOf(bs, allocs), maxOf(hs, allocs)
		dt := 100 * (ht/bt - 1)
		fmt.Fprintf(&b, "| %s | %.4g → %.4g (%+.1f %%) | %.0f → %.0f | %.0f → %.0f |\n", n, bt, ht, dt, bb, hb, ba, ha)
		if slices.Contains(cfg.Exclude, n) {
			continue
		}
		if ha > ba {
			failures = append(failures, fmt.Sprintf("%s: allocs/op %.0f → %.0f", n, ba, ha))
		}
		if hb > bb*(1+cfg.BytesTolerancePct/100) {
			failures = append(failures, fmt.Sprintf("%s: B/op %.0f → %.0f (more than %.1f %%)", n, bb, hb, cfg.BytesTolerancePct))
		}
		// Compared like B/op, against the scaled base: dt carries rounding
		// errors (a rise of exactly 12 % gives 12.000000000000014).
		if cfg.TimeBlocking && ht > bt*(1+cfg.TimeTolerancePct/100) {
			failures = append(failures, fmt.Sprintf("%s: ns/op %+.1f %% (more than %.1f %%)", n, dt, cfg.TimeTolerancePct))
		}
	}
	return b.String(), failures
}

// readBenchConfig reads "key value" lines; "exclude" may repeat.
func readBenchConfig(path string) (BenchConfig, error) {
	f, err := os.Open(path) //nolint:gosec // G304: reading the configuration named on the command line is the purpose
	if err != nil {
		return BenchConfig{}, err
	}
	defer func() { _ = f.Close() }()
	return parseBenchConfig(path, f)
}

// parseBenchConfig parses the format of readBenchConfig from r; name
// appears in error messages.
func parseBenchConfig(name string, r io.Reader) (BenchConfig, error) {
	var cfg BenchConfig
	data, err := io.ReadAll(r)
	if err != nil {
		return cfg, err
	}
	for n, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) != 2 {
			return cfg, fmt.Errorf("%s:%d: want a key and a value", name, n+1)
		}
		switch k, v := fields[0], fields[1]; k {
		case "bytes-tolerance-pct":
			cfg.BytesTolerancePct, err = parseTolerance(v)
		case "time-tolerance-pct":
			cfg.TimeTolerancePct, err = parseTolerance(v)
		case "time-blocking":
			cfg.TimeBlocking, err = strconv.ParseBool(v)
		case "exclude":
			cfg.Exclude = append(cfg.Exclude, v)
		default:
			err = fmt.Errorf("unknown key %q", k)
		}
		if err != nil {
			return cfg, fmt.Errorf("%s:%d: %w", name, n+1, err)
		}
	}
	return cfg, nil
}

// parseTolerance parses a tolerance in percent. NaN would make every
// comparison false and disable the check; negative or infinite values are
// configuration errors as well.
func parseTolerance(v string) (float64, error) {
	t, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, err
	}
	if !(t >= 0 && !math.IsInf(t, 1)) {
		return 0, fmt.Errorf("tolerance %s is not a finite, non-negative percentage", v)
	}
	return t, nil
}

// runBench compares two files of benchmark output.
func runBench(args []string) error {
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	basePath := fs.String("base", "bench-base.txt", "benchmark output of the base")
	headPath := fs.String("head", "bench-head.txt", "benchmark output of the head")
	config := fs.String("config", ".github/quality/bench.txt", "tolerances")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := readBenchConfig(*config)
	if err != nil {
		return err
	}
	var sides [2]map[string][]Sample
	for i, p := range []string{*basePath, *headPath} {
		f, err := os.Open(p) //nolint:gosec // G304: reading the benchmark output named on the command line is the purpose
		if err != nil {
			return err
		}
		sides[i], err = parseBench(f)
		_ = f.Close()
		if err != nil {
			return err
		}
		// An empty side would turn every benchmark into "new" or "removed"
		// and pass the gate without a comparison.
		if len(sides[i]) == 0 {
			return fmt.Errorf("%s holds no benchmark results", p)
		}
	}
	report, fails := compareBench(sides[0], sides[1], cfg)
	fmt.Print(report)
	for _, msg := range fails {
		fmt.Println("FAIL", msg)
	}
	if len(fails) > 0 {
		return errGate
	}
	return nil
}
