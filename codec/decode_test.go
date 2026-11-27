package codec_test

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/jobrunner/geotiff"
)

// The decoders are tested through the full reader against the GDAL corpus in
// ../testdata/gdal: files that GDAL wrote from the same source data with
// different compressions must decode to identical pixels, and lossy files must
// stay close to GDAL's own decoding.

const corpus = "../testdata/gdal"

func readPixels(t *testing.T, path string) *geotiff.Raster {
	t.Helper()
	ds, err := geotiff.OpenFile(path, geotiff.WithCache(geotiff.NewCache(0)))
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	r, err := ds.ReadWindow(context.Background(), geotiff.Window{Width: ds.Width(), Height: ds.Height()})
	if err != nil {
		t.Fatalf("%s: %v", filepath.Base(path), err)
	}
	return r
}

func samePixels(t *testing.T, a, b *geotiff.Raster, what string) {
	t.Helper()
	if a.Width != b.Width || a.Height != b.Height || a.Bands != b.Bands {
		t.Fatalf("%s: size %dx%dx%d vs %dx%dx%d", what, a.Width, a.Height, a.Bands, b.Width, b.Height, b.Bands)
	}
	for y := 0; y < a.Height; y++ {
		for x := 0; x < a.Width; x++ {
			for k := 0; k < a.Bands; k++ {
				va, vb := a.At(x, y, k), b.At(x, y, k)
				if va != vb && !(math.IsNaN(va) && math.IsNaN(vb)) {
					t.Fatalf("%s: pixel (%d,%d) band %d: %v vs %v", what, x, y, k, va, vb)
				}
			}
		}
	}
}

// groups returns the corpus files keyed by a group name; all files of a group
// hold the same pixels.
func groups(t *testing.T) map[string][]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(corpus, "*.tif"))
	if err != nil || len(files) == 0 {
		t.Fatalf("corpus not found: %v", err)
	}
	single := regexp.MustCompile(`^([a-z0-9]+)_(none|lzw|deflate|zstd|lzma|packbits)_p[0-9]_(strip|tiled)$`)
	rgb := regexp.MustCompile(`^rgb_(byte|uint16|float32)_(pixel|band)_`)
	g := map[string][]string{}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".tif")
		switch {
		case single.MatchString(name):
			m := single.FindStringSubmatch(name)
			g[m[1]] = append(g[m[1]], f)
		case rgb.MatchString(name):
			m := rgb.FindStringSubmatch(name)
			g["rgb_"+m[1]] = append(g["rgb_"+m[1]], f)
		case name == "rgb_webp_lossless" || name == "rgb_ycbcr_lzw_band":
			g["rgb_byte"] = append(g["rgb_byte"], f)
		}
	}
	lerc, _ := filepath.Glob("../lerc/testdata/gdal/*.tif")
	zstd, _ := filepath.Glob("../lerc/testdata/gdal-zstd/*.tif")
	for _, f := range append(lerc, zstd...) {
		name := strings.ToLower(filepath.Base(f))
		switch {
		case strings.HasPrefix(name, "rgbsmall_lerc"):
			g["lerc_rgbsmall"] = append(g["lerc_rgbsmall"], f)
		case strings.HasPrefix(name, "byte_lerc") || strings.HasPrefix(name, "gtiff_byte_lerc"):
			g["lerc_byte"] = append(g["lerc_byte"], f)
		}
	}
	return g
}

// TestLosslessCodecsAgree decodes every compression variant of the same data
// and requires identical pixels.
func TestLosslessCodecsAgree(t *testing.T) {
	g := groups(t)
	names := make([]string, 0, len(g))
	for n := range g {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		files := g[n]
		if len(files) < 2 {
			continue
		}
		t.Run(n, func(t *testing.T) {
			sort.Strings(files)
			ref := readPixels(t, files[0])
			for _, f := range files[1:] {
				samePixels(t, ref, readPixels(t, f), filepath.Base(files[0])+" vs "+filepath.Base(f))
			}
		})
	}
}

// TestLossyCodecs compares JPEG and lossy WebP blocks with GDAL's decoding
// (band sequential bytes in the .ref files written by testdata/gen.py).
func TestLossyCodecs(t *testing.T) {
	refs, _ := filepath.Glob(filepath.Join(corpus, "*.ref"))
	if len(refs) == 0 {
		t.Fatal("no lossy references")
	}
	for _, ref := range refs {
		name := strings.TrimSuffix(filepath.Base(ref), ".ref")
		t.Run(name, func(t *testing.T) {
			want, err := os.ReadFile(ref)
			if err != nil {
				t.Fatal(err)
			}
			r := readPixels(t, strings.TrimSuffix(ref, ".ref")+".tif")
			n := r.Width * r.Height
			if len(want) != n*r.Bands {
				t.Fatalf("reference has %d bytes, raster %d samples", len(want), n*r.Bands)
			}
			var sum, maxDiff float64
			for k := 0; k < r.Bands; k++ {
				for i := 0; i < n; i++ {
					d := math.Abs(r.At(i%r.Width, i/r.Width, k) - float64(want[k*n+i]))
					sum += d
					maxDiff = math.Max(maxDiff, d)
				}
			}
			if mean := sum / float64(n*r.Bands); mean > 0.1 || maxDiff > 4 {
				t.Fatalf("differs from GDAL: mean %.3f max %v", mean, maxDiff)
			}
		})
	}
}
