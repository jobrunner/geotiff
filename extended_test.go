package geotiff

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// extendedManifest is the manifest.json that testdata/gen.py --extended
// writes: random variants of data type, byte order, compression,
// predictor, tiling, BigTIFF and overviews, chosen by Seed, with the pixel
// hashes of GDAL's decoding.
type extendedManifest struct {
	Seed     *uint64    `json:"seed"`
	Extended bool       `json:"extended"`
	GDAL     string     `json:"gdal"`
	Cases    []gdalCase `json:"cases"`
}

// TestExtendedCorpus compares the library with GDAL on the extended corpus
// in GEOTIFF_EXTENDED_DIR, which testdata/gen.py --extended --seed N
// writes in the reference environment. Without the variable the test is
// skipped, or fails when GEOTIFF_REQUIRE_EXTERNAL is 1. A directory
// without a valid manifest always fails. Every difference is reported as
// a deviation with the GDAL value as expected.
func TestExtendedCorpus(t *testing.T) {
	dir := os.Getenv("GEOTIFF_EXTENDED_DIR")
	if dir == "" {
		skipUnlessRequired(t, "GEOTIFF_EXTENDED_DIR is not set; see CONTRIBUTING.md, External corpus")
	}
	var m extendedManifest
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err == nil {
		err = json.Unmarshal(data, &m)
	}
	if err == nil && (!m.Extended || m.Seed == nil || len(m.Cases) == 0) {
		err = fmt.Errorf("%s is not the manifest of an extended corpus with cases", filepath.Join(dir, "manifest.json"))
	}
	if err != nil {
		infrastructure(t, "extended/manifest.json", "manifest", "the manifest of testdata/gen.py --extended", err.Error())
		t.FailNow()
	}
	t.Logf("extended corpus: seed %d, %d cases, %s", *m.Seed, len(m.Cases), m.GDAL)
	for _, c := range m.Cases {
		t.Run(strings.TrimSuffix(c.File, ".tif"), func(t *testing.T) {
			t.Parallel()
			checkExtendedCase(t, dir, c)
		})
	}
}

// checkExtendedCase compares one case of the extended corpus in dir with
// the values GDAL recorded for it. It stops at the first deviation, so a
// wrong file is not read on. A deviation names the input file as
// extended/<file>, independent of where the corpus lies.
func checkExtendedCase(t *testing.T, dir string, c gdalCase) {
	dev := func(field, expected, actual string) {
		deviation(t, "extended/"+c.File, c.File, field, expected, actual)
	}
	ds, err := OpenFile(filepath.Join(dir, c.File), WithCache(NewCache(8<<20)))
	if err != nil {
		dev("open", "readable (GDAL wrote and read it)", err.Error())
		return
	}
	defer ds.Close()
	if ds.Width() != c.Width || ds.Height() != c.Height || ds.BandCount() != c.Bands {
		dev("size", fmt.Sprintf("%dx%dx%d", c.Width, c.Height, c.Bands), fmt.Sprintf("%dx%dx%d", ds.Width(), ds.Height(), ds.BandCount()))
		return
	}
	if want := gdalType[c.Type]; ds.DataType() != want {
		dev("type", fmt.Sprintf("%v (GDAL %s)", want, c.Type), ds.DataType().String())
		return
	}
	if len(c.Overviews) != len(ds.Overviews()) {
		dev("overviews", fmt.Sprint(len(c.Overviews)), fmt.Sprint(len(ds.Overviews())))
		return
	}
	hash := func(r *Raster) string {
		sum := sha256.Sum256(bandSequential(widenForENVI(r, c.Type), false))
		return hex.EncodeToString(sum[:])
	}
	r, err := ds.ReadWindow(t.Context(), Window{Width: ds.Width(), Height: ds.Height()})
	if err != nil {
		dev("read", "readable (GDAL wrote and read it)", err.Error())
		return
	}
	if got := hash(r); got != c.SHA256 {
		dev("sha256", c.SHA256, got)
		return
	}
	if c.Overview1SHA256 == "" || len(ds.Overviews()) == 0 {
		return
	}
	ov := ds.Overviews()[0]
	r, err = ds.ReadWindow(t.Context(), Window{Width: ds.Width(), Height: ds.Height()}, FromOverview(1), OutputSize(ov.Width(), ov.Height()))
	if err != nil {
		dev("read overview 1", "readable (GDAL wrote and read it)", err.Error())
		return
	}
	if got := hash(r); got != c.Overview1SHA256 {
		dev("overview1_sha256", c.Overview1SHA256, got)
	}
}

// TestExtendedCorpusDeviation runs TestExtendedCorpus in a subprocess on
// an extended corpus made of a COG of testdata/gdal with overviews: it
// passes with the GDAL hashes, and with a wrong pixel hash it fails with
// a deviation that names the file, the field and both values.
func TestExtendedCorpusDeviation(t *testing.T) {
	var c gdalCase
	for _, k := range loadManifest(t) {
		if k.File == "cog_uint16_lzw.tif" {
			c = k
		}
	}
	if c.File == "" || c.Overview1SHA256 == "" {
		t.Fatal("testdata/gdal/manifest.json has no case cog_uint16_lzw.tif with an overview hash")
	}
	src, err := os.ReadFile(filepath.Join("testdata/gdal", c.File))
	if err != nil {
		t.Fatal(err)
	}
	run := func(c gdalCase) (string, error) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, c.File), src, 0o600); err != nil {
			t.Fatal(err)
		}
		seed := uint64(1)
		data, err := json.Marshal(extendedManifest{Seed: &seed, Extended: true, Cases: []gdalCase{c}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestExtendedCorpus$", "-test.v", "-test.count=1")
		cmd.Env = append(os.Environ(), "GEOTIFF_EXTENDED_DIR="+dir, "GEOTIFF_REQUIRE_EXTERNAL=1")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run(c); err != nil {
		t.Fatalf("the GDAL hashes fail: %v\n%s", err, out)
	}
	want := c.SHA256
	c.SHA256 = strings.Repeat("0", 64)
	out, err := run(c)
	if err == nil {
		t.Fatalf("a wrong pixel hash passes:\n%s", out)
	}
	for _, s := range []string{deviationMarker, `"field":"sha256"`, `"expected":"` + c.SHA256 + `"`, `"actual":"` + want + `"`, `"file":"extended/cog_uint16_lzw.tif"`} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %s:\n%s", s, out)
		}
	}
}
