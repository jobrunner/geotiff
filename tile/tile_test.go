package tile

import (
	"context"
	"encoding/binary"
	"image/color"
	"math"
	"testing"

	"github.com/jobrunner/geotiff"
)

var bg = context.Background()

func open(t *testing.T, name string) *geotiff.Dataset {
	t.Helper()
	ds, err := geotiff.OpenFile("../testdata/gdal/" + name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	return ds
}

func TestBounds(t *testing.T) {
	minX, minY, maxX, maxY := Bounds(0, 0, 0)
	const o = math.Pi * earthRadius
	if math.Abs(minX+o) > 1e-6 || math.Abs(maxY-o) > 1e-6 || math.Abs(maxX-o) > 1e-6 || math.Abs(minY+o) > 1e-6 {
		t.Fatalf("z0 bounds %v %v %v %v", minX, minY, maxX, maxY)
	}
	w, s, e, n := LonLatBounds(1, 1, 0) // north-east quadrant
	if w != 0 || math.Abs(e-180) > 1e-9 || s != 0 || math.Abs(n-85.0511287798) > 1e-9 {
		t.Fatalf("z1 tile 1/0: %v %v %v %v", w, s, e, n)
	}
	for _, c := range [][3]int{{-1, 0, 0}, {0, 1, 0}, {3, 8, 0}, {MaxZoom + 1, 0, 0}} {
		if Valid(c[0], c[1], c[2]) {
			t.Errorf("%v accepted", c)
		}
	}
}

// tileAt returns the tile of zoom z containing lon/lat.
func tileAt(z int, lon, lat float64) (int, int) {
	n := float64(int(1) << z)
	x := int((lon + 180) / 360 * n)
	r := lat * math.Pi / 180
	y := int((1 - math.Log(math.Tan(r)+1/math.Cos(r))/math.Pi) / 2 * n)
	return x, y
}

// greyLevels colours every value so that distinct values get distinct
// colours (for comparing tiles with point queries).
type greyLevels struct{}

func (greyLevels) Color(v []float64) (color.NRGBA, bool) {
	u := uint32(int64(v[0]))
	return color.NRGBA{uint8(u), uint8(u >> 8), uint8(u >> 16), 255}, true
}

// TestRenderMatchesPointQueries renders tiles over rasters in Web Mercator
// and LAEA and checks every tile pixel against SampleLonLat at its centre.
func TestRenderMatchesPointQueries(t *testing.T) {
	for _, name := range []string{"webmercator.tif", "laea_europe.tif", "userdefined_tmerc.tif", "rotated.tif"} {
		t.Run(name, func(t *testing.T) {
			ds := open(t, name)
			cx, cy, _ := ds.ToMap(float64(ds.Width())/2, float64(ds.Height())/2)
			lon, lat, err := ds.ToLonLat(cx, cy)
			if err != nil {
				t.Fatal(err)
			}
			r := &Renderer{DS: ds, Colors: greyLevels{}}
			for _, z := range []int{11, 13, 15} {
				x, y := tileAt(z, lon, lat)
				img, empty, err := r.Render(bg, z, x, y)
				if err != nil {
					t.Fatal(err)
				}
				if empty {
					t.Fatalf("z%d: empty tile at the raster centre", z)
				}
				minX, _, maxX, maxY := Bounds(z, x, y)
				res := (maxX - minX) / 256
				diff, painted := 0, 0
				for py := 0; py < 256; py++ {
					for px := 0; px < 256; px++ {
						plon, plat := mercatorToLonLat(minX+(float64(px)+0.5)*res, maxY-(float64(py)+0.5)*res)
						var want color.NRGBA
						if ov := len(ds.Overviews()); ov == 0 {
							s, err := ds.SampleLonLat(bg, plon, plat)
							if err != nil {
								t.Fatal(err)
							}
							if s.Status == geotiff.Valid {
								want, _ = greyLevels{}.Color(s.Values)
							}
						}
						got := img.NRGBAAt(px, py)
						if got.A != 0 {
							painted++
						}
						if got != want {
							diff++
						}
					}
				}
				// Only pixels whose centre lies within the interpolation
				// error of a pixel boundary may differ.
				if diff > 256*256/200 || painted == 0 {
					t.Errorf("z%d: %d of 65536 pixels differ from point queries (%d painted)", z, diff, painted)
				}
			}
			// A tile on the other side of the world is empty.
			if _, empty, err := r.Render(bg, 3, 0, 7); err != nil || !empty {
				t.Errorf("far tile: empty=%v err=%v", empty, err)
			}
		})
	}
}

func TestMaskedPixelsTransparent(t *testing.T) {
	ds := open(t, "mask_internal.tif")
	cx, cy, _ := ds.ToMap(5.5, 20.5) // in the masked left third
	lon, lat, _ := ds.ToLonLat(cx, cy)
	z := 16
	x, y := tileAt(z, lon, lat)
	img, _, err := (&Renderer{DS: ds, Colors: greyLevels{}}).Render(bg, z, x, y)
	if err != nil {
		t.Fatal(err)
	}
	minX, _, maxX, maxY := Bounds(z, x, y)
	res := (maxX - minX) / 256
	mx := lon * math.Pi / 180 * earthRadius
	my := math.Log(math.Tan(math.Pi/4+lat*math.Pi/360)) * earthRadius
	px, py := int((mx-minX)/res), int((maxY-my)/res)
	if img != nil && img.NRGBAAt(px, py).A != 0 {
		t.Errorf("masked pixel rendered opaque")
	}
}

func TestOverviewChoice(t *testing.T) {
	ds := open(t, "cog_uint16_deflate.tif") // overviews 2x and 4x
	r := &Renderer{DS: ds}
	for _, c := range []struct {
		scale float64
		want  int
	}{{0.5, 0}, {1, 0}, {1.9, 0}, {2, 1}, {3.9, 1}, {4, 2}, {100, 2}} {
		if got := r.overview(c.scale, 10*10); got != c.want {
			t.Errorf("scale %v: level %d, want %d", c.scale, got, c.want)
		}
	}
	r.MaxWindow = 100
	if got := r.overview(1, 256*200); got != 2 {
		t.Errorf("MaxWindow not honoured: level %d", got)
	}
}

func TestColorizers(t *testing.T) {
	c, err := ParseHexColor("#07BE00")
	if err != nil || c != (color.NRGBA{7, 190, 0, 255}) {
		t.Fatalf("hex: %v %v", c, err)
	}
	if c, _ := ParseHexColor("#f00"); c != (color.NRGBA{255, 0, 0, 255}) {
		t.Fatalf("short hex: %v", c)
	}
	if _, err := ParseHexColor("nope"); err == nil {
		t.Fatal("invalid colour accepted")
	}
	ramp := Ramp{Min: 0, Max: 10, Stops: []color.NRGBA{{0, 0, 0, 255}, {200, 100, 0, 255}}}
	if c, _ := ramp.Color([]float64{5}); c != (color.NRGBA{100, 50, 0, 255}) {
		t.Fatalf("ramp midpoint: %v", c)
	}
	if _, ok := ramp.Color([]float64{math.NaN()}); ok {
		t.Fatal("NaN coloured")
	}
	if c, ok := (RGB{}).Color([]float64{1, 2, 300, 0}); ok || c.B != 255 {
		t.Fatalf("RGB with zero alpha: %v %v", c, ok)
	}
	pal, err := FromColorMap(open(t, "byte_palette.tif"))
	if err != nil || pal[1] != (color.NRGBA{1, 254, 7, 255}) {
		t.Fatalf("palette: %v %v", pal[1], err)
	}
	if _, ok := (Classes{3: {}}).Color([]float64{4}); ok {
		t.Fatal("unmapped class coloured")
	}
	if r, err := AutoRamp(bg, open(t, "cog_uint16_lzw.tif")); err != nil || r.Max <= r.Min {
		t.Fatalf("AutoRamp: %+v %v", r, err)
	}
}

func BenchmarkRender(b *testing.B) {
	ds, err := geotiff.OpenFile("../testdata/gdal/laea_europe.tif")
	if err != nil {
		b.Fatal(err)
	}
	defer ds.Close()
	cx, cy, _ := ds.ToMap(30, 23)
	lon, lat, _ := ds.ToLonLat(cx, cy)
	x, y := tileAt(13, lon, lat)
	r := &Renderer{DS: ds, Colors: greyLevels{}}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, _, err := r.Render(bg, 13, x, y); err != nil {
			b.Fatal(err)
		}
	}
}

// opaque colours every valid pixel white.
type opaque struct{}

func (opaque) Color([]float64) (color.NRGBA, bool) { return color.NRGBA{255, 255, 255, 255}, true }

// TestRenderAlphaNoData: an opaque black RGBA pixel with nodata 0 is NoData
// for point queries (the alpha band is not compared), so the tile must leave
// it transparent too.
func TestRenderAlphaNoData(t *testing.T) {
	ds := synth{w: 16, h: 16, pixel: []byte{0, 0, 0, 255}, alpha: true, nodata: "0",
		west: 10, north: 51, res: 1.0 / 16, geographic: true, photometric: 2}.open(t)
	s, err := ds.SampleLonLat(bg, 10.5, 50.5)
	if err != nil || s.Status != geotiff.NoData {
		t.Fatalf("point query: %v %v", s.Status, err)
	}
	z := 8
	x, y := tileAt(z, 10.5, 50.5)
	img, empty, err := (&Renderer{DS: ds, Colors: opaque{}}).Render(bg, z, x, y)
	if err != nil {
		t.Fatal(err)
	}
	if !empty {
		t.Fatalf("NoData pixels were painted (centre alpha %d)", img.NRGBAAt(128, 128).A)
	}

	// Positive control: the same fixture without nodata is painted, so the
	// tile does cover the raster.
	ds2 := synth{w: 16, h: 16, pixel: []byte{0, 0, 0, 255}, alpha: true,
		west: 10, north: 51, res: 1.0 / 16, geographic: true, photometric: 2}.open(t)
	img, empty, err = (&Renderer{DS: ds2, Colors: opaque{}}).Render(bg, z, x, y)
	if err != nil || empty || img.NRGBAAt(128, 128).A == 0 {
		t.Fatalf("control: empty=%v err=%v", empty, err)
	}
}

func TestRenderNoCRS(t *testing.T) {
	ds := synth{w: 16, h: 16, pixel: []byte{7}, west: 10, north: 51, res: 1.0 / 16}.open(t)
	if _, err := ds.Projection(); err == nil {
		t.Fatal("fixture unexpectedly has a CRS")
	}
	_, empty, err := (&Renderer{DS: ds, Colors: opaque{}}).Render(bg, 8, 136, 85)
	if err == nil || empty {
		t.Fatalf("empty=%v err=%v, want an error", empty, err)
	}
}

// TestRenderLon200to210: a raster in 0..360 longitudes is found by
// SampleLonLat through the shifted longitude; the tile must find it too.
func TestRenderLon200to210(t *testing.T) {
	ds := synth{w: 20, h: 20, pixel: []byte{7}, west: 200, north: 10, res: 0.5, geographic: true}.open(t)
	s, err := ds.SampleLonLat(bg, -155, 5)
	if err != nil || s.Status != geotiff.Valid {
		t.Fatalf("point query: %v %v", s.Status, err)
	}
	z := 6
	x, y := tileAt(z, -155, 5)
	img, empty, err := (&Renderer{DS: ds, Colors: greyLevels{}}).Render(bg, z, x, y)
	if err != nil {
		t.Fatal(err)
	}
	if empty {
		t.Fatal("empty tile over valid coverage")
	}
	minX, _, maxX, maxY := Bounds(z, x, y)
	res := (maxX - minX) / 256
	mx := -155 * math.Pi / 180 * earthRadius
	my := math.Log(math.Tan(math.Pi/4+5*math.Pi/360)) * earthRadius
	px, py := int((mx-minX)/res), int((maxY-my)/res)
	want, _ := greyLevels{}.Color(s.Values)
	if got := img.NRGBAAt(px, py); got != want {
		t.Fatalf("pixel %v, want %v", got, want)
	}
}

func TestRenderSmallSize(t *testing.T) {
	ds := open(t, "webmercator.tif")
	cx, cy, _ := ds.ToMap(float64(ds.Width())/2, float64(ds.Height())/2)
	lon, lat, _ := ds.ToLonLat(cx, cy)
	x, y := tileAt(13, lon, lat)
	for _, size := range []int{1, 8, 31} {
		if _, _, err := (&Renderer{DS: ds, Colors: greyLevels{}, Size: size}).Render(bg, 13, x, y); err == nil {
			t.Errorf("Size=%d accepted", size)
		}
	}
	for _, size := range []int{32, 48} {
		img, _, err := (&Renderer{DS: ds, Colors: greyLevels{}, Size: size}).Render(bg, 13, x, y)
		if err != nil || img.Bounds().Dx() != size {
			t.Errorf("Size=%d: %v", size, err)
		}
	}
}

// TestRenderUInt64NoDataExact: UInt64 samples are compared with the nodata
// value as integers. MaxUint64-1 and MaxUint64 are the same float64, yet
// only the second is nodata.
func TestRenderUInt64NoDataExact(t *testing.T) {
	z := 8
	x, y := tileAt(z, 10.5, 50.5)
	for _, c := range []struct {
		v         uint64
		wantEmpty bool
	}{{math.MaxUint64, true}, {math.MaxUint64 - 1, false}} {
		px := binary.LittleEndian.AppendUint64(nil, c.v)
		ds := synth{w: 16, h: 16, bits: 64, format: 1, pixel: px, nodata: "18446744073709551615",
			west: 10, north: 51, res: 1.0 / 16, geographic: true}.open(t)
		_, empty, err := (&Renderer{DS: ds, Colors: opaque{}}).Render(bg, z, x, y)
		if err != nil {
			t.Fatal(err)
		}
		if empty != c.wantEmpty {
			t.Errorf("pixel %d: empty=%v, want %v", c.v, empty, c.wantEmpty)
		}
	}
}

// columnRaster is a geographic UInt16 raster of 1 degree pixels whose value
// is the column index, with the upper left corner at (west, 80).
func columnRaster(t *testing.T, west float64) *geotiff.Dataset {
	t.Helper()
	const w, h = 360, 160
	data := make([]byte, 0, 2*w*h)
	for range h {
		for c := range w {
			data = binary.LittleEndian.AppendUint16(data, uint16(c))
		}
	}
	return synth{w: w, h: h, bits: 16, format: 1, pixel: []byte{0, 0}, data: data,
		west: west, north: 80, res: 1, geographic: true}.open(t)
}

// TestRenderLongitudeWrap compares every pixel of tiles near the ends of
// rasters in 0..360 and -190..170 longitudes, and of a raster in -180..180,
// with SampleLonLat at the pixel centre. The value of each pixel is its
// column, so a pixel taken from the wrong longitude has the wrong colour.
func TestRenderLongitudeWrap(t *testing.T) {
	type tileID struct{ z, x, y int }
	cases := []struct {
		name  string
		west  float64
		tiles []tileID
	}{
		// Tiles x = 2^(z-1)-1 end at longitude 0, the west edge of the
		// raster; their pixels lie at 348..360 degrees. Tile 3/2/3 lies
		// inside 180..360 and z0 covers both ends of the raster.
		{"0..360", 0, []tileID{{0, 0, 0}, {1, 0, 0}, {3, 3, 3}, {6, 31, 29}, {3, 2, 3}, {3, 4, 3}}},
		{"-190..170", -190, []tileID{{1, 1, 0}, {3, 7, 3}, {6, 62, 29}, {6, 63, 29}, {3, 0, 3}}},
		{"-180..180", -180, []tileID{{1, 0, 0}, {3, 0, 3}, {3, 7, 3}, {6, 0, 29}, {6, 63, 29}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds := columnRaster(t, c.west)
			r := &Renderer{DS: ds, Colors: greyLevels{}}
			for _, tl := range c.tiles {
				img, _, err := r.Render(bg, tl.z, tl.x, tl.y)
				if err != nil {
					t.Fatal(err)
				}
				minX, _, maxX, maxY := Bounds(tl.z, tl.x, tl.y)
				res := (maxX - minX) / 256
				diff, painted := 0, 0
				for py := 0; py < 256; py++ {
					for px := 0; px < 256; px++ {
						lon, lat := mercatorToLonLat(minX+(float64(px)+0.5)*res, maxY-(float64(py)+0.5)*res)
						s, err := ds.SampleLonLat(bg, lon, lat)
						if err != nil {
							t.Fatal(err)
						}
						var want color.NRGBA
						if s.Status == geotiff.Valid {
							want, _ = greyLevels{}.Color(s.Values)
						}
						got := img.NRGBAAt(px, py)
						if got.A != 0 {
							painted++
						}
						if got != want {
							if diff == 0 {
								t.Logf("%d/%d/%d: first difference at pixel (%d, %d), lon %.4f: got %v, want %v",
									tl.z, tl.x, tl.y, px, py, lon, got, want)
							}
							diff++
						}
					}
				}
				// Columns are linear in longitude, so only pixels at the
				// raster's north and south edges (interpolated rows) may
				// differ: at most two tile rows. Before the per-cell branch
				// choice, 3184 to 4864 pixels differed.
				if diff > 2*256 || painted == 0 {
					t.Errorf("%d/%d/%d: %d of 65536 pixels differ from SampleLonLat (%d painted)",
						tl.z, tl.x, tl.y, diff, painted)
				}
			}
		})
	}
}
