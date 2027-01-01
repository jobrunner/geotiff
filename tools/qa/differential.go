package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"math/big"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// DifferentialConfig holds .github/quality/differential.txt: the
// tolerances of the reference comparisons, keyed by "<domain> <metric>",
// and the committed fixtures that no generator writes, as a map from the
// repository path to the SHA-256 of its content in lowercase hex.
type DifferentialConfig struct {
	Tolerances   map[string]float64
	Unreferenced map[string]string
}

// DiffResult is the outcome of EvaluateDifferential. Mismatches are
// differences between the committed and the regenerated references,
// Unreferenced the committed fixtures that no generator writes and no
// unreferenced line names, and Infrastructure the problems of the
// reference environment that prevent a comparison. Stale are the paths of
// unreferenced lines that name no committed fixture outside the
// regenerated ones; they do not fail the gate.
type DiffResult struct {
	Mismatches     []DiffMismatch
	Unreferenced   []string
	Infrastructure []string
	Stale          []string
}

// DiffMismatch is one difference. File is the repository-relative path,
// Case the manifest case or the CSV row, Metric the manifest field or the
// tolerance. Expected is the committed value and Actual the regenerated
// one; a side that lacks the case, field or file reads absent.
type DiffMismatch struct {
	Domain, File, Case, Metric, Expected, Actual string
}

// absent stands for the missing side of a mismatch.
const absent = "(absent)"

// differentialMetrics are the known tolerances of differential.txt, by
// domain. qa differential uses crs projected_m and crs geographic_deg
// (csvMetrics); the tests of the library use the others, among them crs
// roundtrip_deg for the round trip through the Go code.
var differentialMetrics = map[string][]string{
	"crs":  {"projected_m", "geographic_deg", "roundtrip_deg"},
	"jpeg": {"max_sample_delta"},
	"webp": {"max_sample_delta"},
	"lerc": {"max_error"},
}

// csvMetrics are the crs tolerances that the comparison of reference.csv
// needs.
var csvMetrics = []string{"projected_m", "geographic_deg"}

// referenceTools are the tools whose versions in versions.json must equal
// those in reference-env.txt.
var referenceTools = []string{"gdal", "proj", "python", "pylerc", "libtiff"}

// corpusDomains maps the directories that scripts/regen.sh writes to
// their domain. A path below one of them belongs to that domain.
var corpusDomains = []struct{ dir, domain string }{
	{"testdata/gdal", "tiff"},
	{"crs/testdata", "crs"},
	{"lerc/testdata", "lerc"},
	{"internal/ccitt/testdata", "ccitt"},
}

// Reference files that are compared field by field (manifests) or with
// the crs tolerances; every other file is compared by SHA-256.
const referenceCSV = "crs/testdata/reference.csv"

var manifestFiles = []string{
	"testdata/gdal/manifest.json",
	"lerc/testdata/gen/cases.json",
	"lerc/testdata/esri/expected.json",
	"internal/ccitt/testdata/manifest.json",
}

// geographicEPSG are the geographic CRSs of reference.csv, whose forward
// results are degrees.
var geographicEPSG = map[int]bool{4326: true, 4258: true, 4269: true, 4283: true}

const referenceCSVHeader = "epsg,lon,lat,x,y,ilon,ilat"

// generatorSources are the files inside testdata directories that are
// generator sources or documentation, not fixtures. They are exact
// repository paths, so that a new one needs a change of tools/qa, a
// control surface; surfaces.txt covers them as fixtures or scripts.
var generatorSources = []string{
	"crs/testdata/README.md",
	"crs/testdata/gen.sh",
	"internal/ccitt/testdata/README.md",
	"internal/ccitt/testdata/gen.py",
	"internal/ccitt/testdata/gen.sh",
	"lerc/testdata/README.md",
	"lerc/testdata/gen.py",
	"testdata/external.expected",
	"testdata/external.sha256",
	"testdata/fetch.sh",
	"testdata/gen.py",
	"testdata/requirements.txt",
}

// excludedModules are the roots of the nested modules whose testdata
// directories are out of scope. The list is fixed: a go.mod elsewhere in
// the tree does not change the scope.
var excludedModules = []string{"tools/qa"}

// regenDirs are the directories that scripts/regen.sh writes. A committed
// file below one of them that the regeneration lacks is not_regenerated.
// Every manifest lists files of its own directory, so this covers the
// files that a manifest case names.
var regenDirs = []string{"testdata/gdal", "crs/testdata", "lerc/testdata/gen", "lerc/testdata/esri", "internal/ccitt/testdata"}

// fuzzHeader starts every file of a Go fuzz corpus.
const fuzzHeader = "go test fuzz v1\n"

var sha256HexRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// versionsFile is the file of scripts/regen.sh in OUTDIR; it is not a
// fixture.
const versionsFile = "versions.json"

func domainOf(rel string) string {
	for _, c := range corpusDomains {
		if strings.HasPrefix(rel, c.dir+"/") {
			return c.domain
		}
	}
	return "other"
}

// readDifferentialConfig reads differential.txt.
func readDifferentialConfig(p string) (DifferentialConfig, error) {
	f, err := os.Open(p) //nolint:gosec // G304: reading the configuration named on the command line is the purpose
	if err != nil {
		return DifferentialConfig{}, err
	}
	defer func() { _ = f.Close() }()
	return parseDifferentialConfig(p, f)
}

// parseDifferentialConfig parses lines "tolerance <domain> <metric>
// <value> # <reason>" and "unreferenced <path> sha256:<hex> # <reason>",
// where path is a clean repository path without glob characters. Every line
// needs a reason; blank lines and lines of only a comment are ignored. An
// unknown key, domain or metric, a value that is not a finite,
// non-negative number, a path that is not clean or holds a glob
// character, a malformed hash and a repeated tolerance or path are
// errors. name appears in error messages.
func parseDifferentialConfig(name string, r io.Reader) (DifferentialConfig, error) {
	cfg := DifferentialConfig{Tolerances: map[string]float64{}, Unreferenced: map[string]string{}}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line, reason, _ := strings.Cut(sc.Text(), "#")
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		err := func() error {
			if strings.TrimSpace(reason) == "" {
				return errors.New("want a reason after \"#\"")
			}
			switch f[0] {
			case "tolerance":
				if len(f) != 4 {
					return errors.New("want \"tolerance <domain> <metric> <value>\"")
				}
				metrics, ok := differentialMetrics[f[1]]
				if !ok {
					return fmt.Errorf("unknown domain %q", f[1])
				}
				if !slices.Contains(metrics, f[2]) {
					return fmt.Errorf("unknown metric %q of domain %s", f[2], f[1])
				}
				v, err := strconv.ParseFloat(f[3], 64)
				if err != nil || !(v >= 0 && !math.IsInf(v, 1)) {
					return fmt.Errorf("tolerance %s is not a finite, non-negative number", f[3])
				}
				key := f[1] + " " + f[2]
				if _, dup := cfg.Tolerances[key]; dup {
					return fmt.Errorf("tolerance %s repeated", key)
				}
				cfg.Tolerances[key] = v
			case "unreferenced":
				if len(f) != 3 {
					return errors.New("want \"unreferenced <path> sha256:<hex>\"")
				}
				p := f[1]
				if strings.ContainsAny(p, `*?[]\\`) || path.Clean(p) != p || path.IsAbs(p) || p == "." || p == ".." || strings.HasPrefix(p, "../") {
					return fmt.Errorf("path %s is not a clean repository path without glob characters", p)
				}
				if !sha256HexRE.MatchString(f[2]) {
					return fmt.Errorf("hash %s is not sha256:<64 lowercase hex digits>", f[2])
				}
				if _, dup := cfg.Unreferenced[p]; dup {
					return fmt.Errorf("path %s repeated", p)
				}
				cfg.Unreferenced[p] = strings.TrimPrefix(f[2], "sha256:")
			default:
				return fmt.Errorf("unknown key %q", f[0])
			}
			return nil
		}()
		if err != nil {
			return cfg, fmt.Errorf("%s:%d: %w", name, n, err)
		}
	}
	return cfg, sc.Err()
}

// readReferenceEnv reads reference-env.txt.
func readReferenceEnv(p string) (map[string]string, error) {
	f, err := os.Open(p) //nolint:gosec // G304: reading the reference environment named on the command line is the purpose
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return parseReferenceEnv(p, f)
}

// parseReferenceEnv parses lines "<key> <value>"; text after "#" and
// blank lines are ignored, a repeated key is an error.
func parseReferenceEnv(name string, r io.Reader) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line, _, _ := strings.Cut(sc.Text(), "#")
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) != 2 {
			return nil, fmt.Errorf("%s:%d: want \"<key> <value>\"", name, n)
		}
		if _, dup := out[f[0]]; dup {
			return nil, fmt.Errorf("%s:%d: key %s repeated", name, n, f[0])
		}
		out[f[0]] = f[1]
	}
	return out, sc.Err()
}

// readVersions reads the versions.json of scripts/regen.sh: one object of
// strings.
func readVersions(p string) (map[string]string, error) {
	data, err := os.ReadFile(p) //nolint:gosec // G304: reading the versions file named on the command line is the purpose
	if err != nil {
		return nil, err
	}
	var out map[string]string
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: trailing data", p)
	}
	if out == nil {
		return nil, fmt.Errorf("%s: not an object", p)
	}
	return out, nil
}

// EvaluateDifferential compares the committed references below want, a
// repository checkout, with the output of scripts/regen.sh in got.
// versions are the tool versions that regen.sh recorded and expected
// those of reference-env.txt.
//
// A tool of referenceTools that is missing from versions or has another
// version, and a reference file of manifestFiles or reference.csv that got
// lacks, are Infrastructure problems; the references are then not
// compared. Otherwise every file in got except versions.json must exist
// in want: manifests are compared field by field with the cases keyed by
// their "file" field, reference.csv row by row with the crs tolerances,
// and other files by SHA-256. A fixture in want is a file that isFixture
// accepts, outside the directories of wantSkips. A fixture that got lacks must have an
// unreferenced line with its SHA-256; a different content is a mismatch.
// Without a line it is a not_regenerated mismatch below regenDirs and
// Unreferenced elsewhere. An unreferenced line for a path that is no such
// fixture is Stale. The error reports unreadable or malformed input, an
// entry that is not a regular file, and a missing expected version or crs
// tolerance.
func EvaluateDifferential(want, got string, cfg DifferentialConfig, versions, expected map[string]string) (DiffResult, error) {
	var res DiffResult
	problems, err := versionProblems(versions, expected)
	if err != nil {
		return res, err
	}
	res.Infrastructure = problems
	for _, d := range []string{want, got} {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			return res, fmt.Errorf("%s is not a directory", d)
		}
	}
	for _, rel := range append(slices.Clone(manifestFiles), referenceCSV) {
		if st, err := os.Stat(filepath.Join(got, filepath.FromSlash(rel))); err != nil || !st.Mode().IsRegular() {
			res.Infrastructure = append(res.Infrastructure, rel+" not regenerated")
		}
	}
	if len(res.Infrastructure) > 0 {
		return res, nil
	}
	skip, err := wantSkips(want, got)
	if err != nil {
		return res, err
	}
	gotFiles, err := listFiles(got, nil, true, func(rel string) (bool, error) { return rel != versionsFile, nil })
	if err != nil {
		return res, err
	}
	wantFiles, err := listFiles(want, skip, false, func(rel string) (bool, error) { return isFixtureFile(want, rel) })
	if err != nil {
		return res, err
	}
	for _, rel := range gotFiles {
		if _, committed := slices.BinarySearch(wantFiles, rel); !committed {
			res.Mismatches = append(res.Mismatches, DiffMismatch{Domain: domainOf(rel), File: rel, Metric: "file", Expected: absent, Actual: "present"})
			continue
		}
		w, err := os.ReadFile(filepath.Join(want, filepath.FromSlash(rel))) //nolint:gosec // G304: the fixtures of the checkout are the input
		if err != nil {
			return res, err
		}
		g, err := os.ReadFile(filepath.Join(got, filepath.FromSlash(rel))) //nolint:gosec // G304: the regenerated references are the input
		if err != nil {
			return res, err
		}
		var ms []DiffMismatch
		switch {
		case slices.Contains(manifestFiles, rel):
			ms, err = diffManifest(rel, w, g)
		case rel == referenceCSV:
			ms, err = diffReferenceCSV(rel, w, g, cfg.Tolerances)
		default:
			if ws, gs := sha256Hex(w), sha256Hex(g); ws != gs {
				ms = []DiffMismatch{{Domain: domainOf(rel), File: rel, Metric: "sha256", Expected: ws, Actual: gs}}
			}
		}
		if err != nil {
			return res, err
		}
		res.Mismatches = append(res.Mismatches, ms...)
	}
	listedFixtures := map[string]bool{}
	for _, rel := range wantFiles {
		if _, generated := slices.BinarySearch(gotFiles, rel); generated {
			continue
		}
		sum, listed := cfg.Unreferenced[rel]
		switch {
		case !listed && inRegenDir(rel):
			res.Mismatches = append(res.Mismatches, DiffMismatch{Domain: domainOf(rel), File: rel, Metric: "file", Expected: "present", Actual: absent})
			continue
		case !listed:
			res.Unreferenced = append(res.Unreferenced, rel)
			continue
		}
		listedFixtures[rel] = true
		data, err := os.ReadFile(filepath.Join(want, filepath.FromSlash(rel))) //nolint:gosec // G304: the fixtures of the checkout are the input
		if err != nil {
			return res, err
		}
		if h := sha256Hex(data); h != sum {
			res.Mismatches = append(res.Mismatches, DiffMismatch{Domain: domainOf(rel), File: rel, Metric: "sha256", Expected: sum, Actual: h})
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(cfg.Unreferenced)) {
		if !listedFixtures[rel] {
			res.Stale = append(res.Stale, rel)
		}
	}
	return res, nil
}

// inRegenDir reports whether rel lies below one of regenDirs.
func inRegenDir(rel string) bool {
	return slices.ContainsFunc(regenDirs, func(d string) bool { return strings.HasPrefix(rel, d+"/") })
}

// isFixture reports whether the slash-separated relative path lies below
// a directory named testdata and is not one of generatorSources.
func isFixture(rel string) bool {
	segs := strings.Split(rel, "/")
	return slices.Contains(segs[:len(segs)-1], "testdata") && !slices.Contains(generatorSources, rel)
}

// isFuzzCorpusPath reports whether rel has the form
// <dir>/testdata/fuzz/<FuzzName>/<file>, where dir holds no testdata
// segment.
func isFuzzCorpusPath(rel string) bool {
	segs := strings.Split(rel, "/")
	n := len(segs)
	return n >= 4 && segs[n-4] == "testdata" && segs[n-3] == "fuzz" && fuzzTargetRE.MatchString(segs[n-2]) &&
		!slices.Contains(segs[:n-4], "testdata")
}

// isFixtureFile is isFixture for the file rel below root, except that an
// entry of a Go fuzz corpus is no fixture: its path satisfies
// isFuzzCorpusPath and its content starts with fuzzHeader. Such an entry
// has no expected value, only the property that it does not crash; the
// fixture rule of qa policy still guards its change or deletion.
func isFixtureFile(root, rel string) (bool, error) {
	if !isFixture(rel) {
		return false, nil
	}
	if !isFuzzCorpusPath(rel) {
		return true, nil
	}
	f, err := os.Open(filepath.Join(root, filepath.FromSlash(rel))) //nolint:gosec // G304: the fixtures of the checkout are the input
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, len(fuzzHeader))
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return false, err
	}
	return string(head[:n]) != fuzzHeader, nil
}

// wantSkips returns the directories of want, relative to it, that the
// fixture walk skips: .git, the excludedModules and got when it lies
// inside want. got must not be want itself.
func wantSkips(want, got string) ([]string, error) {
	aw, err := filepath.Abs(want)
	if err != nil {
		return nil, err
	}
	ag, err := filepath.Abs(got)
	if err != nil {
		return nil, err
	}
	skip := append([]string{".git"}, excludedModules...)
	// Rel fails only for paths on different volumes: got is then outside.
	if rel, rerr := filepath.Rel(aw, ag); rerr == nil {
		switch {
		case rel == ".":
			return nil, errors.New("the regeneration output is the checkout itself")
		case rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)):
			skip = append(skip, filepath.ToSlash(rel))
		}
	}
	return skip, nil
}

// listFiles returns the sorted slash-separated paths relative to root of
// the files below root that keep accepts. The directories named by skip,
// relative to root, are skipped. Symbolic links are never followed: an
// entry that is neither a directory nor a regular file is an error when
// strict is set, as for the regeneration output, which must hold regular
// files only, or when its path has a testdata segment.
func listFiles(root string, skip []string, strict bool, keep func(rel string) (bool, error)) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case d.IsDir():
			if slices.Contains(skip, rel) {
				return filepath.SkipDir
			}
			return nil
		case !d.Type().IsRegular():
			if strict || slices.Contains(strings.Split(rel, "/"), "testdata") {
				return fmt.Errorf("%s is not a regular file (%s)", rel, d.Type())
			}
			return nil
		}
		ok, err := keep(rel)
		if ok {
			out = append(out, rel)
		}
		return err
	})
	slices.Sort(out)
	return out, err
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// manifestCases decodes a manifest: an array of cases, or an object whose
// "cases" array holds them and whose other fields form the header. Every
// case is an object with a unique string "file".
func manifestCases(name string, data []byte) (header map[string]any, cases map[string]any, err error) {
	if err := checkDuplicateKeys(data); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", name, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", name, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, nil, fmt.Errorf("%s: trailing data", name)
	}
	var list []any
	switch t := v.(type) {
	case []any:
		list = t
	case map[string]any:
		l, ok := t["cases"].([]any)
		if !ok {
			return nil, nil, fmt.Errorf("%s: no cases array", name)
		}
		header = maps.Clone(t)
		delete(header, "cases")
		list = l
	default:
		return nil, nil, fmt.Errorf("%s: neither an array nor an object", name)
	}
	cases = map[string]any{}
	for i, c := range list {
		obj, _ := c.(map[string]any)
		file, ok := obj["file"].(string)
		if !ok || file == "" {
			return nil, nil, fmt.Errorf("%s: case %d has no file", name, i)
		}
		if _, dup := cases[file]; dup {
			return nil, nil, fmt.Errorf("%s: case %s repeated", name, file)
		}
		cases[file] = obj
	}
	return header, cases, nil
}

// checkDuplicateKeys reports an object in the JSON document data that
// repeats a key; encoding/json would keep the last value silently.
func checkDuplicateKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	// Each element of stack is the set of keys of an open object, or nil
	// for an open array; expectKey tells whether the next token of an
	// object is a key.
	var stack []map[string]bool
	expectKey := []bool{}
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		top := len(stack) - 1
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{':
				if top >= 0 && stack[top] != nil {
					expectKey[top] = true
				}
				stack, expectKey = append(stack, map[string]bool{}), append(expectKey, true)
			case '[':
				if top >= 0 && stack[top] != nil {
					expectKey[top] = true
				}
				stack, expectKey = append(stack, nil), append(expectKey, false)
			default:
				stack, expectKey = stack[:top], expectKey[:top]
			}
			continue
		}
		if top < 0 || stack[top] == nil {
			continue
		}
		if expectKey[top] {
			k, _ := tok.(string)
			if stack[top][k] {
				return fmt.Errorf("key %q repeated", k)
			}
			stack[top][k] = true
			expectKey[top] = false
			continue
		}
		expectKey[top] = true
	}
}

// diffManifest compares two manifests field by field.
func diffManifest(rel string, want, got []byte) ([]DiffMismatch, error) {
	wh, wc, err := manifestCases("committed "+rel, want)
	if err != nil {
		return nil, err
	}
	gh, gc, err := manifestCases("regenerated "+rel, got)
	if err != nil {
		return nil, err
	}
	domain := domainOf(rel)
	var out []DiffMismatch
	add := func(c, metric, e, a string) {
		out = append(out, DiffMismatch{Domain: domain, File: rel, Case: c, Metric: metric, Expected: e, Actual: a})
	}
	diffValue("", wh, gh, func(metric, e, a string) { add("", metric, e, a) })
	for _, file := range unionKeys(wc, gc) {
		w, inWant := wc[file]
		g, inGot := gc[file]
		switch {
		case !inGot:
			add(file, "case", "present", absent)
		case !inWant:
			add(file, "case", absent, "present")
		default:
			diffValue("", w, g, func(metric, e, a string) { add(file, metric, e, a) })
		}
	}
	return out, nil
}

func unionKeys[V any](a, b map[string]V) []string {
	keys := slices.Collect(maps.Keys(a))
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

// diffValue compares two decoded JSON values and calls report for every
// differing leaf with its path, such as "ref.bands[0].dataSha256", and
// both values as JSON. Numbers are equal when their values are equal, so
// 9.0 equals 9. A missing field or array element reads absent.
func diffValue(p string, want, got any, report func(metric, expected, actual string)) {
	child := func(k string) string {
		if p == "" {
			return k
		}
		return p + "." + k
	}
	wm, wIsMap := want.(map[string]any)
	gm, gIsMap := got.(map[string]any)
	if wIsMap && gIsMap {
		for _, k := range unionKeys(wm, gm) {
			w, inWant := wm[k]
			g, inGot := gm[k]
			switch {
			case !inGot:
				report(child(k), encodeJSON(w), absent)
			case !inWant:
				report(child(k), absent, encodeJSON(g))
			default:
				diffValue(child(k), w, g, report)
			}
		}
		return
	}
	wa, wIsArr := want.([]any)
	ga, gIsArr := got.([]any)
	if wIsArr && gIsArr {
		for i := range max(len(wa), len(ga)) {
			ip := fmt.Sprintf("%s[%d]", p, i)
			switch {
			case i >= len(ga):
				report(ip, encodeJSON(wa[i]), absent)
			case i >= len(wa):
				report(ip, absent, encodeJSON(ga[i]))
			default:
				diffValue(ip, wa[i], ga[i], report)
			}
		}
		return
	}
	if wn, ok := want.(json.Number); ok {
		if gn, ok := got.(json.Number); ok && numbersEqual(wn, gn) {
			return
		}
	}
	if e, a := encodeJSON(want), encodeJSON(got); e != a {
		report(p, e, a)
	}
}

// numbersEqual compares two JSON numbers exactly.
func numbersEqual(a, b json.Number) bool {
	if a == b {
		return true
	}
	x, okx := new(big.Rat).SetString(string(a))
	y, oky := new(big.Rat).SetString(string(b))
	return okx && oky && x.Cmp(y) == 0
}

func encodeJSON(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// csvRow is one row of reference.csv: the key "epsg,lon,lat" as written
// and the numeric results.
type csvRow struct {
	epsg                int
	x, y, ilon, ilat    float64
	xs, ys, ilons, ilas string
}

func parseReferenceCSV(name string, data []byte) (map[string]csvRow, error) {
	recs, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if len(recs) == 0 || strings.Join(recs[0], ",") != referenceCSVHeader {
		return nil, fmt.Errorf("%s: header is not %s", name, referenceCSVHeader)
	}
	out := map[string]csvRow{}
	for i, r := range recs[1:] {
		if len(r) != 7 {
			return nil, fmt.Errorf("%s:%d: want 7 columns", name, i+2)
		}
		epsg, err := strconv.Atoi(r[0])
		if err != nil {
			return nil, fmt.Errorf("%s:%d: epsg %q", name, i+2, r[0])
		}
		row := csvRow{epsg: epsg, xs: r[3], ys: r[4], ilons: r[5], ilas: r[6]}
		for j, dst := range []*float64{&row.x, &row.y, &row.ilon, &row.ilat} {
			if *dst, err = strconv.ParseFloat(r[3+j], 64); err != nil {
				return nil, fmt.Errorf("%s:%d: column %d: %w", name, i+2, 4+j, err)
			}
		}
		key := strings.Join(r[:3], ",")
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("%s:%d: row %s repeated", name, i+2, key)
		}
		out[key] = row
	}
	return out, nil
}

// diffReferenceCSV compares reference.csv row by row. The forward result
// (x, y) may deviate by crs projected_m metres, or crs geographic_deg
// degrees for a geographic CRS; the inverse (ilon, ilat), which is PROJ's
// inverse regenerated and not a round trip through the Go code, by crs
// geographic_deg degrees. A deviation is the Euclidean distance of the
// differences, with longitudes wrapped to [-180, 180]. A value that is not
// finite matches only the same text.
func diffReferenceCSV(rel string, want, got []byte, tol map[string]float64) ([]DiffMismatch, error) {
	for _, m := range csvMetrics {
		if _, ok := tol["crs "+m]; !ok {
			return nil, fmt.Errorf("differential configuration has no tolerance crs %s", m)
		}
	}
	wr, err := parseReferenceCSV("committed "+rel, want)
	if err != nil {
		return nil, err
	}
	gr, err := parseReferenceCSV("regenerated "+rel, got)
	if err != nil {
		return nil, err
	}
	var out []DiffMismatch
	add := func(key, metric, e, a string) {
		out = append(out, DiffMismatch{Domain: "crs", File: rel, Case: key, Metric: metric, Expected: e, Actual: a})
	}
	wrap := func(d float64) float64 { return math.Remainder(d, 360) }
	for _, key := range unionKeys(wr, gr) {
		w, inWant := wr[key]
		g, inGot := gr[key]
		switch {
		case !inGot:
			add(key, "case", "present", absent)
			continue
		case !inWant:
			add(key, "case", absent, "present")
			continue
		}
		metric, dx := "projected_m", g.x-w.x
		if geographicEPSG[w.epsg] {
			metric, dx = "geographic_deg", wrap(dx)
		}
		check := func(metric string, dev float64, ws, gs string) {
			t := tol["crs "+metric]
			if ws == gs || dev <= t {
				return
			}
			add(key, metric, fmt.Sprintf("%s (tolerance %g)", ws, t), fmt.Sprintf("%s (deviation %.3g)", gs, dev))
		}
		// NaN fails dev <= t, so a non-finite value differs unless its
		// text is the same.
		check(metric, math.Hypot(dx, g.y-w.y), w.xs+" "+w.ys, g.xs+" "+g.ys)
		check("geographic_deg", math.Hypot(wrap(g.ilon-w.ilon), g.ilat-w.ilat), w.ilons+" "+w.ilas, g.ilons+" "+g.ilas)
	}
	return out, nil
}

// diffReason is the report reason of a mismatch.
func diffReason(m DiffMismatch) string {
	switch {
	case m.Expected == absent:
		return "not_committed"
	case m.Actual == absent:
		return "not_regenerated"
	default:
		return "reference_mismatch"
	}
}

// stepIDRE matches the id of a workflow step.
var stepIDRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// differentialNotRun reports a run of differential.yml in which the step
// step failed before the tests ran (-not-run): an error with the category
// infrastructure that names the step, so that every run leaves a gate
// report. It takes no other input, since the run produced none; the
// reproduce command names the seed only as a placeholder.
func differentialNotRun(step string, inputs ...string) error {
	if !stepIDRE.MatchString(step) {
		return fmt.Errorf("differential: -not-run %q is not the id of a workflow step", step)
	}
	if slices.ContainsFunc(inputs, func(s string) bool { return s != "" }) {
		return errors.New("differential: -not-run takes no other input of -mode external")
	}
	return fmt.Errorf("differential: the tests did not run: the step %s failed before them", step)
}

// runDifferential compares the committed references with a regeneration
// (CI-004).
func runDifferential(args []string) (err error) {
	fs := flag.NewFlagSet("differential", flag.ContinueOnError)
	rep := newGateReport("differential", categoryCode,
		`scripts/reference-env.sh scripts/regen.sh .regen && go -C tools/qa run . differential -want "$PWD" -got "$PWD/.regen" `+
			`-config "$PWD/.github/quality/differential.txt" -versions "$PWD/.regen/versions.json" -expect-env "$PWD/.github/quality/reference-env.txt"`)
	rep.register(fs)
	want := fs.String("want", "", "repository checkout with the committed references (required)")
	got := fs.String("got", "", "output directory of scripts/regen.sh (required)")
	config := fs.String("config", "", "tolerances and unreferenced fixtures, .github/quality/differential.txt (required)")
	versionsPath := fs.String("versions", "", "versions.json written by scripts/regen.sh or scripts/reference-versions.sh (required)")
	expectEnv := fs.String("expect-env", "", "reference environment, .github/quality/reference-env.txt (required)")
	mode := fs.String("mode", "regenerate", "regenerate: compare the committed references with a regeneration; external: evaluate a run of the external and the extended corpus")
	events := fs.String("events", "", "external: go test -json output of TestExternalCorpus and TestExtendedCorpus (required)")
	extended := fs.String("extended", "", "external: the extended corpus of testdata/gen.py --extended (required)")
	seed := fs.String("seed", "", "external: the seed of the extended corpus (required)")
	copyInputs := fs.String("copy-inputs", "", "external: directory to copy the input file of every deviation into")
	privateDir := fs.String("private-dir", "", "external: directory for the details and inputs of findings that must stay private (G5)")
	plainOK := fs.String("plain-ok", "", "external: file written only when the run has no finding that must stay private")
	notRun := fs.String("not-run", "", "external: the id of the workflow step that failed before the tests ran; only writes an error report that names it")
	if err := rep.parse(fs, args); err != nil {
		return err
	}
	defer func() { err = rep.finish(err) }()
	if fs.NArg() > 0 {
		return fmt.Errorf("differential: unexpected arguments %q", fs.Args())
	}
	switch *mode {
	case "regenerate":
		if *events != "" || *extended != "" || *seed != "" || *copyInputs != "" || *privateDir != "" || *plainOK != "" || *notRun != "" {
			return errors.New("differential: -events, -extended, -seed, -copy-inputs, -private-dir, -plain-ok and -not-run need -mode external")
		}
	case "external":
		rep.rep.Mode = "external"
		if *got != "" || *config != "" {
			return errors.New("differential: -got and -config do not apply to -mode external")
		}
		if *notRun != "" {
			rep.rep.Reproduce = externalReproduce("<seed>")
			return differentialNotRun(*notRun, *want, *events, *extended, *seed, *versionsPath, *expectEnv, *copyInputs, *privateDir, *plainOK)
		}
		return runDifferentialExternal(rep, externalOptions{want: *want, events: *events, extended: *extended, seed: *seed,
			versions: *versionsPath, expectEnv: *expectEnv, copyInputs: *copyInputs, privateDir: *privateDir, plainOK: *plainOK})
	default:
		return fmt.Errorf("differential: unknown -mode %q, want regenerate or external", *mode)
	}
	if *want == "" || *got == "" || *config == "" || *versionsPath == "" || *expectEnv == "" {
		return errors.New("differential: -want, -got, -config, -versions and -expect-env are required")
	}
	cfg, err := readDifferentialConfig(*config)
	if err != nil {
		return err
	}
	expected, err := readReferenceEnv(*expectEnv)
	if err != nil {
		return err
	}
	versions, err := readVersions(*versionsPath)
	if err != nil {
		return err
	}
	rep.artifact(filepath.Base(*versionsPath))
	res, err := EvaluateDifferential(*want, *got, cfg, versions, expected)
	if err != nil {
		return err
	}
	if len(res.Infrastructure) > 0 {
		return fmt.Errorf("differential: reference environment: %s", strings.Join(res.Infrastructure, "; "))
	}
	slices.SortStableFunc(res.Mismatches, func(a, b DiffMismatch) int { return strings.Compare(a.File, b.File) })
	for _, m := range res.Mismatches {
		name := strings.Join(slices.DeleteFunc([]string{m.Domain, m.Case, m.Metric}, func(s string) bool { return s == "" }), " ")
		fmt.Printf("FAIL %s: %s: expected %s, got %s\n", m.File, name, m.Expected, m.Actual)
		rep.add(Item{File: m.File, Name: name, Reason: diffReason(m), Expected: m.Expected, Actual: m.Actual})
	}
	for _, rel := range res.Unreferenced {
		data, err := os.ReadFile(filepath.Join(*want, filepath.FromSlash(rel))) //nolint:gosec // G304: the fixtures of the checkout are the input
		if err != nil {
			return err
		}
		sum := "sha256:" + sha256Hex(data)
		fmt.Printf("FAIL %s: no generator writes this fixture (add an approved line \"unreferenced %s %s # <reason>\" to .github/quality/differential.txt)\n", rel, rel, sum)
		rep.add(Item{File: rel, Reason: "unreferenced_fixture", Expected: "written by a generator of scripts/regen.sh or named by an approved unreferenced line",
			Actual: "not regenerated, " + sum})
	}
	for _, rel := range res.Stale {
		fmt.Printf("note: %s: the unreferenced line names no committed fixture outside the regenerated ones; remove it\n", rel)
		rep.add(Item{File: rel, Reason: "stale_unreferenced", Expected: "a committed fixture that no generator writes", Actual: "absent or regenerated"})
	}
	switch {
	case len(res.Mismatches) > 0:
		return errGate
	case len(res.Unreferenced) > 0:
		rep.setCategory(categoryPolicy)
		return errGate
	}
	fmt.Printf("differential: %s matches the regenerated references\n", *want)
	return nil
}
