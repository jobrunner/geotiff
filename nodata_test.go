package geotiff

import (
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
// 129 lower than the stored value. A nodata value equal to that rounded
// value must leave the pixel valid; the exact value marks it nodata.
func TestUInt64NoDataExact(t *testing.T) {
	const name = "uint64_none_p1_strip.tif"
	raw := pixel00(t, name)
	rounded := float64(raw)
	if d := int64(raw - uint64(rounded)); d != 129 {
		t.Fatalf("fixture: raw %d - float64 %.0f = %d, want 129", raw, rounded, d)
	}
	t.Run("rounded", func(t *testing.T) {
		checkStatus64(t, openTest(t, name, WithNoData(rounded)), Valid)
	})
	t.Run("exact", func(t *testing.T) {
		checkStatus64(t, openTest(t, name, WithNoDataUint64(raw)), NoData)
	})
}

// TestInt64NoDataExact is TestUInt64NoDataExact for Int64: pixel (0, 0)
// of the fixture is 1 higher than its float64 conversion.
func TestInt64NoDataExact(t *testing.T) {
	const name = "int64_none_p1_strip.tif"
	raw := int64(pixel00(t, name))
	rounded := float64(raw)
	if d := raw - int64(rounded); d != 1 {
		t.Fatalf("fixture: raw %d - float64 %.0f = %d, want 1", raw, rounded, d)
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
