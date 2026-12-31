package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Counts are the statements of a package and those of them that the tests
// executed.
type Counts struct {
	Covered, Total int
}

// parseProfile reads a Go coverage profile (go test -coverprofile) and
// counts the statements per package of module. A block listed more than
// once counts once, as covered if any of its entries is. Packages are
// relative to the module root, "." for the root package.
func parseProfile(r io.Reader, module string) (map[string]Counts, error) {
	type block struct {
		stmts   int
		covered bool
	}
	blocks := map[string]block{}
	sc := bufio.NewScanner(r)
	if !sc.Scan() || !strings.HasPrefix(sc.Text(), "mode: ") {
		return nil, fmt.Errorf("coverage profile: missing mode line")
	}
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 3 {
			return nil, fmt.Errorf("coverage profile: malformed line %q", sc.Text())
		}
		stmts, err1 := strconv.Atoi(fields[1])
		count, err2 := strconv.Atoi(fields[2])
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("coverage profile: malformed line %q", sc.Text())
		}
		b := blocks[fields[0]]
		b.stmts = stmts
		b.covered = b.covered || count > 0
		blocks[fields[0]] = b
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	out := map[string]Counts{}
	for key, b := range blocks {
		file, _, _ := strings.Cut(key, ":")
		rel, ok := strings.CutPrefix(path.Dir(file), module)
		if !ok || (rel != "" && !strings.HasPrefix(rel, "/")) {
			return nil, fmt.Errorf("coverage profile: %s is outside module %s", file, module)
		}
		pkg := strings.TrimPrefix(rel, "/")
		if pkg == "" {
			pkg = "."
		}
		c := out[pkg]
		c.Total += b.stmts
		if b.covered {
			c.Covered += b.stmts
		}
		out[pkg] = c
	}
	return out, nil
}

// percent returns the share of covered statements in percent, truncated to
// one decimal so that a value at the baseline never rounds up to pass.
func percent(c Counts) float64 {
	if c.Total == 0 {
		return 100
	}
	return math.Floor(1000*float64(c.Covered)/float64(c.Total)) / 10
}

// gated reports whether the coverage of pkg is gated: commands and examples
// are not part of the library.
func gated(pkg string) bool {
	for _, root := range []string{"cmd", "examples"} {
		if pkg == root || strings.HasPrefix(pkg, root+"/") {
			return false
		}
	}
	return true
}

// relativePackages converts the import paths in list (separated by white
// space, as printed by go list ./...) to paths relative to module.
func relativePackages(list, module string) ([]string, error) {
	var out []string
	for _, p := range strings.Fields(list) {
		switch rel, ok := strings.CutPrefix(p, module); {
		case !ok || (rel != "" && !strings.HasPrefix(rel, "/")):
			return nil, fmt.Errorf("package %s is outside module %s", p, module)
		case rel == "":
			out = append(out, ".")
		default:
			out = append(out, rel[1:])
		}
	}
	return out, nil
}

// checkCoverage compares the measured coverage with the baseline and
// returns one message per failure: a package below its floor, a library
// package without a baseline entry, an entry without a measurement, or a
// library package in all (every package of the module) that was not
// measured because it has no tests.
func checkCoverage(base []Entry, measured map[string]Counts, all []string) []string {
	var msgs []string
	for _, f := range coverageFailures(base, measured, all) {
		msgs = append(msgs, f.msg)
	}
	return msgs
}

// failure is a gate failure: the line printed after FAIL and the item of
// the report.
type failure struct {
	msg  string
	item Item
}

// coverageFailures is checkCoverage with the report item of each failure.
func coverageFailures(base []Entry, measured map[string]Counts, all []string) []failure {
	var fails []failure
	known := map[string]bool{}
	for _, e := range base {
		known[e.Pkg] = true
		floor := fmt.Sprintf(">= %.1f %%", e.Values[0])
		c, ok := measured[e.Pkg]
		if !ok {
			fails = append(fails, failure{fmt.Sprintf("%s: in the baseline but not measured", e.Pkg),
				Item{Package: e.Pkg, Reason: "not_measured", Expected: floor, Actual: "not measured"}})
			continue
		}
		if p := percent(c); p < e.Values[0] {
			fails = append(fails, failure{fmt.Sprintf("%s: coverage %.1f %% is below the baseline %.1f %%", e.Pkg, p, e.Values[0]),
				Item{Package: e.Pkg, Reason: "below_baseline", Expected: floor, Actual: fmt.Sprintf("%.1f %%", p)}})
		}
	}
	for _, pkg := range slices.Sorted(maps.Keys(measured)) {
		if gated(pkg) && !known[pkg] {
			fails = append(fails, failure{fmt.Sprintf("%s: measured but missing from the baseline; add it", pkg),
				Item{Package: pkg, Reason: "missing_from_baseline", Expected: "an entry in the baseline"}})
		}
	}
	for _, pkg := range all {
		if _, ok := measured[pkg]; !ok && gated(pkg) && !known[pkg] {
			fails = append(fails, failure{fmt.Sprintf("%s: not measured (no test files?) and missing from the baseline", pkg),
				Item{Package: pkg, Reason: "no_tests", Expected: "an entry in the baseline", Actual: "not measured"}})
		}
	}
	return fails
}

// raiseCoverage returns a copy of base with every floor raised to the
// measured coverage where that is higher. Floors are never lowered.
func raiseCoverage(base []Entry, measured map[string]Counts) []Entry {
	out := make([]Entry, len(base))
	for i, e := range base {
		out[i] = Entry{Pkg: e.Pkg, Values: slices.Clone(e.Values)}
		if c, ok := measured[e.Pkg]; ok {
			out[i].Values[0] = max(out[i].Values[0], percent(c))
		}
	}
	return out
}

// runCoverage checks a coverage profile against the baseline, or with
// -update raises the baseline to the measurement.
func runCoverage(args []string) (err error) {
	fs := flag.NewFlagSet("coverage", flag.ContinueOnError)
	rep := newGateReport("coverage", categoryQualityRegression, "make coverage")
	rep.register(fs)
	profile := fs.String("profile", "coverage.out", "coverage profile of go test -coverprofile")
	baseline := fs.String("baseline", ".github/quality/coverage.txt", "baseline file")
	module := fs.String("module", "github.com/jobrunner/geotiff", "module path")
	packages := fs.String("packages", "", "every package of the module (go list ./...), to find library packages without tests")
	tested := fs.String("tested", "", "the packages whose tests were run, to recognise packages without statements")
	update := fs.Bool("update", false, "raise the baseline to the measurement instead of checking it")
	if err := rep.parse(fs, args); err != nil {
		return err
	}
	defer func() { err = rep.finish(err) }()
	rep.artifact(filepath.Base(*profile))
	f, err := os.Open(*profile)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	measured, err := parseProfile(f, *module)
	if err != nil {
		return err
	}
	all, err := relativePackages(*packages, *module)
	if err != nil {
		return err
	}
	ran, err := relativePackages(*tested, *module)
	if err != nil {
		return err
	}
	addTested(measured, ran)
	header, base, err := readBaseline(*baseline)
	if err != nil {
		return err
	}
	fmt.Println("| package | statements | covered | coverage | baseline |")
	fmt.Println("|---|---:|---:|---:|---:|")
	for _, e := range base {
		c, ok := measured[e.Pkg]
		if !ok {
			fmt.Printf("| %s | | | not measured | %.1f %% |\n", e.Pkg, e.Values[0])
			continue
		}
		fmt.Printf("| %s | %d | %d | %.1f %% | %.1f %% |\n", e.Pkg, c.Total, c.Covered, percent(c), e.Values[0])
	}
	if *update {
		return writeBaseline(*baseline, header, raiseCoverage(base, measured))
	}
	fails := coverageFailures(base, measured, all)
	for _, f := range fails {
		fmt.Println("FAIL", f.msg)
		rep.add(f.item)
	}
	if len(fails) > 0 {
		return errGate
	}
	return nil
}

// addTested adds an empty measurement for every package of tested that is
// missing from measured: a package whose tests run but whose source holds
// only declarations has no block in the coverage profile.
func addTested(measured map[string]Counts, tested []string) {
	for _, pkg := range tested {
		if _, ok := measured[pkg]; !ok {
			measured[pkg] = Counts{}
		}
	}
}
