package geotiff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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

// skipUnlessRequired skips t, or fails it when the external data is
// required.
func skipUnlessRequired(t *testing.T, msg string) {
	t.Helper()
	if requireExternal() {
		t.Fatal(msg + " (GEOTIFF_REQUIRE_EXTERNAL=1)")
	}
	t.Skip(msg)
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
	b, err := json.Marshal(map[string]string{"file": file, "case": kase, "field": field, "expected": expected, "actual": actual})
	if err != nil {
		t.Fatal(err)
	}
	t.Errorf("%s%s", deviationMarker, b)
}

// TestExternalCorpus decodes every TIFF downloaded by testdata/fetch.sh (GDAL
// autotest data, libtiff test images, OSGeo GeoTIFF samples) and compares
// the per-band checksums with what the installed GDAL computes. It is
// skipped when the corpus or GDAL is missing, unless GEOTIFF_REQUIRE_EXTERNAL
// is 1: then it fails, and it also fails when a file of
// testdata/external.sha256 is missing or no file matches GDAL.
//
// Files GDAL cannot read are ignored. Files using features this package
// reports as ErrUnsupported are listed but do not fail the test, nor do
// checksum differences for lossy JPEG data (different IDCT implementations).
func TestExternalCorpus(t *testing.T) {
	if testing.Short() {
		skipUnlessRequired(t, "short mode")
	}
	if _, err := exec.LookPath("gdalinfo"); err != nil {
		skipUnlessRequired(t, "gdalinfo not installed")
	}
	var files []string
	filepath.WalkDir("testdata/external", func(p string, d os.DirEntry, err error) error {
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
		mu                                  sync.Mutex
		matched, unsupported, lossy, gdalNo int
		unsupportedList                     []string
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
			mu.Lock()
			defer mu.Unlock()
			switch res {
			case resMatch:
				matched++
			case resGDALFail:
				gdalNo++
			case resUnsupported:
				unsupported++
				unsupportedList = append(unsupportedList, filepath.Base(f)+": "+d.actual)
			case resLossy:
				lossy++
			default:
				deviation(t, filepath.ToSlash(f), filepath.Base(f), d.field, d.expected, d.actual)
			}
		}(f)
	}
	wg.Wait()
	sort.Strings(unsupportedList)
	for _, u := range unsupportedList {
		t.Logf("unsupported: %s", u)
	}
	t.Logf("%d files: %d identical to GDAL, %d lossy JPEG (not compared), %d unsupported, %d skipped (too large or unreadable by GDAL)",
		len(files), matched, lossy, unsupported, gdalNo)
	if requireExternal() && matched == 0 {
		t.Fatal("no file is identical to GDAL; GDAL or the corpus is unusable (GEOTIFF_REQUIRE_EXTERNAL=1)")
	}
}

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
			t.Errorf("%s is missing from testdata/external; run testdata/fetch.sh", rel)
		}
	}
	if n == 0 {
		t.Fatal("testdata/external.sha256 lists no files")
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
	resGDALFail
)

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
			return resGDALFail, gdalDiff{}
		}
	} else {
		return resGDALFail, gdalDiff{}
	}
	cmd := exec.CommandContext(ctx, "gdalinfo", "-json", "-checksum", "-nomd", path)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return resGDALFail, gdalDiff{}
	}
	if strings.Contains(stderr.String(), "ERROR") {
		// A deliberately damaged file that GDAL cannot read either. Decode
		// it anyway: it must fail or succeed cleanly, without hanging or
		// panicking.
		if ds, err := OpenFile(path, WithCache(NewCache(8<<20))); err == nil {
			ds.ReadWindow(ctx, Window{Width: ds.Width(), Height: ds.Height()}, FromOverview(0))
			ds.Close()
		}
		return resGDALFail, gdalDiff{}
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
		return resGDALFail, gdalDiff{}
	}
	ds, err := OpenFile(path, WithCache(NewCache(64<<20)))
	if err != nil {
		if errors.Is(err, ErrUnsupported) {
			return resUnsupported, gdalDiff{actual: err.Error()}
		}
		return resMismatch, gdalDiff{field: "open", expected: "readable (GDAL reads it)", actual: err.Error()}
	}
	defer ds.Close()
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
		return resGDALFail, gdalDiff{}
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
		})
	}
}
