package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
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

// MutationMeta describes the measurement of one package:
// mutation-<package>.meta.json, written by scripts/mutation.sh next to the
// gremlins report.
type MutationMeta struct {
	Package         string `json:"package"`
	CommitSHA       string `json:"commit_sha"`
	GremlinsVersion string `json:"gremlins_version"`
	// ConfigSHA256 identifies the measurement method: scripts/mutation.sh,
	// the gremlins version, the Go release without the patch version and
	// the gremlins flags and memory limit, not the floors.
	ConfigSHA256 string `json:"config_sha256"`
	// Complete is true when gremlins finished and wrote a valid report,
	// whether the package passed its floors or not.
	Complete bool `json:"complete"`
	// Category is quality_regression for a complete measurement and
	// infrastructure otherwise.
	Category string `json:"category"`
}

var sha256RE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// metaName is the metadata file scripts/mutation.sh writes for pkg.
func metaName(pkg string) string {
	return strings.TrimSuffix(reportName(pkg), ".json") + ".meta.json"
}

// readMutationMeta reads and checks the metadata of pkg at path.
func readMutationMeta(path, pkg string) (MutationMeta, error) {
	var m MutationMeta
	data, err := os.ReadFile(path) //nolint:gosec // G304: reading the reports of the given directory is the purpose
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, err
	}
	switch {
	case m.Package != pkg:
		return m, fmt.Errorf("package %q, want %q", m.Package, pkg)
	case !hexRE.MatchString(m.CommitSHA):
		return m, errors.New("commit_sha is not a full lowercase hex commit id")
	case m.GremlinsVersion == "":
		return m, errors.New("gremlins_version is empty")
	case !sha256RE.MatchString(m.ConfigSHA256):
		return m, errors.New("config_sha256 is not a lowercase hex SHA-256")
	case m.Category != categoryQualityRegression && m.Category != categoryInfrastructure:
		return m, fmt.Errorf("category %q, want %s or %s", m.Category, categoryQualityRegression, categoryInfrastructure)
	case m.Complete != (m.Category == categoryQualityRegression):
		// scripts/mutation.sh writes quality_regression exactly for a
		// complete measurement; anything else is not its output.
		return m, fmt.Errorf("complete %v with category %s", m.Complete, m.Category)
	}
	return m, nil
}

// historyRun is an earlier full run whose reports were downloaded to Dir,
// named <run id>-<head commit>.
type historyRun struct {
	ID  int64
	SHA string
	Dir string
}

var historyDirRE = regexp.MustCompile(`^([1-9][0-9]{0,18})-([0-9a-f]{40}|[0-9a-f]{64})$`)

// readHistory returns the earlier runs in dir, newest first. Every entry
// of dir must be a directory <run id>-<head commit>. An empty dir name
// means no history.
func readHistory(dir string) ([]historyRun, error) {
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var runs []historyRun
	for _, e := range entries {
		m := historyDirRE.FindStringSubmatch(e.Name())
		if !e.IsDir() || m == nil {
			return nil, fmt.Errorf("history: %s is not a directory <run id>-<head commit>", e.Name())
		}
		id, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("history: %s: %w", e.Name(), err)
		}
		runs = append(runs, historyRun{ID: id, SHA: m[2], Dir: filepath.Join(dir, e.Name())})
	}
	slices.SortFunc(runs, func(a, b historyRun) int { return cmp.Compare(b.ID, a.ID) })
	return runs, nil
}

// measurement is the gremlins report and metadata of one package in one
// run.
type measurement struct {
	report MutationReport
	meta   MutationMeta
}

// notComparable says why a measurement cannot count: reason is a report
// item reason, detail a short explanation.
type notComparable struct {
	reason, detail string
}

// loadMeasurement reads the measurement of pkg in dir, which must stem
// from commit sha and be complete. The configuration is compared by the
// caller.
func loadMeasurement(dir, pkg, sha string) (measurement, *notComparable) {
	var m measurement
	reportPath, metaPath := filepath.Join(dir, reportName(pkg)), filepath.Join(dir, metaName(pkg))
	_, rerr := os.Stat(reportPath)
	_, merr := os.Stat(metaPath)
	if errors.Is(rerr, fs.ErrNotExist) && errors.Is(merr, fs.ErrNotExist) {
		return m, &notComparable{"no_report", "no report"}
	}
	if errors.Is(merr, fs.ErrNotExist) {
		return m, &notComparable{"no_metadata", "no metadata"}
	}
	meta, err := readMutationMeta(metaPath, pkg)
	if err != nil {
		return m, &notComparable{"invalid_metadata", "invalid metadata: " + err.Error()}
	}
	if !meta.Complete {
		return m, &notComparable{"incomplete", "incomplete measurement (" + meta.Category + ")"}
	}
	if meta.CommitSHA != sha {
		return m, &notComparable{"wrong_sha", "commit " + meta.CommitSHA + ", want " + sha}
	}
	r, err := readMutationReport(reportPath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return m, &notComparable{"no_report", "no report"}
	case err != nil:
		return m, &notComparable{"invalid_report", "invalid report: " + err.Error()}
	case !validPercent(r.TestEfficacy) || !validPercent(r.MutationsCoverage):
		return m, &notComparable{"invalid_report", fmt.Sprintf("report values %v and %v are not percentages", r.TestEfficacy, r.MutationsCoverage)}
	}
	return measurement{report: r, meta: meta}, nil
}

// checkReportNames fails when dir holds a report or metadata file of a
// package without a baseline entry.
func checkReportNames(base []Entry, dir string) error {
	known := map[string]bool{}
	for _, e := range base {
		known[reportName(e.Pkg)] = true
		known[metaName(e.Pkg)] = true
	}
	found, err := filepath.Glob(filepath.Join(dir, "mutation-*.json"))
	if err != nil {
		return err
	}
	for _, f := range found {
		if !known[filepath.Base(f)] {
			return fmt.Errorf("%s has no entry in the baseline", f)
		}
	}
	return nil
}

// ratchetConfirmed raises the floors of base to the minimum of confirm
// comparable measurements per package: the measurement of the current run
// in dir, which must stem from commit sha, and the newest comparable ones
// of the earlier runs in history. A measurement is comparable when it is
// complete, stems from the head commit of its run and was taken with the
// configuration of the current measurement. With fewer comparable
// measurements the floors stay unchanged; they are never lowered.
//
// Each note explains a package whose floors stayed unchanged. infra
// reports that a measurement of the current run is missing or unusable,
// which is an infrastructure failure, not a quality result.
func ratchetConfirmed(base []Entry, dir, sha string, history []historyRun, confirm int, margin float64) (out []Entry, notes []failure, infra bool, err error) {
	if err := checkReportNames(base, dir); err != nil {
		return nil, nil, false, err
	}
	withMeta := 0
	for _, h := range history {
		if found, _ := filepath.Glob(filepath.Join(h.Dir, "mutation-*.meta.json")); len(found) > 0 {
			withMeta++
		}
	}
	out = make([]Entry, len(base))
	for i, e := range base {
		if len(e.Values) != 2 {
			return nil, nil, false, fmt.Errorf("%s: want a test efficacy and a mutator coverage floor, got %d values", e.Pkg, len(e.Values))
		}
		out[i] = e
		cur, nc := loadMeasurement(dir, e.Pkg, sha)
		if nc != nil {
			infra = true
			notes = append(notes, failure{fmt.Sprintf("%s: current run: %s, floors unchanged", e.Pkg, nc.detail),
				Item{Package: e.Pkg, Reason: nc.reason, Expected: "a complete measurement of " + sha + " in " + reportName(e.Pkg), Actual: nc.detail + ", floors unchanged"}})
			continue
		}
		got := []MutationReport{cur.report}
		var skipped []string
		for _, h := range history {
			if len(got) == confirm {
				break
			}
			m, nc := loadMeasurement(h.Dir, e.Pkg, h.SHA)
			switch {
			case nc != nil:
				skipped = append(skipped, fmt.Sprintf("run %d: %s", h.ID, nc.detail))
			case m.meta.ConfigSHA256 != cur.meta.ConfigSHA256:
				skipped = append(skipped, fmt.Sprintf("run %d: configuration changed", h.ID))
			default:
				got = append(got, m.report)
			}
		}
		if len(got) < confirm {
			detail := fmt.Sprintf("%d of %d comparable measurements", len(got), confirm)
			if len(skipped) > 0 {
				detail += " (" + strings.Join(skipped, "; ") + ")"
			}
			notes = append(notes, failure{fmt.Sprintf("%s: %s, floors unchanged", e.Pkg, detail),
				Item{Package: e.Pkg, Reason: "unconfirmed", Expected: fmt.Sprintf("%d comparable measurements", confirm), Actual: detail + ", floors unchanged"}})
			continue
		}
		low := got[0]
		for _, r := range got[1:] {
			low.TestEfficacy = min(low.TestEfficacy, r.TestEfficacy)
			low.MutationsCoverage = min(low.MutationsCoverage, r.MutationsCoverage)
		}
		out[i] = ratchetMutation(e, low, margin)
	}
	if confirm > 1 && withMeta < confirm-1 {
		notes = append(notes, failure{msg: fmt.Sprintf("history: %d of %d earlier runs have metadata; the mutation floors rise once %d full runs with metadata are comparable", withMeta, len(history), confirm)})
	}
	return out, notes, infra, nil
}

// runMutation raises the mutation floors in the baseline file to the
// minimum of confirmed measurements of full runs.
func runMutation(args []string) (err error) {
	fs := flag.NewFlagSet("mutation", flag.ContinueOnError)
	rep := newGateReport("mutation", categoryQualityRegression, "make ratchet MUTATION_REPORTS=DIR MUTATION_HISTORY=DIR MUTATION_MARGIN=N")
	rep.register(fs)
	baseline := fs.String("baseline", ".github/quality/mutation.txt", "baseline file")
	reports := fs.String("reports", ".", "directory with the mutation-<package>.json reports and metadata of the current run")
	margin := fs.Float64("margin", -1, "points below the measurement (required)")
	sha := fs.String("sha", "", "commit the current run measured (required)")
	historyDir := fs.String("history", "", "directory with the reports of earlier full runs, one subdirectory <run id>-<head commit> each")
	confirm := fs.Int("confirm", 3, "comparable measurements a raise needs, the current one included")
	if err := rep.parse(fs, args); err != nil {
		return err
	}
	defer func() { err = rep.finish(err) }()
	// The default -1 marks a missing flag; NaN and infinite margins would
	// write invalid floors.
	if !(*margin >= 0 && *margin <= 100) {
		return errors.New("mutation: -margin is required and must be between 0 and 100")
	}
	if !hexRE.MatchString(*sha) {
		return errors.New("mutation: -sha is required and must be a full lowercase hex commit id")
	}
	if *confirm < 1 {
		return errors.New("mutation: -confirm must be at least 1")
	}
	header, base, err := readBaseline(*baseline)
	if err != nil {
		return err
	}
	history, err := readHistory(*historyDir)
	if err != nil {
		return err
	}
	out, notes, infra, err := ratchetConfirmed(base, *reports, *sha, history, *confirm, *margin)
	if err != nil {
		return err
	}
	for _, n := range notes {
		fmt.Println("note:", n.msg)
		if n.item.Reason != "" {
			rep.add(n.item)
		}
	}
	if infra {
		rep.setCategory(categoryInfrastructure)
		rep.incomplete()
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
func runListed(args []string) (err error) {
	fs := flag.NewFlagSet("listed", flag.ContinueOnError)
	rep := newGateReport("listed", categoryQualityRegression, `go -C tools/qa run . listed -baseline "$PWD/.github/quality/mutation.txt" -packages "$(go list ./...)"`)
	rep.register(fs)
	baseline := fs.String("baseline", ".github/quality/mutation.txt", "baseline file")
	packages := fs.String("packages", "", "every package of the module (go list ./...)")
	module := fs.String("module", "github.com/jobrunner/geotiff", "module path")
	if err := rep.parse(fs, args); err != nil {
		return err
	}
	defer func() { err = rep.finish(err) }()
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
		rep.add(Item{Package: pkg, Reason: "floors_missing", Expected: "an entry in " + filepath.Base(*baseline)})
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
