package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// MutationReport holds the summary of a gremlins JSON report (gremlins
// unleash -o FILE).
type MutationReport struct {
	TestEfficacy      float64 `json:"test_efficacy"`
	MutationsCoverage float64 `json:"mutations_coverage"`
}

func readMutationReport(path string) (MutationReport, error) {
	var r MutationReport
	data, err := os.ReadFile(path) //nolint:gosec // G304: reading the reports of the given directory is the purpose
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

// reportName is the report file scripts/mutation.sh writes for pkg.
func reportName(pkg string) string {
	if pkg == "." {
		return "mutation-root.json"
	}
	return "mutation-" + strings.ReplaceAll(pkg, "/", "-") + ".json"
}

// ratchetMutation returns e with each floor raised to the measured value,
// rounded down to a whole percent, minus margin. Floors are never lowered.
func ratchetMutation(e Entry, r MutationReport, margin float64) Entry {
	out := Entry{Pkg: e.Pkg, Values: slices.Clone(e.Values)}
	for i, v := range []float64{r.TestEfficacy, r.MutationsCoverage} {
		out.Values[i] = max(out.Values[i], math.Floor(v)-margin)
	}
	return out
}

// ratchetAll raises the floors of base from the reports in dir. A package
// without a report keeps its floors and yields a warning; a report without
// a baseline entry is an error.
func ratchetAll(base []Entry, dir string, margin float64) ([]Entry, []string, error) {
	known := map[string]bool{}
	for _, e := range base {
		known[reportName(e.Pkg)] = true
	}
	found, err := filepath.Glob(filepath.Join(dir, "mutation-*.json"))
	if err != nil {
		return nil, nil, err
	}
	for _, f := range found {
		if !known[filepath.Base(f)] {
			return nil, nil, fmt.Errorf("%s has no entry in the baseline", f)
		}
	}
	var warnings []string
	out := make([]Entry, len(base))
	for i, e := range base {
		if len(e.Values) != 2 {
			return nil, nil, fmt.Errorf("%s: want a test efficacy and a mutator coverage floor, got %d values", e.Pkg, len(e.Values))
		}
		r, err := readMutationReport(filepath.Join(dir, reportName(e.Pkg)))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			warnings = append(warnings, fmt.Sprintf("%s: no report, floors unchanged", e.Pkg))
			out[i] = e
		case err != nil:
			return nil, nil, err
		case !validPercent(r.TestEfficacy) || !validPercent(r.MutationsCoverage):
			warnings = append(warnings, fmt.Sprintf("%s: report values %v and %v are not percentages, floors unchanged", e.Pkg, r.TestEfficacy, r.MutationsCoverage))
			out[i] = e
		default:
			out[i] = ratchetMutation(e, r, margin)
		}
	}
	return out, warnings, nil
}

// runMutation raises the mutation floors in the baseline file from the
// gremlins reports of a full run.
func runMutation(args []string) error {
	fs := flag.NewFlagSet("mutation", flag.ContinueOnError)
	baseline := fs.String("baseline", ".github/quality/mutation.txt", "baseline file")
	reports := fs.String("reports", ".", "directory with the mutation-<package>.json reports")
	margin := fs.Float64("margin", -1, "points below the measurement (required)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// The default -1 marks a missing flag; NaN and infinite margins would
	// write invalid floors.
	if !(*margin >= 0 && *margin <= 100) {
		return errors.New("mutation: -margin is required and must be between 0 and 100")
	}
	header, base, err := readBaseline(*baseline)
	if err != nil {
		return err
	}
	out, warnings, err := ratchetAll(base, *reports, *margin)
	if err != nil {
		return err
	}
	for _, w := range warnings {
		fmt.Println("warning:", w)
	}
	fmt.Println("| package | efficacy floor | mutator coverage floor |")
	fmt.Println("|---|---:|---:|")
	for i, e := range out {
		fmt.Printf("| %s | %.1f → %.1f | %.1f → %.1f |\n", e.Pkg, base[i].Values[0], e.Values[0], base[i].Values[1], e.Values[1])
	}
	return writeBaseline(*baseline, header, out)
}

// missingPackages returns the library packages of all (relative to the
// module) that have no entry in base.
func missingPackages(all []string, base []Entry) []string {
	known := map[string]bool{}
	for _, e := range base {
		known[e.Pkg] = true
	}
	var out []string
	for _, pkg := range all {
		if gated(pkg) && !known[pkg] {
			out = append(out, pkg)
		}
	}
	return out
}

// runListed fails when a library package of the module has no entry in the
// baseline file, so that every new package is mutation tested.
func runListed(args []string) error {
	fs := flag.NewFlagSet("listed", flag.ContinueOnError)
	baseline := fs.String("baseline", ".github/quality/mutation.txt", "baseline file")
	packages := fs.String("packages", "", "every package of the module (go list ./...)")
	module := fs.String("module", "github.com/jobrunner/geotiff", "module path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	all, err := relativePackages(*packages, *module)
	if err != nil {
		return err
	}
	if len(all) == 0 {
		return errors.New("listed: -packages is empty; did go list fail?")
	}
	_, base, err := readBaseline(*baseline)
	if err != nil {
		return err
	}
	missing := missingPackages(all, base)
	for _, pkg := range missing {
		fmt.Printf("FAIL %s: library package missing from %s\n", pkg, *baseline)
	}
	if len(missing) > 0 {
		return errGate
	}
	return nil
}

// validPercent reports whether v is a percentage between 0 and 100; NaN is
// not.
func validPercent(v float64) bool {
	return v >= 0 && v <= 100
}
