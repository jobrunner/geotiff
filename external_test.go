package geotiff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// requireExternal reports whether GEOTIFF_REQUIRE_EXTERNAL=1 is set, as in
// the scheduled workflow differential.yml. A missing reference tool or
// missing data then fails the external tests instead of skipping them.
func requireExternal() bool { return os.Getenv("GEOTIFF_REQUIRE_EXTERNAL") == "1" }

// skipUnlessRequired skips t, or fails it with an infrastructure marker
// when the external data is required.
func skipUnlessRequired(t *testing.T, msg string) {
	t.Helper()
	if requireExternal() {
		infrastructure(t, "", "reference", "available (GEOTIFF_REQUIRE_EXTERNAL=1)", msg)
		t.FailNow()
	}
	t.Skip(msg)
}

// infrastructureMarker starts the line with which infrastructure reports
// a missing reference tool, missing data or an outcome of the external
// corpus other than testdata/external.expected. qa differential -mode
// external maps it to the category infrastructure, not code.
const infrastructureMarker = "differential-infrastructure: "

// infrastructure fails t with one infrastructure problem, as a JSON object
// on one line after infrastructureMarker.
func infrastructure(t testing.TB, file, field, expected, actual string) {
	t.Helper()
	marker(t, infrastructureMarker, file, "", field, expected, actual)
}

// marker fails t with the JSON object of one finding after prefix.
func marker(t testing.TB, prefix, file, kase, field, expected, actual string) {
	t.Helper()
	b, err := json.Marshal(map[string]string{"file": file, "case": kase, "field": field, "expected": expected, "actual": actual})
	if err != nil {
		t.Fatal(err)
	}
	t.Errorf("%s%s", prefix, b)
}

// deviationMarker starts the line with which deviation reports a result
// that differs from the reference; qa differential -mode external reads
// it from the test events (tools/qa/differential_external.go).
const deviationMarker = "differential-deviation: "

// deviation fails t with one difference between the reference (expected)
// and the library (actual) for field of case in the input file, as a
// JSON object on one line after deviationMarker.
func deviation(t testing.TB, file, kase, field, expected, actual string) {
	t.Helper()
	marker(t, deviationMarker, file, kase, field, expected, actual)
}

// TestExternalCorpus decodes every TIFF downloaded by testdata/fetch.sh (GDAL
// autotest data, libtiff test images, OSGeo GeoTIFF samples) and compares
// the per-band checksums with what the installed GDAL computes. It is
// skipped when the corpus or GDAL is missing, unless GEOTIFF_REQUIRE_EXTERNAL
// is 1: then it fails, and it also fails when a file of
// testdata/external.sha256 is missing, no file matches GDAL, or the
// outcome of a file differs from testdata/external.expected.
//
// Every file has one outcome: identical, lossy (JPEG data, whose checksums
// differ between IDCT implementations; not compared), unsupported (a
// feature this package reports as ErrUnsupported) or skip:<reason> for a
// file GDAL does not read (gdal_failed, gdal_error), that is too large
// (too_large) or that GDAL does not read in time (timeout). A difference
// from GDAL is a deviation. The test logs the outcome of every file that
// is not identical. With GEOTIFF_EXTERNAL_EXPECTED_OUT=FILE it writes the
// outcomes to FILE, the way testdata/external.expected is made.
func TestExternalCorpus(t *testing.T) {
	if testing.Short() {
		skipUnlessRequired(t, "short mode")
	}
	if _, err := exec.LookPath("gdalinfo"); err != nil {
		skipUnlessRequired(t, "gdalinfo not installed")
	}
	var files []string
	filepath.WalkDir(externalDir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			ext := strings.ToLower(filepath.Ext(p))
			if ext == ".tif" || ext == ".tiff" {
				files = append(files, p)
			}
		}
		return nil
	})
	if len(files) == 0 {
		skipUnlessRequired(t, "no external corpus; run testdata/fetch.sh")
	}
	sort.Strings(files)
	if requireExternal() {
		requireListedFiles(t, files)
	}

	var (
		mu       sync.Mutex
		outcomes = map[string]string{} // by path relative to externalDir
		deviates = map[string]bool{}
	)
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, f := range files {
		wg.Add(1)
		sem <- struct{}{}
		go func(f string) {
			defer wg.Done()
			defer func() { <-sem }()
			res, d := checkAgainstGDAL(f)
			rel := strings.TrimPrefix(filepath.ToSlash(f), externalDir+"/")
			mu.Lock()
			defer mu.Unlock()
			switch res {
			case resMatch:
				outcomes[rel] = "identical"
			case resSkip:
				outcomes[rel] = "skip:" + d.actual
			case resUnsupported:
				outcomes[rel] = "unsupported"
				t.Logf("%s: unsupported: %s", rel, d.actual)
			case resLossy:
				outcomes[rel] = "lossy"
			default:
				deviates[rel] = true
				deviation(t, filepath.ToSlash(f), filepath.Base(f), d.field, d.expected, d.actual)
			}
		}(f)
	}
	wg.Wait()
	counts := map[string]int{}
	for _, rel := range slices.Sorted(maps.Keys(outcomes)) {
		o := outcomes[rel]
		counts[strings.SplitN(o, ":", 2)[0]]++
		if o != "identical" && o != "unsupported" {
			t.Logf("%s: %s", rel, o)
		}
	}
	t.Logf("%d files: %d identical to GDAL, %d lossy JPEG (not compared), %d unsupported, %d skipped, %d deviating",
		len(files), counts["identical"], counts["lossy"], counts["unsupported"], counts["skip"], len(deviates))
	if out := os.Getenv("GEOTIFF_EXTERNAL_EXPECTED_OUT"); out != "" {
		writeExpectedOutcomes(t, out, outcomes, deviates)
	}
	if !requireExternal() {
		return
	}
	if counts["identical"] == 0 {
		infrastructure(t, "", "identical", "at least one file identical to GDAL", "none; GDAL or the corpus is unusable")
	}
	compareExpectedOutcomes(t, outcomes, deviates)
}

// externalDir is the directory of the external corpus, externalExpected
// the expected outcome of each of its files.
const (
	externalDir      = "testdata/external"
	externalExpected = "testdata/external.expected"
)

// outcomeRE matches the outcomes of testdata/external.expected.
var outcomeRE = regexp.MustCompile(`^(identical|lossy|unsupported|skip:(gdal_failed|gdal_error|too_large|timeout))$`)

// readExpectedOutcomes parses testdata/external.expected: lines
// "<path> <outcome>" with the path relative to testdata/external; blank
// lines and lines starting with "#" are ignored.
func readExpectedOutcomes(t *testing.T) map[string]string {
	t.Helper()
	data, err := os.ReadFile(externalExpected)
	if err != nil {
		infrastructure(t, externalExpected, "expected outcomes", "readable", err.Error())
		t.FailNow()
	}
	want := map[string]string{}
	for n, line := range strings.Split(string(data), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 2 || !outcomeRE.MatchString(f[1]) || want[f[0]] != "" {
			infrastructure(t, externalExpected, "expected outcomes", "<path> <outcome>, once per path", fmt.Sprintf("line %d: %q", n+1, line))
			t.FailNow()
		}
		want[f[0]] = f[1]
	}
	return want
}

// compareExpectedOutcomes reports every difference of diffOutcomes
// between testdata/external.expected and the outcomes of the run.
func compareExpectedOutcomes(t *testing.T, got map[string]string, deviates map[string]bool) {
	t.Helper()
	for _, d := range diffOutcomes(readExpectedOutcomes(t), got, deviates) {
		infrastructure(t, externalDir+"/"+d[0], "outcome", d[1], d[2])
	}
}

// diffOutcomes returns (path, expected, actual) for every file whose
// outcome differs from want, is missing from got or is not listed in
// want, sorted by path; a missing side reads (absent). A file with a
// deviation is reported as a deviation only and left out here.
func diffOutcomes(want, got map[string]string, deviates map[string]bool) [][3]string {
	var out [][3]string
	for _, rel := range slices.Sorted(maps.Keys(want)) {
		g, ok := got[rel]
		switch {
		case deviates[rel]:
		case !ok:
			out = append(out, [3]string{rel, want[rel], "(absent)"})
		case g != want[rel]:
			out = append(out, [3]string{rel, want[rel], g})
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(got)) {
		if _, ok := want[rel]; !ok && !deviates[rel] {
			out = append(out, [3]string{rel, "(absent)", got[rel]})
		}
	}
	slices.SortStableFunc(out, func(a, b [3]string) int { return strings.Compare(a[0], b[0]) })
	return out
}

// writeExpectedOutcomes writes the outcomes in the form of
// testdata/external.expected. A run with a deviation writes nothing.
func writeExpectedOutcomes(t *testing.T, path string, outcomes map[string]string, deviates map[string]bool) {
	t.Helper()
	if len(deviates) > 0 {
		t.Fatalf("not writing %s: %d files deviate from GDAL", path, len(deviates))
	}
	// A timeout depends on the speed of the environment, not on the file,
	// so it is no expected outcome.
	for _, rel := range slices.Sorted(maps.Keys(outcomes)) {
		if outcomes[rel] == "skip:timeout" {
			t.Fatalf("not writing %s: %s timed out in GDAL; rerun on a faster host", path, rel)
		}
	}
	var b strings.Builder
	b.WriteString(expectedHeader)
	for _, rel := range slices.Sorted(maps.Keys(outcomes)) {
		fmt.Fprintf(&b, "%s %s\n", rel, outcomes[rel])
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// expectedHeader starts testdata/external.expected.
const expectedHeader = `# Expected outcome of every file of the external corpus (CI-004), as
# TestExternalCorpus determines it in the reference environment of
# .github/quality/reference-env.txt with the files of
# testdata/external.sha256: identical, lossy, unsupported or
# skip:<gdal_failed|gdal_error|too_large|timeout>. With
# GEOTIFF_REQUIRE_EXTERNAL=1 every difference fails the test with the
# category infrastructure. Written by the test with
# GEOTIFF_EXTERNAL_EXPECTED_OUT (CONTRIBUTING.md, External corpus); a
# change needs an approval.
`

// requireListedFiles fails t unless every file of testdata/external.sha256
// is among the files found below testdata/external.
func requireListedFiles(t *testing.T, files []string) {
	t.Helper()
	data, err := os.ReadFile("testdata/external.sha256")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, f := range files {
		found[filepath.ToSlash(f)] = true
	}
	n := 0
	for line := range strings.Lines(string(data)) {
		_, rel, ok := strings.Cut(strings.TrimSpace(line), "  ")
		if !ok {
			t.Fatalf("testdata/external.sha256: malformed line %q", line)
		}
		n++
		if !found["testdata/external/"+rel] {
			infrastructure(t, "testdata/external/"+rel, "file", "present (testdata/external.sha256)", "missing; run testdata/fetch.sh")
		}
	}
	if n == 0 {
		infrastructure(t, "testdata/external.sha256", "file", "a list of files", "empty")
		t.FailNow()
	}
}

// gdalDiff is the outcome of checkAgainstGDAL beyond its result: the
// differing field with the GDAL (expected) and the library (actual) value,
// or in actual the reason a file is unsupported.
type gdalDiff struct{ field, expected, actual string }

type checkResult int

const (
	resMatch checkResult = iota
	resMismatch
	resUnsupported
	resLossy
	resSkip // gdalDiff.actual holds the reason
)

// gdalSkip is the skip result with its reason: timeout when ctx expired,
// reason otherwise.
func gdalSkip(ctx context.Context, reason string) (checkResult, gdalDiff) {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		reason = "timeout"
	}
	return resSkip, gdalDiff{actual: reason}
}

// damagedTimeout bounds the opening of a file and the decode of a file GDAL
// reports errors for. It is generous, since the reference environment may
// run emulated; running past it is a library_error finding (field read or
// decode), which stays private.
const damagedTimeout = 2 * time.Minute

// openWithin opens the file path with ctx, so that parsing it stops when
// ctx ends. closeFile closes the dataset and the file.
func openWithin(ctx context.Context, path string, opts ...Option) (ds *Dataset, closeFile func(), err error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	st, err := fh.Stat()
	if err == nil {
		ds, err = Open(ctx, fh, st.Size(), opts...)
	}
	if err != nil {
		_ = fh.Close()
		return nil, nil, err
	}
	return ds, func() { ds.Close(); _ = fh.Close() }, nil
}

func checkAgainstGDAL(path string) (checkResult, gdalDiff) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// Skip huge rasters (GDAL's autotest has sparse files of billions of
	// pixels) before asking GDAL for checksums.
	if out, err := exec.CommandContext(ctx, "gdalinfo", "-json", "-nomd", path).Output(); err == nil {
		var sz struct {
			Size  []int `json:"size"`
			Bands []any `json:"bands"`
		}
		if json.Unmarshal(out, &sz) != nil || len(sz.Size) != 2 ||
			int64(sz.Size[0])*int64(sz.Size[1])*int64(len(sz.Bands)) > 60_000_000 {
			return resSkip, gdalDiff{actual: "too_large"}
		}
	} else {
		return gdalSkip(ctx, "gdal_failed")
	}
	cmd := exec.CommandContext(ctx, "gdalinfo", "-json", "-checksum", "-nomd", path)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return gdalSkip(ctx, "gdal_failed")
	}
	if strings.Contains(stderr.String(), "ERROR") {
		// A deliberately damaged file that GDAL cannot read either. Decode
		// it anyway: it must fail or succeed cleanly, without hanging or
		// panicking.
		// The decode has a context of its own, so that its time never
		// turns the outcome into a GDAL timeout; a decode that does not
		// end in damagedTimeout is a finding.
		dctx, dcancel := context.WithTimeout(context.Background(), damagedTimeout)
		defer dcancel()
		if ds, closeFile, err := openWithin(dctx, path, WithCache(NewCache(8<<20))); err == nil {
			ds.ReadWindow(dctx, Window{Width: ds.Width(), Height: ds.Height()}, FromOverview(0))
			closeFile()
		}
		if errors.Is(dctx.Err(), context.DeadlineExceeded) {
			return resMismatch, gdalDiff{field: "decode", expected: "fails or succeeds within " + damagedTimeout.String(), actual: "timed out"}
		}
		return resSkip, gdalDiff{actual: "gdal_error"}
	}
	var info struct {
		Driver string `json:"driverShortName"`
		Size   []int  `json:"size"`
		Bands  []struct {
			Checksum int    `json:"checksum"`
			Type     string `json:"type"`
		} `json:"bands"`
	}
	if json.Unmarshal(out, &info) != nil || info.Driver != "GTiff" || len(info.Bands) == 0 {
		return resSkip, gdalDiff{actual: "gdal_failed"}
	}
	octx, ocancel := context.WithTimeout(context.Background(), damagedTimeout)
	defer ocancel()
	ds, closeFile, err := openWithin(octx, path, WithCache(NewCache(64<<20)))
	if err != nil {
		if errors.Is(err, ErrUnsupported) {
			return resUnsupported, gdalDiff{actual: err.Error()}
		}
		if errors.Is(octx.Err(), context.DeadlineExceeded) {
			return resMismatch, gdalDiff{field: "read", expected: "opened within " + damagedTimeout.String(), actual: "timed out"}
		}
		return resMismatch, gdalDiff{field: "open", expected: "readable (GDAL reads it)", actual: err.Error()}
	}
	defer closeFile()
	if ds.Width() != info.Size[0] || ds.Height() != info.Size[1] {
		return resMismatch, gdalDiff{field: "size", expected: fmt.Sprintf("%dx%d", info.Size[0], info.Size[1]),
			actual: fmt.Sprintf("%dx%d", ds.Width(), ds.Height())}
	}
	if ds.BandCount() != len(info.Bands) {
		switch ds.Image().Photometric() {
		case PhotometricYCbCr, PhotometricPalette, PhotometricCIELab, PhotometricICCLab, PhotometricITULab:
			return resUnsupported, gdalDiff{actual: "band count differs (colour model expansion)"}
		}
		return resMismatch, gdalDiff{field: "bands", expected: strconv.Itoa(len(info.Bands)), actual: strconv.Itoa(ds.BandCount())}
	}
	if int64(ds.Width())*int64(ds.Height())*int64(ds.BandCount()) > 60_000_000 {
		return resSkip, gdalDiff{actual: "too_large"}
	}
	rctx, rcancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer rcancel()
	r, err := ds.ReadWindow(rctx, Window{Width: ds.Width(), Height: ds.Height()}, FromOverview(0))
	if err != nil {
		if errors.Is(err, ErrUnsupported) {
			return resUnsupported, gdalDiff{actual: err.Error()}
		}
		return resMismatch, gdalDiff{field: "read", expected: "readable (GDAL reads it)", actual: err.Error()}
	}
	lossyJPEG := ds.Image().Compression() == CompressionJPEG || ds.Image().Compression() == CompressionOJPEG
	for b, band := range info.Bands {
		var got int
		if r.DataType.IsComplex() {
			vals := make([]float64, 0, 2*r.Width*r.Height)
			for y := 0; y < r.Height; y++ {
				for x := 0; x < r.Width; x++ {
					c := r.ComplexAt(x, y, b)
					vals = append(vals, real(c), imag(c))
				}
			}
			got = gdalChecksum(vals, r.DataType.IsFloat())
		} else {
			got = gdalChecksum(r.Float64s(b), r.DataType.IsFloat())
		}
		if got != band.Checksum {
			if lossyJPEG {
				return resLossy, gdalDiff{}
			}
			return resMismatch, gdalDiff{field: fmt.Sprintf("checksum band %d", b+1), expected: strconv.Itoa(band.Checksum), actual: strconv.Itoa(got)}
		}
	}
	return resMatch, gdalDiff{}
}

// TestExternalCorpusRequired runs TestExternalCorpus and TestExtendedCorpus
// in a subprocess without gdalinfo on PATH and without an extended corpus.
// With GEOTIFF_REQUIRE_EXTERNAL=1, as in the scheduled workflow
// differential.yml, both must fail; a missing reference tool or missing
// data is never a pass. Without it they are skipped.
func TestExternalCorpusRequired(t *testing.T) {
	for _, c := range []struct {
		name, test string
		env        []string
		fail       bool
		want       string
	}{
		{"external required", "TestExternalCorpus", []string{"GEOTIFF_REQUIRE_EXTERNAL=1"}, true, "gdalinfo not installed"},
		{"external optional", "TestExternalCorpus", nil, false, "--- SKIP: TestExternalCorpus"},
		{"extended required", "TestExtendedCorpus", []string{"GEOTIFF_REQUIRE_EXTERNAL=1"}, true, "GEOTIFF_EXTENDED_DIR is not set"},
		{"extended optional", "TestExtendedCorpus", nil, false, "--- SKIP: TestExtendedCorpus"},
		{"extended corpus without manifest", "TestExtendedCorpus", []string{"GEOTIFF_EXTENDED_DIR=" + t.TempDir()}, true, "manifest.json"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^"+c.test+"$", "-test.v", "-test.count=1")
			cmd.Env = []string{"PATH="}
			for _, kv := range os.Environ() {
				if !strings.HasPrefix(kv, "PATH=") && !strings.HasPrefix(kv, "GEOTIFF_") {
					cmd.Env = append(cmd.Env, kv)
				}
			}
			cmd.Env = append(cmd.Env, c.env...)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			switch {
			case c.fail && !errors.As(err, &exit):
				t.Fatalf("%s passed, want a failure: %v\n%s", c.test, err, out)
			case !c.fail && err != nil:
				t.Fatalf("%s failed, want a skip: %v\n%s", c.test, err, out)
			}
			if !strings.Contains(string(out), c.want) {
				t.Errorf("output lacks %q:\n%s", c.want, out)
			}
			if c.fail && !strings.Contains(string(out), infrastructureMarker) {
				t.Errorf("the failure is not marked as infrastructure:\n%s", out)
			}
		})
	}
}

// TestDiffOutcomes checks the comparison with testdata/external.expected:
// another bucket, a missing file and an extra file are differences, a
// deviating file is not.
func TestDiffOutcomes(t *testing.T) {
	want := map[string]string{"a.tif": "identical", "b.tif": "skip:too_large", "c.tif": "lossy", "d.tif": "identical"}
	got := map[string]string{"a.tif": "identical", "b.tif": "skip:timeout", "e.tif": "unsupported"}
	diff := diffOutcomes(want, got, map[string]bool{"d.tif": true})
	wantDiff := [][3]string{{"b.tif", "skip:too_large", "skip:timeout"}, {"c.tif", "lossy", "(absent)"}, {"e.tif", "(absent)", "unsupported"}}
	if !slices.Equal(diff, wantDiff) {
		t.Errorf("diff %q, want %q", diff, wantDiff)
	}
	if diff := diffOutcomes(want, map[string]string{"a.tif": "identical", "b.tif": "skip:too_large", "c.tif": "lossy", "d.tif": "identical"}, nil); len(diff) != 0 {
		t.Errorf("equal outcomes differ: %q", diff)
	}
}
