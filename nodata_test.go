package geotiff

import (
	"encoding/binary"
	"math"
	"testing"
)

// pixel00 returns the raw 64-bit sample of pixel (0, 0) of a fixture.
func pixel00(t *testing.T, name string) uint64 {
	t.Helper()
	r, err := openTest(t, name).ReadWindow(bg, Window{Width: 1, Height: 1})
	if err != nil {
		t.Fatal(err)
	}
	return le.Uint64(r.Data)
}

// checkStatus64 asserts the status of pixel (0, 0) in every classification
// path: point query, NoDataAt on a window and polygon statistics.
func checkStatus64(t *testing.T, ds *Dataset, want Status) {
	t.Helper()
	s, err := ds.SamplePixel(bg, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if s.Status != want {
		t.Errorf("SamplePixel: %v, want %v", s.Status, want)
	}
	r, err := ds.ReadWindow(bg, Window{Width: 2, Height: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := ds.NoDataAt(r, 0, 0); got != (want == NoData) {
		t.Errorf("NoDataAt: %v, want %v", got, want == NoData)
	}
	// The fixtures are north-up with 30 m pixels from (500000, 5400000):
	// this square contains the centre of pixel (0, 0) only.
	poly := Polygon{{{500005, 5399975}, {500025, 5399975}, {500025, 5399995}, {500005, 5399995}}}
	var got []Status
	err = ds.PolygonPixels(bg, poly, nil, func(col, row int, _ []float64, st Status) error {
		got = append(got, st)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != want {
		t.Errorf("PolygonPixels: %v, want [%v]", got, want)
	}
	st, err := ds.PolygonStats(bg, poly, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantCount, wantND := 1, 0
	if want == NoData {
		wantCount, wantND = 0, 1
	}
	if st[0].Count != wantCount || st[0].NoDataCount != wantND {
		t.Errorf("PolygonStats: Count %d, NoDataCount %d, want %d, %d", st[0].Count, st[0].NoDataCount, wantCount, wantND)
	}
}

// TestUInt64NoDataExact uses a UInt64 pixel whose float64 conversion is
// 424 lower than the stored value. A nodata value equal to that rounded
// value must leave the pixel valid; the exact value marks it nodata.
func TestUInt64NoDataExact(t *testing.T) {
	const name = "uint64_none_p1_strip.tif"
	raw := pixel00(t, name)
	rounded := float64(raw)
	if d := int64(raw - uint64(rounded)); d != 424 {
		t.Fatalf("fixture: raw %d - float64 %.0f = %d, want 424", raw, rounded, d)
	}
	t.Run("rounded", func(t *testing.T) {
		checkStatus64(t, openTest(t, name, WithNoData(rounded)), Valid)
	})
	t.Run("exact", func(t *testing.T) {
		checkStatus64(t, openTest(t, name, WithNoDataUint64(raw)), NoData)
	})
}

// TestInt64NoDataExact is TestUInt64NoDataExact for Int64: pixel (0, 0)
// of the fixture is 3 higher than its float64 conversion.
func TestInt64NoDataExact(t *testing.T) {
	const name = "int64_none_p1_strip.tif"
	raw := int64(pixel00(t, name))
	rounded := float64(raw)
	if d := raw - int64(rounded); d != 3 {
		t.Fatalf("fixture: raw %d - float64 %.0f = %d, want 3", raw, rounded, d)
	}
	t.Run("rounded", func(t *testing.T) {
		checkStatus64(t, openTest(t, name, WithNoData(rounded)), Valid)
	})
	t.Run("exact", func(t *testing.T) {
		checkStatus64(t, openTest(t, name, WithNoDataInt64(raw)), NoData)
	})
}

// TestNoDataTag64 reads the exact nodata value from the GDAL_NODATA tag.
// The extreme values of both types are indistinguishable from their
// neighbours as float64.
func TestNoDataTag64(t *testing.T) {
	cases := []struct {
		name   string
		format uint16
		nodata string
		fill   uint64
		want   Status
	}{
		{"uint64 max", SampleFormatUint, "18446744073709551615", math.MaxUint64, NoData},
		{"uint64 max-1", SampleFormatUint, "18446744073709551615", math.MaxUint64 - 1, Valid},
		{"int64 min", SampleFormatInt, "-9223372036854775808", 1 << 63, NoData},
		{"int64 min+1", SampleFormatInt, "-9223372036854775808", 1<<63 + 1, Valid},
		{"uint64 small", SampleFormatUint, "5", 5, NoData},
		{"uint64 float literal", SampleFormatUint, "5.0", 5, NoData},
		{"int64 negative", SampleFormatInt, "-3", uint64(1<<64 - 3), NoData},
		{"uint64 negative nodata", SampleFormatUint, "-3", uint64(1<<64 - 3), Valid},
		{"uint64 fraction", SampleFormatUint, "5.5", 5, Valid},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := openBuilt(t, buildTIFF(t, testIFD{w: 3, h: 2, spp: 1, bits: 64, sampleFormat: c.format, photometric: 1, fill: c.fill, nodata: c.nodata}))
			s, err := ds.SamplePixel(bg, 1, 1)
			if err != nil {
				t.Fatal(err)
			}
			if s.Status != c.want {
				t.Errorf("SamplePixel: %v, want %v", s.Status, c.want)
			}
			r, err := ds.ReadWindow(bg, Window{Width: 3, Height: 2})
			if err != nil {
				t.Fatal(err)
			}
			if got := ds.NoDataAt(r, 1, 1); got != (c.want == NoData) {
				t.Errorf("NoDataAt: %v, want %v", got, c.want == NoData)
			}
		})
	}
}

// TestNoDataFill64 checks that window pixels outside the raster carry the
// exact nodata value, which float64 cannot represent.
func TestNoDataFill64(t *testing.T) {
	ds := openBuilt(t, buildTIFF(t, testIFD{w: 3, h: 2, spp: 1, bits: 64, sampleFormat: SampleFormatUint, photometric: 1, fill: 7, nodata: "18446744073709551615"}))
	r, err := ds.ReadWindow(bg, Window{Col: -1, Width: 3, Height: 2})
	if err != nil {
		t.Fatal(err)
	}
	if got := le.Uint64(r.Data); got != math.MaxUint64 {
		t.Errorf("outside sample = %d, want %d", got, uint64(math.MaxUint64))
	}
	if got := le.Uint64(r.Data[8:]); got != 7 {
		t.Errorf("inside sample = %d, want 7", got)
	}
}

func TestParseNoDataExact(t *testing.T) {
	i64 := func(v int64) *int64 { return &v }
	u64 := func(v uint64) *uint64 { return &v }
	cases := []struct {
		in string
		i  *int64
		u  *uint64
	}{
		{"18446744073709551615", nil, u64(math.MaxUint64)},
		{"9223372036854775807", i64(math.MaxInt64), u64(math.MaxInt64)},
		{"-9223372036854775808", i64(math.MinInt64), nil},
		{"-1", i64(-1), nil},
		{" 42\x00", i64(42), u64(42)},
		{"1e3", i64(1000), u64(1000)},
		{"1.5", nil, nil},
		{"nan", nil, nil},
		{"inf", nil, nil},
		{"1e30", nil, nil},
	}
	eq := func(a, b any) bool {
		switch a := a.(type) {
		case *int64:
			b := b.(*int64)
			return (a == nil) == (b == nil) && (a == nil || *a == *b)
		case *uint64:
			b := b.(*uint64)
			return (a == nil) == (b == nil) && (a == nil || *a == *b)
		}
		return false
	}
	for _, c := range cases {
		_, i, u, ok := parseNoData(c.in)
		if !ok {
			t.Errorf("%q: not parsed", c.in)
			continue
		}
		if !eq(i, c.i) || !eq(u, c.u) {
			t.Errorf("%q: int %v uint %v, want %v %v", c.in, deref(i), deref(u), deref(c.i), deref(c.u))
		}
	}
}

func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

// TestNoDataAlphaOnly checks that the alpha band never decides nodata on
// its own: a pixel whose only compared band would be the alpha band is not
// nodata, in point queries, noDataPixel, NoDataAt and PolygonStats.
func TestNoDataAlphaOnly(t *testing.T) {
	t.Run("alpha only image", func(t *testing.T) {
		// One sample, declared as unassociated alpha, holding the nodata
		// value 7.
		data := buildTiled(t, tiledSpec{w: 16, h: 16, tw: 16, th: 16, spp: 1, planar: 1, extraSamples: []uint16{2},
			pix: func(_, _, _ int) byte { return 7 }})
		ds := openBuilt(t, data, WithNoData(7))
		if ds.AlphaBand() != 0 {
			t.Fatalf("alpha band %d, want 0", ds.AlphaBand())
		}
		if ds.noDataPixel([]float64{7}) {
			t.Error("noDataPixel([7]) of an alpha-only image is true")
		}
		s, err := ds.SamplePixel(bg, 3, 3)
		if err != nil {
			t.Fatal(err)
		}
		if s.Status != Valid {
			t.Errorf("SamplePixel: %v, want valid", s.Status)
		}
		r, err := ds.ReadWindow(bg, Window{Width: 1, Height: 1})
		if err != nil {
			t.Fatal(err)
		}
		if ds.NoDataAt(r, 0, 0) {
			t.Error("NoDataAt of an alpha-only raster is true")
		}
	})

	t.Run("alpha band selected", func(t *testing.T) {
		// Grey and alpha both hold the nodata value 7: the pixel is nodata,
		// but a window of the alpha band alone is not, and the alpha band
		// counts in PolygonStats like any valid value.
		data := buildTiled(t, tiledSpec{w: 16, h: 16, tw: 16, th: 16, spp: 2, planar: 1, extraSamples: []uint16{2},
			pix: func(x, _, s int) byte {
				if s == 0 && x > 0 {
					return 9
				}
				return 7
			}})
		ds := openBuilt(t, data, WithNoData(7))
		ds.geo = georef{gt: GeoTransform{0, 1, 0, 0, 0, 1}, ok: true}
		ds.inv, _ = ds.geo.gt.Invert()
		if !ds.noDataPixel([]float64{7, 7}) {
			t.Error("noDataPixel([7 7]) is false")
		}
		r, err := ds.ReadWindow(bg, Window{Width: 1, Height: 1}, Bands(1))
		if err != nil {
			t.Fatal(err)
		}
		if ds.NoDataAt(r, 0, 0) {
			t.Error("NoDataAt of the alpha band alone is true")
		}
		// Pixel (1, 0): grey 9, alpha 7.
		st, err := ds.PolygonStats(bg, Polygon{{{1.25, 0.25}, {1.75, 0.25}, {1.75, 0.75}, {1.25, 0.75}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for b, s := range st {
			if s.Count != 1 || s.NoDataCount != 0 {
				t.Errorf("PolygonStats band %d: Count %d NoDataCount %d, want 1 and 0", b, s.Count, s.NoDataCount)
			}
		}
	})
}

// TestNoDataInt64Planar checks the exact nodata comparison of a separate
// planar Int64 image at a pixel away from the block origin: every plane
// holds the nodata value there, and no other pixel is nodata.
func TestNoDataInt64Planar(t *testing.T) {
	const w, h, nd = 4, 3, -5
	var strips [][]byte
	for p := range 2 {
		var s []byte
		for i := range w * h {
			v := int64(100*p + i + 1)
			if i == w+1 { // pixel (1, 1)
				v = nd
			}
			s = binary.LittleEndian.AppendUint64(s, uint64(v))
		}
		strips = append(strips, s)
	}
	file := predictorTIFF(binary.LittleEndian, w, h, 2, 64, SampleFormatInt, PredictorNone, 2, strips)
	ds := openBuilt(t, file, WithNoDataInt64(nd))
	for y := range h {
		for x := range w {
			want := Valid
			if x == 1 && y == 1 {
				want = NoData
			}
			pv, err := ds.SamplePixel(bg, x, y)
			if err != nil || pv.Status != want {
				t.Errorf("SamplePixel(%d, %d) = %v, %v, want status %v", x, y, pv, err, want)
			}
		}
	}
}
