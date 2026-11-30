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
	data, err := os.ReadFile(path)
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
		r, err := readMutationReport(filepath.Join(dir, reportName(e.Pkg)))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			warnings = append(warnings, fmt.Sprintf("%s: no report, floors unchanged", e.Pkg))
			out[i] = e
		case err != nil:
			return nil, nil, err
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
	if *margin < 0 {
		return errors.New("mutation: -margin is required")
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
		fmt.Fprintln(os.Stderr, "warning:", w)
	}
	fmt.Println("| package | efficacy floor | mutator coverage floor |")
	fmt.Println("|---|---:|---:|")
	for i, e := range out {
		fmt.Printf("| %s | %.1f → %.1f | %.1f → %.1f |\n", e.Pkg, base[i].Values[0], e.Values[0], base[i].Values[1], e.Values[1])
	}
	return writeBaseline(*baseline, header, out)
}
