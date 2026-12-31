package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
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
	// TimeMethod selects the ns/op check: "tolerance" (also when empty)
	// compares the medians with TimeTolerancePct; "mann-whitney" fails a
	// benchmark when its rise is significant at the family-wise level
	// TimeAlpha (Holm over all compared, non-excluded benchmarks) and the
	// median ratio exceeds 1 + TimeMinEffectPct/100. TimeMinRounds is the
	// least number of rounds per side the significance test accepts.
	TimeMethod       string
	TimeAlpha        float64
	TimeMinEffectPct float64
	TimeMinRounds    int
	// WorkloadChanged names the benchmark functions whose body changed
	// (qa benchwork); their benchmarks, including sub-benchmarks, are
	// reported as workload_changed and never failed, and they are not part
	// of the Holm family. It is not read from the configuration file.
	WorkloadChanged []string
}

// Time methods of BenchConfig.
const (
	timeTolerance   = "tolerance"
	timeMannWhitney = "mann-whitney"
)

// Reasons of a TimeVerdict.
const (
	verdictRegression    = "regression"
	verdictSmall         = "significant, below min effect"
	verdictInsignificant = "above min effect, not significant"
	verdictOK            = "ok"
	verdictWorkload      = "workload_changed"
)

// TimeVerdict is the significance-test result of one benchmark: Ratio is
// the head median of ns/op divided by the base median, P the one-sided
// Mann-Whitney p-value for "head slower", PAdj that value after the Holm
// adjustment. Fail is set when PAdj < TimeAlpha and Ratio > 1 +
// TimeMinEffectPct/100; Reason names the outcome for the report.
type TimeVerdict struct {
	Name           string
	Ratio, P, PAdj float64
	Fail           bool
	Reason         string
}

// TimeVerdicts tests the ns/op samples of every benchmark present on both
// sides and not excluded, sorted by name. The Holm family consists of
// exactly these benchmarks. It returns an error when a side of such a
// benchmark has fewer than cfg.TimeMinRounds samples or its base median
// is not positive.
//
// The p-values are approximate. scripts/bench-compare.sh runs the rounds
// in pairs and in a fixed order (base before head in every round), so the
// samples are neither independent nor identically distributed as the
// Mann-Whitney test assumes: a drift of the machine within a round, or a
// cost of running first, shifts one side systematically. Such an order
// bias can be significant in an A/A run (2.5 % for lerc bluemarble in
// testdata/bench/aa); the minimum effect absorbs it. Alternating the order
// (ABBA) or a paired test of the per-round ratios would address it
// directly and is left as a follow-up.
func TimeVerdicts(base, head map[string][]Sample, cfg BenchConfig) ([]TimeVerdict, error) {
	var out []TimeVerdict
	var ps []float64
	for _, n := range slices.Sorted(maps.Keys(base)) {
		bs, hs := base[n], head[n]
		if len(hs) == 0 || slices.Contains(cfg.Exclude, n) || workloadChanged(n, cfg.WorkloadChanged) {
			continue
		}
		if len(bs) < cfg.TimeMinRounds || len(hs) < cfg.TimeMinRounds {
			return nil, fmt.Errorf("%s: %d base and %d head rounds, time-min-rounds is %d", n, len(bs), len(hs), cfg.TimeMinRounds)
		}
		bm := median(bs, ns)
		if !(bm > 0) {
			return nil, fmt.Errorf("%s: base median of ns/op is %g", n, bm)
		}
		bv, hv := values(bs, ns), values(hs, ns)
		_, p := MannWhitneyGreater(hv, bv)
		out = append(out, TimeVerdict{Name: n, Ratio: median(hs, ns) / bm, P: p})
		ps = append(ps, p)
	}
	threshold := 1 + cfg.TimeMinEffectPct/100
	for i, pa := range Holm(ps) {
		v := &out[i]
		v.PAdj = pa
		significant, large := pa < cfg.TimeAlpha, v.Ratio > threshold
		v.Fail = significant && large
		switch {
		case v.Fail:
			v.Reason = verdictRegression
		case significant:
			v.Reason = verdictSmall
		case large:
			v.Reason = verdictInsignificant
		default:
			v.Reason = verdictOK
		}
	}
	return out, nil
}

func values(samples []Sample, field func(Sample) float64) []float64 {
	v := make([]float64, len(samples))
	for i, s := range samples {
		v[i] = field(s)
	}
	return v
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
	v := values(samples, field)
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
// not rise by more than BytesTolerancePct (medians). ns/op is checked by
// TimeMethod (see BenchConfig) and fails only with TimeBlocking; with
// "tolerance", it fails when the median rises by more than
// TimeTolerancePct. A benchmark of the base that is missing from the head
// fails unless it is excluded, whatever TimeBlocking says. Excluded
// benchmarks, benchmarks whose workload changed and new benchmarks are
// reported, never failed. The error reports too few rounds for
// the significance test (only while TimeBlocking is set) and a base median
// of ns/op that is not positive.
func compareBench(base, head map[string][]Sample, cfg BenchConfig) (report string, failures []string, err error) {
	report, fails, err := benchFailures(base, head, cfg)
	for _, f := range fails {
		failures = append(failures, f.msg)
	}
	return report, failures, err
}

// benchFailures is compareBench with the report item of each failure.
func benchFailures(base, head map[string][]Sample, cfg BenchConfig) (report string, failures []failure, err error) {
	mw := cfg.TimeMethod == timeMannWhitney
	verdicts := map[string]TimeVerdict{}
	if mw {
		// A report-only time gate must not stop the job for too few rounds.
		vcfg := cfg
		if !cfg.TimeBlocking {
			vcfg.TimeMinRounds = 0
		}
		vs, err := TimeVerdicts(base, head, vcfg)
		if err != nil {
			return "", nil, err
		}
		for _, v := range vs {
			verdicts[v.Name] = v
		}
	}
	var b strings.Builder
	b.WriteString("| benchmark | ns/op | p (Holm) | verdict | B/op | allocs/op |\n|---|---:|---:|---|---:|---:|\n")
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
			fmt.Fprintf(&b, "| %s | new | | | | |\n", n)
			continue
		case len(hs) == 0 && slices.Contains(cfg.Exclude, n):
			fmt.Fprintf(&b, "| %s | removed (excluded) | | | | |\n", n)
			continue
		case len(hs) == 0:
			// A benchmark that the head no longer runs, whether deleted,
			// renamed, moved or excluded by a build constraint, would
			// otherwise leave the gate unnoticed.
			fmt.Fprintf(&b, "| %s | removed | | | | |\n", n)
			failures = append(failures, failure{fmt.Sprintf("%s: removed (add an approved exclude entry to .github/quality/bench.txt)", n),
				Item{Name: n, Reason: "removed", Expected: "the benchmark in the head results; to drop it, add an approved exclude entry to .github/quality/bench.txt", Actual: "missing from the head results"}})
			continue
		}
		bt, ht := median(bs, ns), median(hs, ns)
		bb, hb := median(bs, bytesOf), median(hs, bytesOf)
		ba, ha := maxOf(bs, allocs), maxOf(hs, allocs)
		dt := 100 * (ht/bt - 1)
		excluded := slices.Contains(cfg.Exclude, n)
		changed := workloadChanged(n, cfg.WorkloadChanged)
		// Compared like B/op, against the scaled base: dt carries rounding
		// errors (a rise of exactly 12 % gives 12.000000000000014).
		overTolerance := ht > bt*(1+cfg.TimeTolerancePct/100)
		pCol, verdict := "–", verdictOK
		v, tested := verdicts[n]
		switch {
		case excluded:
			verdict = "excluded"
		case changed:
			verdict = verdictWorkload
		case tested:
			pCol, verdict = fmt.Sprintf("%.2g", v.PAdj), v.Reason
		case overTolerance:
			verdict = "above tolerance"
		}
		fmt.Fprintf(&b, "| %s | %.4g → %.4g (%+.1f %%) | %s | %s | %.0f → %.0f | %.0f → %.0f |\n", n, bt, ht, dt, pCol, verdict, bb, hb, ba, ha)
		if excluded || changed {
			continue
		}
		if ha > ba {
			failures = append(failures, failure{fmt.Sprintf("%s: allocs/op %.0f → %.0f", n, ba, ha),
				Item{Name: n, Reason: "allocs_increased", Expected: fmt.Sprintf("allocs/op <= %.0f", ba), Actual: fmt.Sprintf("allocs/op %.0f", ha)}})
		}
		if hb > bb*(1+cfg.BytesTolerancePct/100) {
			failures = append(failures, failure{fmt.Sprintf("%s: B/op %.0f → %.0f (more than %.1f %%)", n, bb, hb, cfg.BytesTolerancePct),
				Item{Name: n, Reason: "bytes_increased", Expected: fmt.Sprintf("B/op <= %.0f + %.1f %%", bb, cfg.BytesTolerancePct), Actual: fmt.Sprintf("B/op %.0f", hb)}})
		}
		switch {
		case !cfg.TimeBlocking:
		case mw && v.Fail:
			failures = append(failures, failure{fmt.Sprintf("%s: ns/op %+.1f %% (p (Holm) %.2g below %g, more than %.1f %%)", n, dt, v.PAdj, cfg.TimeAlpha, cfg.TimeMinEffectPct),
				Item{Name: n, Reason: "time_increased", Expected: fmt.Sprintf("ns/op not significantly slower (alpha %g, minimum effect %.1f %%)", cfg.TimeAlpha, cfg.TimeMinEffectPct),
					Actual: fmt.Sprintf("ns/op %+.1f %%, p (Holm) %.2g", dt, v.PAdj)}})
		case !mw && overTolerance:
			failures = append(failures, failure{fmt.Sprintf("%s: ns/op %+.1f %% (more than %.1f %%)", n, dt, cfg.TimeTolerancePct),
				Item{Name: n, Reason: "time_increased", Expected: fmt.Sprintf("ns/op <= +%.1f %%", cfg.TimeTolerancePct), Actual: fmt.Sprintf("ns/op %+.1f %%", dt)}})
		}
	}
	return b.String(), failures, nil
}

// workloadChangedBenchmarks returns the sorted benchmarks present on both
// sides and not excluded whose verdict is workload_changed.
func workloadChangedBenchmarks(base, head map[string][]Sample, cfg BenchConfig) []string {
	var out []string
	for _, n := range slices.Sorted(maps.Keys(base)) {
		if len(head[n]) > 0 && !slices.Contains(cfg.Exclude, n) && workloadChanged(n, cfg.WorkloadChanged) {
			out = append(out, n)
		}
	}
	return out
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
		case "time-method":
			cfg.TimeMethod = v
			if v != timeTolerance && v != timeMannWhitney {
				err = fmt.Errorf("time-method %q is neither %s nor %s", v, timeTolerance, timeMannWhitney)
			}
		case "time-alpha":
			cfg.TimeAlpha, err = strconv.ParseFloat(v, 64)
			if err == nil && !(cfg.TimeAlpha > 0 && cfg.TimeAlpha < 1) {
				err = fmt.Errorf("time-alpha %s is not between 0 and 1", v)
			}
		case "time-min-effect-pct":
			cfg.TimeMinEffectPct, err = parseTolerance(v)
		case "time-min-rounds":
			cfg.TimeMinRounds, err = strconv.Atoi(v)
			if err == nil && cfg.TimeMinRounds < 1 {
				err = fmt.Errorf("time-min-rounds %s is not positive", v)
			}
		case "exclude":
			cfg.Exclude = append(cfg.Exclude, v)
		default:
			err = fmt.Errorf("unknown key %q", k)
		}
		if err != nil {
			return cfg, fmt.Errorf("%s:%d: %w", name, n+1, err)
		}
	}
	// Without these two keys the significance test would never fail
	// (alpha 0) or accept a single round.
	if cfg.TimeMethod == timeMannWhitney && (cfg.TimeAlpha == 0 || cfg.TimeMinRounds == 0) {
		return cfg, fmt.Errorf("%s: time-method %s needs time-alpha and time-min-rounds", name, timeMannWhitney)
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
func runBench(args []string) (err error) {
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	rep := newGateReport("bench", categoryQualityRegression, "make bench-compare")
	rep.register(fs)
	basePath := fs.String("base", "bench-base.txt", "benchmark output of the base")
	headPath := fs.String("head", "bench-head.txt", "benchmark output of the head")
	config := fs.String("config", ".github/quality/bench.txt", "tolerances")
	workload := fs.String("workload", "", "benchmarks whose workload changed, from qa benchwork")
	if err := rep.parse(fs, args); err != nil {
		return err
	}
	defer func() { err = rep.finish(err) }()
	cfg, err := readBenchConfig(*config)
	if err != nil {
		return err
	}
	if *workload != "" {
		if cfg.WorkloadChanged, err = readWorkload(*workload); err != nil {
			return err
		}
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
	rep.artifact(filepath.Base(*basePath), filepath.Base(*headPath))
	report, fails, err := benchFailures(sides[0], sides[1], cfg)
	if err != nil {
		return err
	}
	fmt.Print(report)
	for _, n := range workloadChangedBenchmarks(sides[0], sides[1], cfg) {
		fmt.Println("WORKLOAD_CHANGED", n, "(reported, not compared)")
		rep.add(Item{Name: n, Reason: verdictWorkload, Expected: "the same benchmark body on both sides", Actual: "the body of the benchmark function changed"})
	}
	for _, f := range fails {
		fmt.Println("FAIL", f.msg)
		rep.add(f.item)
	}
	if len(fails) > 0 {
		return errGate
	}
	return nil
}
