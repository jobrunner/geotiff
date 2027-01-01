package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// diffConfig is a differential.txt for the tree of newDiffTree.
const diffConfig = `# tolerances
tolerance crs projected_m 0.001 # a millimetre
tolerance crs geographic_deg 1e-9 # about 0.1 mm
tolerance crs roundtrip_deg 2e-7 # about 2 cm
tolerance jpeg max_sample_delta 2 # libjpeg rounding
unreferenced lerc/testdata/esri/e.lerc2 sha256:f7ef98df7efc6b877b35312d8c15fc9a717d65c923da751397effd1725004da0 # Esri sample
`

const diffVersions = `{"gdal": "3.13.2", "proj": "9.8.1", "python": "3.14.4", "pylerc": "4.3.1", "libtiff": "4.7.0", "malloc_perturb": "165"}`

const diffEnv = `# reference environment
image ghcr.io/osgeo/gdal:ubuntu-small-3.13.2@sha256:49b1b7a9779340ad66e7f87ea78ea632e923867df24e68c6d17f0079220e16b3
gdal 3.13.2
proj 9.8.1
python 3.14.4
pylerc 4.3.1
libtiff 4.7.0
libtiff-tools 4.7.0-3ubuntu4
`

const diffCSV = "epsg,lon,lat,x,y,ilon,ilat\n" +
	"4326,1.000000,2.000000,1.0000000000,2.0000000000,1.00000000000,2.00000000000\n" +
	"32632,9.000000,48.000000,500000.0000000000,5316000.0000000000,9.00000000000,48.00000000000\n"

// diffCorpus holds the files that scripts/regen.sh would write, as paths
// relative to OUTDIR.
var diffCorpus = map[string]string{
	"testdata/gdal/manifest.json": `{"gdal": "3.13.2", "cases": [{"file": "a.tif", "sha256": "aa", "probe": {"lon": 9.0}}]}`,
	"testdata/gdal/a.tif":         "tiff a",
	"crs/testdata/reference.csv":  diffCSV,
	"lerc/testdata/gen/cases.json": `[{"file": "v.lerc2", "maxZError": 0.5,
 "ref": {"bands": [{"dataSha256": "d1"}]}}]`,
	"lerc/testdata/gen/v.lerc2":              "lerc v",
	"lerc/testdata/esri/expected.json":       `[{"file": "e.lerc2", "ref": {"bands": []}}]`,
	"internal/ccitt/testdata/manifest.json":  `[{"file": "f.tif", "sha256": "ff"}]`,
	"internal/ccitt/testdata/f.tif":          "ccitt f",
	"internal/ccitt/testdata/ximage/x.png":   "png",
	"internal/ccitt/testdata/ximage/y.ccitt": "ccitt y",
}

// diffTree is a repository (want) and a regeneration output (got) with
// the configuration files next to them.
type diffTree struct {
	want, got, config, versions, env, report string
}

func newDiffTree(t *testing.T) diffTree {
	t.Helper()
	dir := t.TempDir()
	tr := diffTree{
		want: filepath.Join(dir, "repo"), got: filepath.Join(dir, "regen"),
		config: filepath.Join(dir, "differential.txt"), versions: filepath.Join(dir, "regen", "versions.json"),
		env: filepath.Join(dir, "reference-env.txt"), report: filepath.Join(dir, "report.json"),
	}
	for p, c := range diffCorpus {
		writeTree(t, tr.want, p, c)
		writeTree(t, tr.got, p, c)
	}
	// Committed files that no generator writes.
	writeTree(t, tr.want, "lerc/testdata/esri/e.lerc2", "esri e")
	writeTree(t, tr.want, "codec/lzw.go", "package codec\n")
	writeTree(t, tr.want, ".git/testdata/x", "not a fixture")
	// Generator sources and documentation are not fixtures.
	for _, rel := range []string{"crs/testdata/gen.sh", "testdata/gen.py", "testdata/fetch.sh", "lerc/testdata/README.md", "testdata/requirements.txt"} {
		writeTree(t, tr.want, rel, "source")
	}
	// Nested modules are out of scope.
	writeTree(t, tr.want, "tools/qa/go.mod", "module qa\n")
	writeTree(t, tr.want, "tools/qa/testdata/report.json", "{}")
	writeTree(t, tr.want, "tools/qa/testdata/select/go.mod", "module select\n")
	writeFiles(t, dir, "differential.txt", diffConfig, "reference-env.txt", diffEnv)
	writeTree(t, tr.got, "versions.json", diffVersions)
	return tr
}

func writeTree(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (tr diffTree) args(extra ...string) []string {
	return append([]string{"-want", tr.want, "-got", tr.got, "-config", tr.config, "-versions", tr.versions,
		"-expect-env", tr.env, "-report", tr.report, "-commit", testSHA}, extra...)
}

// evaluate runs EvaluateDifferential on the tree.
func (tr diffTree) evaluate(t *testing.T) DiffResult {
	t.Helper()
	cfg, err := readDifferentialConfig(tr.config)
	if err != nil {
		t.Fatal(err)
	}
	versions, err := readVersions(tr.versions)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := readReferenceEnv(tr.env)
	if err != nil {
		t.Fatal(err)
	}
	res, err := EvaluateDifferential(tr.want, tr.got, cfg, versions, expected)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// exitOf maps the error of a command to its exit status.
func exitOf(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errGate):
		return 1
	default:
		return 2
	}
}

func TestDifferential(t *testing.T) {
	const gdalManifest = "testdata/gdal/manifest.json"
	tests := []struct {
		name   string
		mutate func(t *testing.T, tr diffTree)
		want   []DiffMismatch
		exit   int
	}{
		{name: "identical", exit: 0},
		{name: "manifest_pixel_hash_differs", exit: 1,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, gdalManifest, `{"gdal": "3.13.2", "cases": [{"file": "a.tif", "sha256": "bb", "probe": {"lon": 9.0}}]}`)
			},
			want: []DiffMismatch{{Domain: "tiff", File: gdalManifest, Case: "a.tif", Metric: "sha256", Expected: `"aa"`, Actual: `"bb"`}}},
		{name: "manifest_number_formatting", exit: 0,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, gdalManifest, `{"gdal": "3.13.2", "cases": [{"file": "a.tif", "sha256": "aa", "probe": {"lon": 9}}]}`)
			}},
		{name: "manifest_big_integer", exit: 1,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.want, gdalManifest, `{"gdal": "3.13.2", "cases": [{"file": "a.tif", "sha256": "aa", "probe": {"lon": 9.0}, "nodata": 18446744073709551888}]}`)
				writeTree(t, tr.got, gdalManifest, `{"gdal": "3.13.2", "cases": [{"file": "a.tif", "sha256": "aa", "probe": {"lon": 9.0}, "nodata": 18446744073709551889}]}`)
			},
			want: []DiffMismatch{{Domain: "tiff", File: gdalManifest, Case: "a.tif", Metric: "nodata", Expected: "18446744073709551888", Actual: "18446744073709551889"}}},
		{name: "manifest_big_integer_equal", exit: 0,
			mutate: func(t *testing.T, tr diffTree) {
				for _, root := range []string{tr.want, tr.got} {
					writeTree(t, root, gdalManifest, `{"gdal": "3.13.2", "cases": [{"file": "a.tif", "sha256": "aa", "probe": {"lon": 9.0}, "nodata": 18446744073709551615}]}`)
				}
			}},
		{name: "manifest_header_differs", exit: 1,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, gdalManifest, `{"gdal": "3.13.3", "cases": [{"file": "a.tif", "sha256": "aa", "probe": {"lon": 9.0}}]}`)
			},
			want: []DiffMismatch{{Domain: "tiff", File: gdalManifest, Metric: "gdal", Expected: `"3.13.2"`, Actual: `"3.13.3"`}}},
		{name: "case_not_committed", exit: 1,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, gdalManifest, `{"gdal": "3.13.2", "cases": [{"file": "a.tif", "sha256": "aa", "probe": {"lon": 9.0}}, {"file": "b.tif", "sha256": "bb"}]}`)
			},
			want: []DiffMismatch{{Domain: "tiff", File: gdalManifest, Case: "b.tif", Metric: "case", Expected: absent, Actual: "present"}}},
		{name: "case_not_regenerated", exit: 1,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, gdalManifest, `{"gdal": "3.13.2", "cases": []}`)
			},
			want: []DiffMismatch{{Domain: "tiff", File: gdalManifest, Case: "a.tif", Metric: "case", Expected: "present", Actual: absent}}},
		{name: "fixture_content_differs", exit: 1,
			mutate: func(t *testing.T, tr diffTree) { writeTree(t, tr.got, "testdata/gdal/a.tif", "tiff A") },
			want: []DiffMismatch{{Domain: "tiff", File: "testdata/gdal/a.tif", Metric: "sha256",
				Expected: sha256Hex([]byte("tiff a")), Actual: sha256Hex([]byte("tiff A"))}}},
		{name: "fixture_not_committed", exit: 1,
			mutate: func(t *testing.T, tr diffTree) { writeTree(t, tr.got, "internal/ccitt/testdata/ximage/z.png", "z") },
			want:   []DiffMismatch{{Domain: "ccitt", File: "internal/ccitt/testdata/ximage/z.png", Metric: "file", Expected: absent, Actual: "present"}}},
		{name: "crs_within_tolerance", exit: 0,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, "crs/testdata/reference.csv", strings.Replace(diffCSV, "500000.0000000000", "500000.0009000000", 1))
			}},
		{name: "crs_beyond_tolerance", exit: 1,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, "crs/testdata/reference.csv", strings.Replace(diffCSV, "500000.0000000000", "500000.0011000000", 1))
			},
			want: []DiffMismatch{{Domain: "crs", File: "crs/testdata/reference.csv", Case: "32632,9.000000,48.000000", Metric: "projected_m"}}},
		{name: "crs_geographic_beyond_tolerance", exit: 1,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, "crs/testdata/reference.csv", strings.Replace(diffCSV, "2.0000000000,", "2.0000000200,", 1))
			},
			want: []DiffMismatch{{Domain: "crs", File: "crs/testdata/reference.csv", Case: "4326,1.000000,2.000000", Metric: "geographic_deg"}}},
		{name: "crs_geographic_wraps", exit: 0,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, "crs/testdata/reference.csv", strings.Replace(diffCSV, ",1.0000000000,", ",-359.0000000000,", 1))
			}},
		// The inverse columns are PROJ's inverse, compared with
		// geographic_deg, not with the wider roundtrip_deg.
		{name: "crs_inverse_beyond_tolerance", exit: 1,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, "crs/testdata/reference.csv", strings.Replace(diffCSV, ",9.00000000000,", ",9.00000001000,", 1))
			},
			want: []DiffMismatch{{Domain: "crs", File: "crs/testdata/reference.csv", Case: "32632,9.000000,48.000000", Metric: "geographic_deg"}}},
		{name: "crs_inverse_within_tolerance", exit: 0,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, "crs/testdata/reference.csv", strings.Replace(diffCSV, ",9.00000000000,", ",9.00000000010,", 1))
			}},
		{name: "crs_inverse_lat_beyond_tolerance", exit: 1,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, "crs/testdata/reference.csv", strings.Replace(diffCSV, "48.00000000000", "48.00000001000", 1))
			},
			want: []DiffMismatch{{Domain: "crs", File: "crs/testdata/reference.csv", Case: "32632,9.000000,48.000000", Metric: "geographic_deg"}}},
		{name: "crs_without_roundtrip_tolerance", exit: 0,
			mutate: func(t *testing.T, tr diffTree) {
				writeFiles(t, filepath.Dir(tr.config), filepath.Base(tr.config), strings.Replace(diffConfig, "tolerance crs roundtrip_deg 2e-7 # about 2 cm\n", "", 1))
			}},
		{name: "crs_row_not_regenerated", exit: 1,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, "crs/testdata/reference.csv", strings.SplitAfterN(diffCSV, "\n", 3)[0]+strings.SplitAfterN(diffCSV, "\n", 3)[1])
			},
			want: []DiffMismatch{{Domain: "crs", File: "crs/testdata/reference.csv", Case: "32632,9.000000,48.000000", Metric: "case", Expected: "present", Actual: absent}}},
		{name: "crs_not_finite", exit: 1,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, "crs/testdata/reference.csv", strings.Replace(diffCSV, "500000.0000000000", "inf", 1))
			},
			want: []DiffMismatch{{Domain: "crs", File: "crs/testdata/reference.csv", Case: "32632,9.000000,48.000000", Metric: "projected_m"}}},
		{name: "lerc_cases_differ", exit: 1,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, "lerc/testdata/gen/cases.json", `[{"file": "v.lerc2", "maxZError": 0.5, "ref": {"bands": [{"dataSha256": "d2"}]}}]`)
			},
			want: []DiffMismatch{{Domain: "lerc", File: "lerc/testdata/gen/cases.json", Case: "v.lerc2", Metric: "ref.bands[0].dataSha256", Expected: `"d1"`, Actual: `"d2"`}}},
		{name: "lerc_band_added", exit: 1,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, "lerc/testdata/esri/expected.json", `[{"file": "e.lerc2", "ref": {"bands": [1]}}]`)
			},
			want: []DiffMismatch{{Domain: "lerc", File: "lerc/testdata/esri/expected.json", Case: "e.lerc2", Metric: "ref.bands[0]", Expected: absent, Actual: "1"}}},
		{name: "ccitt_manifest_differs", exit: 1,
			mutate: func(t *testing.T, tr diffTree) {
				writeTree(t, tr.got, "internal/ccitt/testdata/manifest.json", `[{"file": "f.tif", "sha256": "fe"}]`)
			},
			want: []DiffMismatch{{Domain: "ccitt", File: "internal/ccitt/testdata/manifest.json", Case: "f.tif", Metric: "sha256", Expected: `"ff"`, Actual: `"fe"`}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr := newDiffTree(t)
			if tc.mutate != nil {
				tc.mutate(t, tr)
			}
			res := tr.evaluate(t)
			if len(res.Unreferenced) != 0 || len(res.Infrastructure) != 0 {
				t.Errorf("unreferenced %q, infrastructure %q", res.Unreferenced, res.Infrastructure)
			}
			if len(res.Mismatches) != len(tc.want) {
				t.Fatalf("mismatches %+v, want %+v", res.Mismatches, tc.want)
			}
			for i, w := range tc.want {
				g := res.Mismatches[i]
				if w.Expected == "" && w.Actual == "" {
					g.Expected, g.Actual = "", ""
				}
				if g != w {
					t.Errorf("mismatch %d: %+v, want %+v", i, res.Mismatches[i], w)
				}
			}
			err := runDifferential(tr.args())
			if got := exitOf(err); got != tc.exit {
				t.Fatalf("exit %d (%v), want %d", got, err, tc.exit)
			}
			status := statusPassed
			if tc.exit == 1 {
				status = statusFailed
			}
			r := wantReport(t, tr.report, "differential", status, categoryCode)
			if len(r.Items) != len(tc.want) {
				t.Errorf("items %+v", r.Items)
			}
			for _, it := range r.Items {
				if !slices.Contains([]string{"reference_mismatch", "not_committed", "not_regenerated"}, it.Reason) || it.File == "" {
					t.Errorf("item %+v", it)
				}
			}
			if !slices.Contains(r.Artifacts, "versions.json") {
				t.Errorf("artifacts %q", r.Artifacts)
			}
		})
	}
}

// TestDifferentialReportItem checks how a mismatch appears in the report.
func TestDifferentialReportItem(t *testing.T) {
	tr := newDiffTree(t)
	writeTree(t, tr.got, "lerc/testdata/gen/cases.json", `[{"file": "v.lerc2", "maxZError": 0.5, "ref": {"bands": [{"dataSha256": "d2"}]}}]`)
	writeTree(t, tr.got, "testdata/gdal/manifest.json", `{"gdal": "3.13.2", "cases": []}`)
	if err := runDifferential(tr.args()); !errors.Is(err, errGate) {
		t.Fatalf("error %v", err)
	}
	r := wantReport(t, tr.report, "differential", statusFailed, categoryCode)
	want := []Item{
		{File: "lerc/testdata/gen/cases.json", Name: "lerc v.lerc2 ref.bands[0].dataSha256", Reason: "reference_mismatch", Expected: `"d1"`, Actual: `"d2"`},
		{File: "testdata/gdal/manifest.json", Name: "tiff a.tif case", Reason: "not_regenerated", Expected: "present", Actual: absent},
	}
	if !slices.Equal(r.Items, want) {
		t.Errorf("items %+v\nwant %+v", r.Items, want)
	}
	if !r.Complete || r.Reproduce == "" {
		t.Errorf("complete %t, reproduce %q", r.Complete, r.Reproduce)
	}
}

// TestFixturesUnreferenced checks that a committed fixture that no
// generator writes fails the gate unless an unreferenced line names it.
func TestFixturesUnreferenced(t *testing.T) {
	const fuzz = "go test fuzz v1\nint(1)\n"
	for _, tc := range []struct{ rel, content string }{
		{"codec/testdata/extra.bin", "extra"},
		{"testdata/extra.tif", "extra"},
		{"examples/pointserver/testdata/legend.json", "extra"},
		{"lerc/testdata/gen.json", "extra"},
		// Dot directories count below the top of the repository.
		{"codec/testdata/.hidden/x.tif", "extra"},
		{"codec/.cache/testdata/x.tif", "extra"},
		{"testdata/.git/x.tif", "extra"},
		{".x/testdata/x.tif", "extra"},
		{".github/testdata/x.tif", "extra"},
		{".regen/testdata/gdal/x.tif", "extra"},
		{"codec/.git/testdata/x.tif", "extra"},
		// A go.mod outside excludedModules does not change the scope.
		{"examples/other/testdata/x.bin", "extra"},
		// Generator sources are exact paths, not base names.
		{"codec/testdata/gen.py", "extra"},
		{"codec/testdata/README.md", "extra"},
		{"lerc/testdata/gdal/requirements.txt", "extra"},
		// A fuzz corpus entry needs the header and its own testdata level.
		{"codec/testdata/fuzz/FuzzLZW/abc", "extra"},
		{"codec/testdata/fuzz/FuzzLZW/empty", ""},
		{"codec/testdata/x/testdata/fuzz/FuzzLZW/abc", fuzz},
		{"codec/testdata/fuzz/abc", fuzz},
	} {
		t.Run(tc.rel, func(t *testing.T) {
			tr := newDiffTree(t)
			if strings.HasPrefix(tc.rel, "examples/other/") {
				writeTree(t, tr.want, "examples/other/go.mod", "module other\n")
			}
			writeTree(t, tr.want, tc.rel, tc.content)
			res := tr.evaluate(t)
			if !slices.Equal(res.Unreferenced, []string{tc.rel}) || len(res.Mismatches) != 0 || len(res.Infrastructure) != 0 {
				t.Fatalf("result %+v", res)
			}
			if err := runDifferential(tr.args()); !errors.Is(err, errGate) {
				t.Fatalf("error %v, want the gate to fail", err)
			}
			sum := sha256Hex([]byte(tc.content))
			r := wantReport(t, tr.report, "differential", statusFailed, categoryPolicy)
			if len(r.Items) != 1 || r.Items[0].Reason != "unreferenced_fixture" || r.Items[0].File != tc.rel ||
				!strings.HasSuffix(r.Items[0].Actual, "sha256:"+sum) {
				t.Errorf("items %+v", r.Items)
			}

			cfg, err := os.ReadFile(tr.config)
			if err != nil {
				t.Fatal(err)
			}
			writeFiles(t, filepath.Dir(tr.config), filepath.Base(tr.config), string(cfg)+"unreferenced "+tc.rel+" sha256:"+sum+" # copied from elsewhere\n")
			if err := runDifferential(tr.args()); err != nil {
				t.Fatalf("listed: error %v", err)
			}
			wantReport(t, tr.report, "differential", statusPassed, categoryCode)
		})
	}

	// Out of scope: the excluded module, fuzz corpus entries and generator
	// sources.
	tr := newDiffTree(t)
	writeTree(t, tr.want, "tools/qa/testdata/new.bin", "x")
	writeTree(t, tr.want, "tools/qa/testdata/select/testdata/y", "y")
	writeTree(t, tr.want, "codec/testdata/fuzz/FuzzLZW/abc", fuzz)
	writeTree(t, tr.want, "testdata/fuzz/FuzzOpen/abc", fuzz)
	writeTree(t, tr.want, "internal/ccitt/testdata/gen.py", "x")
	if err := os.Remove(filepath.Join(tr.want, "tools", "qa", "go.mod")); err != nil {
		t.Fatal(err)
	}
	if res := tr.evaluate(t); len(res.Unreferenced) != 0 || len(res.Mismatches) != 0 {
		t.Errorf("out of scope: %+v", res)
	}

	// A file in a directory of the regeneration that it did not write is
	// not_regenerated, and outranks an unreferenced fixture in the category.
	tr = newDiffTree(t)
	writeTree(t, tr.want, "testdata/gdal/extra.tif", "extra")
	writeTree(t, tr.want, "lerc/testdata/esri/extra.lerc2", "extra")
	writeTree(t, tr.want, "codec/testdata/extra.bin", "extra")
	res := tr.evaluate(t)
	want := []DiffMismatch{
		{Domain: "lerc", File: "lerc/testdata/esri/extra.lerc2", Metric: "file", Expected: "present", Actual: absent},
		{Domain: "tiff", File: "testdata/gdal/extra.tif", Metric: "file", Expected: "present", Actual: absent},
	}
	if !slices.Equal(res.Mismatches, want) || !slices.Equal(res.Unreferenced, []string{"codec/testdata/extra.bin"}) {
		t.Errorf("result %+v", res)
	}
	if err := runDifferential(tr.args()); !errors.Is(err, errGate) {
		t.Fatalf("error %v", err)
	}
	r := wantReport(t, tr.report, "differential", statusFailed, categoryCode)
	if !slices.Equal(reasons(r), []string{"not_regenerated", "not_regenerated", "unreferenced_fixture"}) {
		t.Errorf("reasons %q", reasons(r))
	}
}

// TestDifferentialGotInsideWant checks that a regeneration output inside
// the checkout is not scanned as a fixture source, and that it cannot be
// the checkout itself.
func TestDifferentialGotInsideWant(t *testing.T) {
	tr := newDiffTree(t)
	inside := filepath.Join(tr.want, ".regen")
	if err := os.Rename(tr.got, inside); err != nil {
		t.Fatal(err)
	}
	tr.got, tr.versions = inside, filepath.Join(inside, "versions.json")
	if err := runDifferential(tr.args()); err != nil {
		t.Fatalf("error %v", err)
	}
	// With an unclean path to the same directory.
	tr.got = filepath.Join(tr.want, "codec", "..", ".regen") + string(filepath.Separator)
	if err := runDifferential(tr.args()); err != nil {
		t.Fatalf("unclean path: error %v", err)
	}
	tr.got = tr.want
	if err := runDifferential(tr.args()); exitOf(err) != 2 {
		t.Errorf("got is want: error %v", err)
	}
}

// TestDifferentialNotRegular checks that an entry that is not a regular
// file, in either tree, is an error and is never followed.
func TestDifferentialNotRegular(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, tr diffTree) string{
		"want file link": func(t *testing.T, tr diffTree) string {
			return filepath.Join(tr.want, "codec", "testdata", "link.bin")
		},
		"want testdata link": func(t *testing.T, tr diffTree) string {
			return filepath.Join(tr.want, "codec", "testdata")
		},
		"want generated link": func(t *testing.T, tr diffTree) string {
			p := filepath.Join(tr.want, "testdata", "gdal", "a.tif")
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			return p
		},
		"got file link": func(t *testing.T, tr diffTree) string {
			p := filepath.Join(tr.got, "testdata", "gdal", "a.tif")
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			return p
		},
		"got extra link": func(t *testing.T, tr diffTree) string {
			return filepath.Join(tr.got, "other")
		},
	} {
		t.Run(name, func(t *testing.T) {
			tr := newDiffTree(t)
			link := setup(t, tr)
			if err := os.MkdirAll(filepath.Dir(link), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(tr.want, "crs", "testdata", "reference.csv"), link); err != nil {
				t.Fatal(err)
			}
			err := runDifferential(tr.args())
			if exitOf(err) != 2 || !strings.Contains(err.Error(), "not a regular file") {
				t.Fatalf("error %v, want exit status 2 for a link", err)
			}
			r := wantReport(t, tr.report, "differential", statusError, categoryInfrastructure)
			rel, _ := filepath.Rel(tr.want, link)
			if strings.HasPrefix(link, tr.got) {
				rel, _ = filepath.Rel(tr.got, link)
			}
			if !strings.Contains(r.Items[0].Actual, filepath.ToSlash(rel)) {
				t.Errorf("report %+v does not name %s", r.Items, rel)
			}
		})
	}
	// A link outside testdata, such as a tool in the checkout, is ignored.
	tr := newDiffTree(t)
	if err := os.Symlink("lzw.go", filepath.Join(tr.want, "codec", "alias.go")); err != nil {
		t.Fatal(err)
	}
	if err := runDifferential(tr.args()); err != nil {
		t.Errorf("link outside testdata: error %v", err)
	}
}

// TestDifferentialUnreferencedHash checks that an unreferenced line pins
// the content of its fixture and that a line without a fixture is stale.
func TestDifferentialUnreferencedHash(t *testing.T) {
	tr := newDiffTree(t)
	writeTree(t, tr.want, "lerc/testdata/esri/e.lerc2", "esri E")
	res := tr.evaluate(t)
	want := []DiffMismatch{{Domain: "lerc", File: "lerc/testdata/esri/e.lerc2", Metric: "sha256", Expected: sha256Hex([]byte("esri e")), Actual: sha256Hex([]byte("esri E"))}}
	if !slices.Equal(res.Mismatches, want) || len(res.Unreferenced) != 0 || len(res.Stale) != 0 {
		t.Fatalf("result %+v", res)
	}
	if err := runDifferential(tr.args()); !errors.Is(err, errGate) {
		t.Fatalf("error %v", err)
	}
	if r := wantReport(t, tr.report, "differential", statusFailed, categoryCode); !slices.Equal(reasons(r), []string{"reference_mismatch"}) {
		t.Errorf("reasons %q", reasons(r))
	}

	// A line whose fixture was deleted, and one for a regenerated file.
	tr = newDiffTree(t)
	cfg, err := os.ReadFile(tr.config)
	if err != nil {
		t.Fatal(err)
	}
	sum := " sha256:" + strings.Repeat("0", 64) + " # gone\n"
	writeFiles(t, filepath.Dir(tr.config), filepath.Base(tr.config), string(cfg)+"unreferenced testdata/gone.tif"+sum+"unreferenced testdata/gdal/a.tif"+sum)
	if res := tr.evaluate(t); !slices.Equal(res.Stale, []string{"testdata/gdal/a.tif", "testdata/gone.tif"}) || len(res.Mismatches) != 0 {
		t.Fatalf("result %+v", res)
	}
	if err := runDifferential(tr.args()); err != nil {
		t.Fatalf("stale lines: error %v, want a pass", err)
	}
	if r := wantReport(t, tr.report, "differential", statusPassed, categoryCode); !slices.Equal(reasons(r), []string{"stale_unreferenced", "stale_unreferenced"}) {
		t.Errorf("reasons %q", reasons(r))
	}
}

// TestDifferentialNestedModules checks that only the fixed module roots
// are out of scope: tools/qa without its go.mod, but not another module.
func TestDifferentialNestedModules(t *testing.T) {
	tr := newDiffTree(t)
	writeTree(t, tr.want, "examples/other/go.mod", "module other\n")
	writeTree(t, tr.want, "examples/other/testdata/x.bin", "x")
	if err := os.Remove(filepath.Join(tr.want, "tools", "qa", "go.mod")); err != nil {
		t.Fatal(err)
	}
	if res := tr.evaluate(t); !slices.Equal(res.Unreferenced, []string{"examples/other/testdata/x.bin"}) {
		t.Errorf("unreferenced %q", res.Unreferenced)
	}
}

// TestDifferentialFuzzCorpus checks that a committed fuzz reproducer is
// not reported as unreferenced, while a file directly in testdata/fuzz is.
func TestDifferentialFuzzCorpus(t *testing.T) {
	tr := newDiffTree(t)
	writeTree(t, tr.want, "codec/testdata/fuzz/FuzzLZW/582528ddfad69eb5", "go test fuzz v1\n[]byte(\"x\")\n")
	writeTree(t, tr.want, "testdata/fuzz/FuzzOpen/abc", "go test fuzz v1\n")
	writeTree(t, tr.want, "codec/testdata/fuzz/stray.bin", "x")
	writeTree(t, tr.want, "codec/testdata/fuzz/FuzzLZW/noheader", "go test fuzz v2\n")
	res := tr.evaluate(t)
	if !slices.Equal(res.Unreferenced, []string{"codec/testdata/fuzz/FuzzLZW/noheader", "codec/testdata/fuzz/stray.bin"}) || len(res.Mismatches) != 0 {
		t.Errorf("result %+v", res)
	}
}

// TestIsFixture checks the scope of the fixture rule.
func TestIsFixture(t *testing.T) {
	for rel, want := range map[string]bool{
		"testdata/gdal/a.tif": true, "testdata/manifest.json": true, "codec/testdata/fuzz/FuzzLZW/abc": true,
		"internal/ccitt/testdata/gen.py": false, "internal/ccitt/testdata/gen.sh": false, "internal/ccitt/testdata/README.md": false,
		"crs/testdata/README.md": false, "lerc/testdata/gen.py": false,
		"codec/testdata/gen.py": true, "testdata/gdal/README.md": true, "lerc/testdata/gen/gen.py": true,
		"testdata/gen.py": false, "crs/testdata/gen.sh": false, "testdata/fetch.sh": false,
		"lerc/testdata/README.md": false, "testdata/requirements.txt": false, "testdata/gen.json": true,
		"testdata/external.sha256": false, "testdata/external.expected": false, "testdata/external/gdal/a.tif": true,
		"codec/lzw.go": false, "testdata": false, "a/testdata.go": false,
	} {
		if got := isFixture(rel); got != want {
			t.Errorf("%s: %t, want %t", rel, got, want)
		}
	}
	for rel, want := range map[string]bool{
		"codec/testdata/fuzz/FuzzLZW/abc": true, "testdata/fuzz/FuzzOpen/abc": true, "lerc/testdata/fuzz/Fuzz_2/x": true,
		"testdata/fuzz/abc": false, "codec/testdata/fuzz/Other/abc": false, "codec/testdata/fuzz/FuzzLZW/sub/abc": false,
		"codec/testdata/fuzz/Fuzz-x/abc": false, "a/testdata/b/testdata/fuzz/FuzzA/x": false, "testdata/testdata/fuzz/FuzzA/x": false,
		"fuzz/FuzzA/x": false,
	} {
		if got := isFuzzCorpusPath(rel); got != want {
			t.Errorf("fuzz corpus %s: %t, want %t", rel, got, want)
		}
	}
}

// TestGeneratorSourcesComplete checks generatorSources against the
// repository: every committed file inside testdata named like a generator
// source, a README or a checksum list is listed, and every listed path
// exists. The downloads of testdata/fetch.sh are not committed.
func TestGeneratorSourcesComplete(t *testing.T) {
	var found []string
	err := filepath.WalkDir("../..", func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(strings.TrimPrefix(p, "../../"))
		if d.IsDir() {
			if rel == "tools/qa" || rel == "testdata/external" || (strings.HasPrefix(d.Name(), ".") && p != "../..") {
				return filepath.SkipDir
			}
			return nil
		}
		base := d.Name()
		if isFixture(rel) || slices.Contains(generatorSources, rel) {
			if strings.HasSuffix(base, ".py") || strings.HasSuffix(base, ".sh") || strings.HasPrefix(base, "README") || base == "requirements.txt" ||
				strings.HasSuffix(base, ".sha256") || strings.HasSuffix(base, ".expected") {
				found = append(found, rel)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(found)
	if !slices.Equal(found, generatorSources) {
		t.Errorf("generator sources in the tree %q, listed %q", found, generatorSources)
	}
}

// TestDifferentialToolVersionMismatch checks that a wrong or missing tool
// of the reference environment is an infrastructure error, never a pass.
func TestDifferentialToolVersionMismatch(t *testing.T) {
	tr := newDiffTree(t)
	writeTree(t, tr.got, "versions.json", strings.Replace(diffVersions, "9.8.1", "9.7.0", 1))
	res := tr.evaluate(t)
	if !slices.Equal(res.Infrastructure, []string{"proj 9.7.0, want 9.8.1"}) || len(res.Mismatches) != 0 {
		t.Fatalf("result %+v", res)
	}
	err := runDifferential(tr.args())
	if exitOf(err) != 2 {
		t.Fatalf("error %v, want exit status 2", err)
	}
	r := wantReport(t, tr.report, "differential", statusError, categoryInfrastructure)
	if r.Complete || len(r.Items) != 1 || !strings.Contains(r.Items[0].Actual, "proj 9.7.0, want 9.8.1") {
		t.Errorf("report %+v", r)
	}

	// A tool missing from versions.json.
	tr = newDiffTree(t)
	writeTree(t, tr.got, "versions.json", `{"gdal": "3.13.2", "proj": "9.8.1", "python": "3.14.4", "pylerc": "4.3.1"}`)
	if res := tr.evaluate(t); !slices.Equal(res.Infrastructure, []string{"libtiff not recorded in versions.json, want 4.7.0"}) {
		t.Errorf("missing tool: %+v", res)
	}
	if err := runDifferential(tr.args()); exitOf(err) != 2 {
		t.Errorf("missing tool: error %v", err)
	}

	// No versions.json at all.
	tr = newDiffTree(t)
	if err := os.Remove(tr.versions); err != nil {
		t.Fatal(err)
	}
	if err := runDifferential(tr.args()); exitOf(err) != 2 {
		t.Errorf("no versions.json: error %v", err)
	}
	wantReport(t, tr.report, "differential", statusError, categoryInfrastructure)

	// A reference environment without an expected tool version.
	tr = newDiffTree(t)
	writeFiles(t, filepath.Dir(tr.env), filepath.Base(tr.env), strings.Replace(diffEnv, "pylerc 4.3.1\n", "", 1))
	if err := runDifferential(tr.args()); exitOf(err) != 2 {
		t.Errorf("incomplete reference environment: error %v", err)
	}

	for name, content := range map[string]string{
		"not an object": `["gdal"]`,
		"not a string":  `{"gdal": 3}`,
		"trailing":      `{"gdal": "3"} {}`,
	} {
		tr := newDiffTree(t)
		writeTree(t, tr.got, "versions.json", content)
		if err := runDifferential(tr.args()); exitOf(err) != 2 {
			t.Errorf("versions.json %s: error %v", name, err)
		}
	}
}

func TestDifferentialMissingGotCorpus(t *testing.T) {
	t.Run("missing_got_corpus", func(t *testing.T) {
		tr := newDiffTree(t)
		if err := os.Remove(filepath.Join(tr.got, "crs", "testdata", "reference.csv")); err != nil {
			t.Fatal(err)
		}
		if res := tr.evaluate(t); !slices.Equal(res.Infrastructure, []string{"crs/testdata/reference.csv not regenerated"}) || len(res.Mismatches) != 0 {
			t.Errorf("result %+v", res)
		}
		if err := runDifferential(tr.args()); exitOf(err) != 2 {
			t.Fatalf("error %v, want exit status 2", err)
		}
		wantReport(t, tr.report, "differential", statusError, categoryInfrastructure)
	})
	t.Run("missing_got_dir", func(t *testing.T) {
		tr := newDiffTree(t)
		versions := filepath.Join(filepath.Dir(tr.config), "versions.json")
		writeFiles(t, filepath.Dir(tr.config), "versions.json", diffVersions)
		if err := os.RemoveAll(tr.got); err != nil {
			t.Fatal(err)
		}
		tr.versions = versions
		if err := runDifferential(tr.args()); exitOf(err) != 2 {
			t.Fatalf("error %v, want exit status 2", err)
		}
	})
	t.Run("missing_want_dir", func(t *testing.T) {
		tr := newDiffTree(t)
		if err := os.RemoveAll(tr.want); err != nil {
			t.Fatal(err)
		}
		if err := runDifferential(tr.args()); exitOf(err) != 2 {
			t.Fatalf("error %v, want exit status 2", err)
		}
	})
}

// TestDifferentialInputErrors checks that malformed inputs are errors
// (exit status 2), not findings.
func TestDifferentialInputErrors(t *testing.T) {
	for name, mutate := range map[string]func(t *testing.T, tr diffTree){
		"manifest not json": func(t *testing.T, tr diffTree) {
			writeTree(t, tr.got, "testdata/gdal/manifest.json", "{")
		},
		"manifest without cases": func(t *testing.T, tr diffTree) {
			writeTree(t, tr.want, "testdata/gdal/manifest.json", `{"gdal": "3.13.2"}`)
		},
		"duplicate key": func(t *testing.T, tr diffTree) {
			writeTree(t, tr.want, "testdata/gdal/manifest.json", `{"gdal": "3.13.2", "gdal": "3.13.3", "cases": [{"file": "a.tif", "sha256": "aa", "probe": {"lon": 9.0}}]}`)
		},
		"duplicate nested key": func(t *testing.T, tr diffTree) {
			writeTree(t, tr.want, "lerc/testdata/gen/cases.json", `[{"file": "v.lerc2", "maxZError": 0.5, "ref": {"bands": [{"dataSha256": "d1", "dataSha256": "d1"}]}}]`)
		},
		"case without file": func(t *testing.T, tr diffTree) {
			writeTree(t, tr.got, "internal/ccitt/testdata/manifest.json", `[{"sha256": "ff"}]`)
		},
		"duplicate case": func(t *testing.T, tr diffTree) {
			writeTree(t, tr.got, "internal/ccitt/testdata/manifest.json", `[{"file": "f.tif"}, {"file": "f.tif"}]`)
		},
		"csv header": func(t *testing.T, tr diffTree) {
			writeTree(t, tr.got, "crs/testdata/reference.csv", "epsg,lon\n")
		},
		"csv duplicate row": func(t *testing.T, tr diffTree) {
			writeTree(t, tr.want, "crs/testdata/reference.csv", diffCSV+strings.SplitAfterN(diffCSV, "\n", 3)[1])
		},
		"csv bad epsg": func(t *testing.T, tr diffTree) {
			writeTree(t, tr.got, "crs/testdata/reference.csv", strings.Replace(diffCSV, "32632,", "x,", 1))
		},
		"missing tolerance": func(t *testing.T, tr diffTree) {
			writeFiles(t, filepath.Dir(tr.config), filepath.Base(tr.config), strings.Replace(diffConfig, "tolerance crs geographic_deg 1e-9 # about 0.1 mm\n", "", 1))
		},
		"bad config": func(t *testing.T, tr diffTree) {
			writeFiles(t, filepath.Dir(tr.config), filepath.Base(tr.config), "bogus 1 # x\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			tr := newDiffTree(t)
			mutate(t, tr)
			if err := runDifferential(tr.args()); exitOf(err) != 2 {
				t.Fatalf("error %v, want exit status 2", err)
			}
			wantReport(t, tr.report, "differential", statusError, categoryInfrastructure)
		})
	}
	tr := newDiffTree(t)
	for name, args := range map[string][]string{
		"no want":   {"-got", tr.got, "-config", tr.config, "-versions", tr.versions, "-expect-env", tr.env},
		"extra arg": append(tr.args(), "x"),
	} {
		if err := runDifferential(args); exitOf(err) != 2 {
			t.Errorf("%s: error %v", name, err)
		}
	}
}

func TestParseDifferentialConfig(t *testing.T) {
	cfg, err := parseDifferentialConfig("x", strings.NewReader(diffConfig))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Tolerances["crs projected_m"] != 0.001 || cfg.Tolerances["jpeg max_sample_delta"] != 2 || len(cfg.Tolerances) != 4 {
		t.Errorf("tolerances %v", cfg.Tolerances)
	}
	if len(cfg.Unreferenced) != 1 || cfg.Unreferenced["lerc/testdata/esri/e.lerc2"] != sha256Hex([]byte("esri e")) {
		t.Errorf("unreferenced %q", cfg.Unreferenced)
	}
	for _, bad := range []string{
		"bogus crs projected_m 1 # x\n",
		"tolerance crs projected_m 1\n",
		"tolerance crs projected_m 1 #   \n",
		"tolerance crs 1 # x\n",
		"tolerance crs projected_m 1 2 # x\n",
		"tolerance crs pixels 1 # x\n",
		"tolerance png max_sample_delta 1 # x\n",
		"tolerance crs projected_m -1 # x\n",
		"tolerance crs projected_m NaN # x\n",
		"tolerance crs projected_m +Inf # x\n",
		"tolerance crs projected_m x # x\n",
		"tolerance crs projected_m 1 # x\ntolerance crs projected_m 2 # y\n",
		"unreferenced # x\n",
		"unreferenced a # x\n",
		"unreferenced a Z Z # x\n",
		"unreferenced a sha256:00 # x\n",
		"unreferenced a sha256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA # x\n",
		"unreferenced a md5:0000000000000000000000000000000000000000000000000000000000000000 # x\n",
		"unreferenced lerc/testdata/esri/*.lerc2 Z # globs are rejected\n",
		"unreferenced testdata/** Z # x\n",
		"unreferenced testdata/[ab] Z # x\n",
		"unreferenced testdata/a? Z # x\n",
		"unreferenced /testdata/a Z # x\n",
		"unreferenced ./testdata/a Z # x\n",
		"unreferenced testdata//a Z # x\n",
		"unreferenced ../testdata/a Z # x\n",
		"unreferenced a Z # x\nunreferenced a Z # y\n",
		"unreferenced a Z\n",
	} {
		bad = strings.ReplaceAll(bad, " Z", " sha256:0000000000000000000000000000000000000000000000000000000000000000")
		if _, err := parseDifferentialConfig("x", strings.NewReader(bad)); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestParseReferenceEnv(t *testing.T) {
	env, err := parseReferenceEnv("x", strings.NewReader(diffEnv))
	if err != nil {
		t.Fatal(err)
	}
	if env["proj"] != "9.8.1" || env["libtiff-tools"] != "4.7.0-3ubuntu4" {
		t.Errorf("env %v", env)
	}
	for _, bad := range []string{"gdal\n", "gdal 1 2\n", "gdal 1\ngdal 2\n"} {
		if _, err := parseReferenceEnv("x", strings.NewReader(bad)); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

// TestRepoReferenceEnv checks that the reference environment of the
// repository names a version for every tool that the gate compares.
func TestRepoReferenceEnv(t *testing.T) {
	env, err := readReferenceEnv("../../.github/quality/reference-env.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range referenceTools {
		if env[tool] == "" {
			t.Errorf("reference-env.txt has no version of %s", tool)
		}
	}
}
