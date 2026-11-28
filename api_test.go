package geotiff

import (
	"context"
	"errors"
	"math"
	"math/rand"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

var bg = context.Background()

func openTest(t testing.TB, name string, opts ...Option) *Dataset {
	t.Helper()
	ds, err := OpenFile(filepath.Join("testdata/gdal", name), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	return ds
}

// TestProjectionProbe converts the probe point of every georeferenced file
// to WGS 84 and compares with PROJ (gdaltransform, recorded by gen.py).
func TestProjectionProbe(t *testing.T) {
	for _, c := range loadManifest(t) {
		if c.Probe == nil {
			continue
		}
		t.Run(strings.TrimSuffix(c.File, ".tif"), func(t *testing.T) {
			ds := openTest(t, c.File)
			x, y, err := ds.ToMap(7.5, 5.5)
			if err != nil {
				t.Fatal(err)
			}
			if math.Abs(x-c.Probe.X) > 1e-6 || math.Abs(y-c.Probe.Y) > 1e-6 {
				t.Fatalf("pixel centre maps to (%v, %v), GDAL (%v, %v)", x, y, c.Probe.X, c.Probe.Y)
			}
			lon, lat, err := ds.ToLonLat(x, y)
			if err != nil {
				t.Fatal(err)
			}
			tol := 1e-8 // ~1 mm
			switch c.File {
			case "dhdn_gk3.tif", "british_grid.tif":
				// PROJ may pick a different (grid based) datum
				// transformation than the Helmert this package applies.
				tol = 1e-4
			case "ntf_paris_geographic_grad.tif":
				// EPSG:4807 without TOWGS84: package crs has no NTF
				// datum shift, PROJ applies EPSG:8094 (about 55 m).
				tol = 1e-3
			case "userdefined_lcc_usft.tif":
				// NAD83 is treated as WGS 84; PROJ applies a sub-metre shift.
				tol = 2e-5
			}
			if math.Abs(lon-c.Probe.Lon) > tol || math.Abs(lat-c.Probe.Lat) > tol {
				t.Fatalf("lon/lat (%.10f, %.10f), PROJ (%.10f, %.10f)", lon, lat, c.Probe.Lon, c.Probe.Lat)
			}
			// And back: the WGS 84 point must land in pixel (7, 5).
			s, err := ds.SampleLonLat(bg, c.Probe.Lon, c.Probe.Lat)
			if err != nil {
				t.Fatal(err)
			}
			if s.Col != 7 || s.Row != 5 || s.Status == Outside {
				t.Fatalf("SampleLonLat hit pixel (%d,%d) %v, want (7,5)", s.Col, s.Row, s.Status)
			}
		})
	}
}

// TestSampleMatchesWindow checks point queries against window reads for
// random locations in many layouts.
func TestSampleMatchesWindow(t *testing.T) {
	files := []string{"int16_lzw_p2_tiled.tif", "float32_deflate_p3_strip.tif", "rgb_uint16_band_lzw_p2.tif",
		"rgb_byte_pixel_zstd_p1.tif", "rotated.tif", "uint16_nbits12_bigendian.tif", "bigtiff_int16_zstd.tif",
		"cog_uint16_deflate.tif", "cfloat32_deflate.tif", "byte_nbits3.tif"}
	rnd := rand.New(rand.NewSource(1))
	for _, f := range files {
		t.Run(f, func(t *testing.T) {
			ds := openTest(t, f, WithCache(NewCache(1<<20)))
			r := readAll(t, ds)
			for i := 0; i < 200; i++ {
				col, row := rnd.Intn(ds.Width()), rnd.Intn(ds.Height())
				x, y, _ := ds.ToMap(float64(col)+rnd.Float64(), float64(row)+rnd.Float64())
				s, err := ds.Sample(bg, x, y)
				if err != nil {
					t.Fatal(err)
				}
				if s.Col != col || s.Row != row || s.Status != Valid {
					t.Fatalf("sample at pixel (%d,%d) returned (%d,%d) %v", col, row, s.Col, s.Row, s.Status)
				}
				for b := range s.Values {
					if w := r.At(col, row, b); s.Values[b] != w && !(math.IsNaN(w) && math.IsNaN(s.Values[b])) {
						t.Fatalf("pixel (%d,%d) band %d: %v, window has %v", col, row, b, s.Values[b], w)
					}
				}
			}
		})
	}
}

func TestSampleEdges(t *testing.T) {
	ds := openTest(t, "int16_none_p1_strip.tif")
	b, _ := ds.Bounds()
	cases := []struct {
		x, y     float64
		col, row int
		st       Status
	}{
		{b.MinX, b.MaxY, 0, 0, Valid},
		{b.MaxX, b.MinY, ds.Width() - 1, ds.Height() - 1, Valid}, // right/bottom edge belongs to the raster
		{b.MinX - 1e-6, b.MaxY, -1, 0, Outside},
		{b.MaxX + 1, b.MinY - 1, ds.Width(), ds.Height(), Outside},
	}
	for _, c := range cases {
		s, err := ds.Sample(bg, c.x, c.y)
		if err != nil {
			t.Fatal(err)
		}
		if s.Col != c.col || s.Row != c.row || s.Status != c.st {
			t.Errorf("(%v,%v): got (%d,%d) %v, want (%d,%d) %v", c.x, c.y, s.Col, s.Row, s.Status, c.col, c.row, c.st)
		}
		if c.st == Outside && s.Values != nil {
			t.Errorf("outside sample carries values")
		}
	}
	if _, err := openTest(t, "no_georef.tif").Sample(bg, 1, 1); !errors.Is(err, ErrNoGeoreference) {
		t.Errorf("no georeference: err %v", err)
	}
}

func TestNoDataAndMask(t *testing.T) {
	// Sparse blocks read as the nodata value and are classified NoData.
	ds := openTest(t, "sparse_nodata_m999.tif")
	s, err := ds.SamplePixel(bg, 90, 90)
	if err != nil {
		t.Fatal(err)
	}
	if s.Status != NoData || s.Values[0] != -999 {
		t.Errorf("sparse pixel: %v %v, want nodata -999", s.Status, s.Values)
	}
	if s, _ := ds.SamplePixel(bg, 3, 3); s.Status != Valid {
		t.Errorf("data pixel: %v", s.Status)
	}

	// Internal mask: left third invalid, plus scattered pixels.
	ds = openTest(t, "mask_internal.tif")
	if ds.Mask() == nil {
		t.Fatal("internal mask not found")
	}
	for _, c := range []struct {
		col, row int
		st       Status
	}{{5, 5, NoData}, {50, 5, Valid}, {23, 0, NoData}, {24, 0, Valid}} {
		s, err := ds.SamplePixel(bg, c.col, c.row)
		if err != nil {
			t.Fatal(err)
		}
		if s.Status != c.st {
			t.Errorf("pixel (%d,%d): %v, want %v", c.col, c.row, s.Status, c.st)
		}
	}
	r := readAll(t, ds)
	if r.Mask == nil || r.Mask[5*r.Width+5] != 0 || r.Mask[5*r.Width+50] != 255 {
		t.Errorf("window mask wrong")
	}
	// Overview level 1 has its own mask.
	ov := ds.Overviews()[0]
	r, err = ds.ReadWindow(bg, Window{Width: ds.Width(), Height: ds.Height()}, OutputSize(ov.Width(), ov.Height()))
	if err != nil {
		t.Fatal(err)
	}
	if r.Mask == nil || r.Mask[0] != 0 || r.Mask[r.Width-1] == 0 {
		t.Errorf("overview mask wrong: %v", r.Mask[:r.Width])
	}
	if s, _ := openTest(t, "mask_internal.tif", WithoutMask()).SamplePixel(bg, 5, 5); s.Status != Valid {
		t.Errorf("WithoutMask: %v", s.Status)
	}

	// NaN nodata.
	ds = openTest(t, "nodata_nan.tif")
	if !ds.IsNoData(math.NaN()) || ds.IsNoData(0) {
		t.Errorf("NaN nodata comparison wrong")
	}
	// Override.
	ds = openTest(t, "int16_none_p1_strip.tif", WithNoData(-1))
	if v, ok := ds.NoData(); !ok || v != -1 {
		t.Errorf("WithNoData: %v %v", v, ok)
	}
}

func TestOverviewSelection(t *testing.T) {
	ds := openTest(t, "cog_uint16_lzw.tif")
	if len(ds.Overviews()) == 0 {
		t.Fatal("no overviews")
	}
	full := Window{Width: ds.Width(), Height: ds.Height()}
	for i, ov := range ds.Overviews() {
		got := ds.pickImage(full, readOpts{outW: ov.Width(), outH: ov.Height(), overview: -1})
		if got != ov {
			t.Errorf("output %dx%d picked %dx%d, want overview %d", ov.Width(), ov.Height(), got.Width(), got.Height(), i+1)
		}
	}
	if got := ds.pickImage(full, readOpts{outW: ds.Width() - 1, outH: ds.Height() - 1, overview: -1}); got != ds.Image() {
		t.Errorf("slight downsampling should use full resolution")
	}
	r, err := ds.ReadWindow(bg, Window{Col: 10, Row: 20, Width: 64, Height: 32}, Bands(0))
	if err != nil {
		t.Fatal(err)
	}
	if gt, _ := ds.GeoTransform(); r.GeoTransform[0] != gt[0]+10*gt[1] || r.GeoTransform[3] != gt[3]+20*gt[5] {
		t.Errorf("window geotransform %v", r.GeoTransform)
	}
}

func TestPolygonStats(t *testing.T) {
	ds := openTest(t, "uint16_lzw_p2_tiled.tif")
	r := readAll(t, ds)
	// Rectangle covering the centres of columns 10..19 and rows 5..14,
	// with a hole over columns 12..13, rows 7..8.
	m := func(c, r float64) Point { x, y, _ := ds.ToMap(c, r); return Point{x, y} }
	poly := Polygon{
		{m(10, 5), m(20, 5), m(20, 15), m(10, 15)},
		{m(12, 7), m(14, 7), m(14, 9), m(12, 9)},
	}
	st, err := ds.PolygonStats(bg, poly, &PolygonOptions{Histogram: true})
	if err != nil {
		t.Fatal(err)
	}
	var sum float64
	n := 0
	for row := 5; row < 15; row++ {
		for col := 10; col < 20; col++ {
			if col >= 12 && col < 14 && row >= 7 && row < 9 {
				continue
			}
			sum += r.At(col, row, 0)
			n++
		}
	}
	if st[0].Count != n || math.Abs(st[0].Mean-sum/float64(n)) > 1e-9 {
		t.Errorf("stats count %d mean %v, want %d %v", st[0].Count, st[0].Mean, n, sum/float64(n))
	}
	h := 0
	for _, c := range st[0].Histogram {
		h += c
	}
	if h != n {
		t.Errorf("histogram holds %d pixels, want %d", h, n)
	}
	if _, err := ds.PolygonStats(bg, poly, &PolygonOptions{MaxPixels: 10}); !errors.Is(err, ErrTooManyPixels) {
		t.Errorf("MaxPixels not enforced: %v", err)
	}
	// A polygon outside the raster yields no pixels.
	b, _ := ds.Bounds()
	far := Polygon{{{b.MaxX + 10, b.MaxY + 10}, {b.MaxX + 20, b.MaxY + 10}, {b.MaxX + 20, b.MaxY + 20}}}
	if st, err := ds.PolygonStats(bg, far, nil); err != nil || st[0].Count != 0 {
		t.Errorf("outside polygon: %v %v", st, err)
	}
}

func TestSampleBatch(t *testing.T) {
	ds := openTest(t, "cog_uint16_zstd.tif", WithCache(NewCache(1<<20)))
	b, _ := ds.Bounds()
	rnd := rand.New(rand.NewSource(2))
	pts := make([]Point, 500)
	for i := range pts {
		pts[i] = Point{b.MinX - 100 + rnd.Float64()*(b.MaxX-b.MinX+200), b.MinY - 100 + rnd.Float64()*(b.MaxY-b.MinY+200)}
	}
	got, err := ds.SampleBatch(bg, pts)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range pts {
		want, err := ds.Sample(bg, p.X, p.Y)
		if err != nil {
			t.Fatal(err)
		}
		if got[i].Status != want.Status || got[i].Col != want.Col || (want.Values != nil && got[i].Values[0] != want.Values[0]) {
			t.Fatalf("point %d: batch %+v, single %+v", i, got[i], want)
		}
	}
}

// TestConcurrentSampling hammers one dataset from many goroutines with a
// cache too small to hold its blocks; run with -race.
func TestConcurrentSampling(t *testing.T) {
	ds := openTest(t, "cog_uint16_deflate.tif", WithCache(NewCache(64<<10)))
	ref := readAll(t, ds)
	var wg sync.WaitGroup
	errc := make(chan error, 16)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			rnd := rand.New(rand.NewSource(seed))
			vals := make([]float64, 1)
			for i := 0; i < 300; i++ {
				col, row := rnd.Intn(ds.Width()), rnd.Intn(ds.Height())
				x, y, _ := ds.ToMap(float64(col)+0.5, float64(row)+0.5)
				if _, err := ds.SampleInto(bg, x, y, vals); err != nil {
					errc <- err
					return
				}
				if vals[0] != ref.At(col, row, 0) {
					errc <- errors.New("concurrent sample returned a wrong value")
					return
				}
			}
		}(int64(g))
	}
	wg.Wait()
	close(errc)
	for err := range errc {
		t.Fatal(err)
	}
}

func TestMetadata(t *testing.T) {
	ds := openTest(t, "scale_offset.tif")
	if b := ds.Band(0); !b.HasScale || b.Scale != 0.01 || b.Offset != -100 {
		t.Errorf("band metadata %+v", b)
	}
	ds = openTest(t, "pixelispoint.tif")
	if !ds.PixelIsPoint() {
		t.Error("PixelIsPoint not detected")
	}
	// The tiepoint addresses the centre of the first pixel (500015); GDAL
	// shifts the transform to its corner unless told not to.
	if gt, _ := ds.GeoTransform(); gt[0] != 500000 {
		t.Errorf("PixelIsPoint origin %v, want 500000", gt[0])
	}
	if gt, _ := openTest(t, "pixelispoint.tif", WithIgnorePixelIsPoint()).GeoTransform(); gt[0] != 500015 {
		t.Errorf("WithIgnorePixelIsPoint: origin %v, want 500015", gt[0])
	}
	ds = openTest(t, "gcps.tif")
	if _, ok := ds.GeoTransform(); ok || len(ds.GCPs()) != 4 {
		t.Errorf("GCPs: %d, geotransform %v", len(ds.GCPs()), ok)
	}
	ds = openTest(t, "byte_palette.tif")
	if cm := ds.Image().ColorMap(); len(cm) != 3*256 || cm[256+1] != 254*257 {
		t.Errorf("color map: %d entries", len(cm))
	}
	if ds := openTest(t, "bigtiff_int16_lzw.tif"); !ds.BigTIFF() {
		t.Error("BigTIFF not reported")
	}
	if k, ok := openTest(t, "userdefined_tmerc.tif").GeoKeys().Key(ProjMethodGeoKey); !ok || k.Short[0] != 1 {
		t.Errorf("ProjMethodGeoKey: %v", k)
	}
}

func TestClosed(t *testing.T) {
	ds, err := OpenFile("testdata/gdal/int16_none_p1_strip.tif")
	if err != nil {
		t.Fatal(err)
	}
	ds.Close()
	if _, err := ds.SamplePixel(bg, 1, 1); !errors.Is(err, ErrClosed) {
		t.Errorf("sampling a closed dataset: %v", err)
	}
}

func TestStripChopping(t *testing.T) {
	ds := openTest(t, "single_strip_uncompressed.tif", WithCache(NewCache(1<<20)))
	img := ds.Image()
	if _, h := img.BlockSize(); !img.chopped || h >= ds.Height() {
		t.Fatalf("single uncompressed strip not chopped (rows per block %d)", h)
	}
	r := readAll(t, ds)
	s, err := ds.SamplePixel(bg, 123, 250)
	if err != nil {
		t.Fatal(err)
	}
	if s.Values[0] != r.At(123, 250, 0) {
		t.Fatalf("chopped sample %v, window %v", s.Values[0], r.At(123, 250, 0))
	}
}

func TestCacheLargeBlocks(t *testing.T) {
	// A 1 MiB cache has 48 KiB shards; the 120 KB single strip of this file
	// goes to the large-block shard and must still be served from cache.
	c := NewCache(1 << 20)
	ds := openTest(t, "single_strip_uncompressed.tif", WithCache(c))
	if _, err := ds.SamplePixel(bg, 10, 10); err != nil {
		t.Fatal(err)
	}
	ds2 := openTest(t, "single_strip.tif", WithCache(c))
	for i := 0; i < 3; i++ {
		if _, err := ds2.SamplePixel(bg, 5, 5); err != nil {
			t.Fatal(err)
		}
	}
	st := c.Stats()
	if st.Hits < 2 || st.Entries < 2 {
		t.Fatalf("stats %+v", st)
	}
	ds2.Close()
	if after := c.Stats(); after.Entries >= st.Entries {
		t.Fatalf("Close did not purge: %+v", after)
	}
}
