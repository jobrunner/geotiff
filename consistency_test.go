package geotiff_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"sort"
	"testing"

	"github.com/jobrunner/geotiff"
	"github.com/jobrunner/geotiff/lerc"
	"github.com/jobrunner/geotiff/tile"
)

var cctx = context.Background()

// cImage describes one image of a synthetic little-endian classic GeoTIFF
// written by buildGeoTIFF. Blocks are tiles of tw x th pixels.
type cImage struct {
	w, h, tw, th int
	spp, bits    int
	format       uint16 // SampleFormat, omitted when 0
	planar       int    // 1 or 2
	subfile      uint32
	photometric  uint16
	compression  uint16 // 0: none
	lerc         bool   // LercParameters tag (LERC version 4, no extra compression)
	extra        []uint16
	// pix returns sample s of pixel (x, y); blob, when set, returns the
	// stored bytes of tile (tx, ty) of plane p instead.
	pix  func(x, y, s int) uint64
	blob func(tx, ty, p int) []byte
}

// cGeo places the raster in EPSG:4326: upper left corner and pixel size in
// degrees.
type cGeo struct{ west, north, res float64 }

type cEntry struct {
	tag, typ uint16
	count    int
	data     []byte
}

// rawTile returns the uncompressed bytes of tile (tx, ty) of plane p.
func (im cImage) rawTile(tx, ty, p int) []byte {
	tspp := im.spp
	if im.planar == 2 {
		tspp = 1
	}
	bps := im.bits / 8
	out := make([]byte, im.tw*im.th*tspp*bps)
	for y := 0; y < im.th; y++ {
		for x := 0; x < im.tw; x++ {
			gx, gy := tx*im.tw+x, ty*im.th+y
			for k := 0; k < tspp; k++ {
				s := k
				if im.planar == 2 {
					s = p
				}
				var v uint64
				if gx < im.w && gy < im.h {
					v = im.pix(gx, gy, s)
				}
				o := ((y*im.tw+x)*tspp + k) * bps
				for b := 0; b < bps; b++ {
					out[o+b] = byte(v >> (8 * b))
				}
			}
		}
	}
	return out
}

// buildGeoTIFF writes the images as one chain of top-level IFDs. The first
// image carries the georeferencing and the GDAL_NODATA tag (omitted when
// nodata is empty).
func buildGeoTIFF(t testing.TB, nodata string, geo cGeo, imgs ...cImage) []byte {
	t.Helper()
	le := binary.LittleEndian
	shorts := func(v ...uint16) []byte {
		var b []byte
		for _, x := range v {
			b = le.AppendUint16(b, x)
		}
		return b
	}
	longs := func(v ...uint32) []byte {
		var b []byte
		for _, x := range v {
			b = le.AppendUint32(b, x)
		}
		return b
	}
	doubles := func(v ...float64) []byte {
		var b []byte
		for _, x := range v {
			b = le.AppendUint64(b, math.Float64bits(x))
		}
		return b
	}
	buf := &bytes.Buffer{}
	buf.Write([]byte{'I', 'I', 42, 0, 0, 0, 0, 0})
	pad := func() {
		if buf.Len()%2 != 0 {
			buf.WriteByte(0)
		}
	}
	prevNext := 4
	for i, im := range imgs {
		across, down := (im.w+im.tw-1)/im.tw, (im.h+im.th-1)/im.th
		planes := 1
		if im.planar == 2 {
			planes = im.spp
		}
		var offs, cnts []uint32
		for p := 0; p < planes; p++ {
			for ty := 0; ty < down; ty++ {
				for tx := 0; tx < across; tx++ {
					var b []byte
					if im.blob != nil {
						b = im.blob(tx, ty, p)
					} else {
						b = im.rawTile(tx, ty, p)
					}
					pad()
					offs = append(offs, uint32(buf.Len()))
					cnts = append(cnts, uint32(len(b)))
					buf.Write(b)
				}
			}
		}
		rep := func(v uint16) []uint16 {
			out := make([]uint16, im.spp)
			for k := range out {
				out[k] = v
			}
			return out
		}
		comp := im.compression
		if comp == 0 {
			comp = 1
		}
		planar := im.planar
		if planar == 0 {
			planar = 1
		}
		es := []cEntry{
			{254, 4, 1, longs(im.subfile)},
			{256, 4, 1, longs(uint32(im.w))},
			{257, 4, 1, longs(uint32(im.h))},
			{258, 3, im.spp, shorts(rep(uint16(im.bits))...)},
			{259, 3, 1, shorts(comp)},
			{262, 3, 1, shorts(im.photometric)},
			{277, 3, 1, shorts(uint16(im.spp))},
			{284, 3, 1, shorts(uint16(planar))},
			{322, 4, 1, longs(uint32(im.tw))},
			{323, 4, 1, longs(uint32(im.th))},
			{324, 4, len(offs), longs(offs...)},
			{325, 4, len(cnts), longs(cnts...)},
		}
		if len(im.extra) > 0 {
			es = append(es, cEntry{338, 3, len(im.extra), shorts(im.extra...)})
		}
		if im.format != 0 {
			es = append(es, cEntry{339, 3, im.spp, shorts(rep(im.format)...)})
		}
		if im.lerc {
			es = append(es, cEntry{50674, 4, 2, longs(4, 0)})
		}
		if i == 0 {
			es = append(es,
				cEntry{33550, 12, 3, doubles(geo.res, geo.res, 0)},
				cEntry{33922, 12, 6, doubles(0, 0, 0, geo.west, geo.north, 0)},
				cEntry{34735, 3, 16, shorts(1, 1, 0, 3, 1024, 0, 1, 2, 1025, 0, 1, 1, 2048, 0, 1, 4326)})
			if nodata != "" {
				es = append(es, cEntry{42113, 2, len(nodata) + 1, append([]byte(nodata), 0)})
			}
		}
		sort.Slice(es, func(a, b int) bool { return es[a].tag < es[b].tag })
		ext := make([]uint32, len(es))
		for k, e := range es {
			if len(e.data) > 4 {
				pad()
				ext[k] = uint32(buf.Len())
				buf.Write(e.data)
			}
		}
		pad()
		off := buf.Len()
		buf.Write(shorts(uint16(len(es))))
		for k, e := range es {
			var ent [12]byte
			le.PutUint16(ent[0:], e.tag)
			le.PutUint16(ent[2:], e.typ)
			le.PutUint32(ent[4:], uint32(e.count))
			if len(e.data) > 4 {
				le.PutUint32(ent[8:], ext[k])
			} else {
				copy(ent[8:], e.data)
			}
			buf.Write(ent[:])
		}
		buf.Write([]byte{0, 0, 0, 0})
		le.PutUint32(buf.Bytes()[prevNext:], uint32(off))
		prevNext = off + 2 + 12*len(es)
	}
	return buf.Bytes()
}

// consistencyFixture is a dataset with its expected classification: want
// returns the status of pixel (col, row) of overview level (nil for GDAL
// files, which are only compared between the APIs).
type consistencyFixture struct {
	name string
	open func(t *testing.T, opts ...geotiff.Option) *geotiff.Dataset
	want func(level, col, row int) geotiff.Status
	// extra lists pixels of a level that are always compared.
	extra func(level int) [][2]int
}

func fileFixture(name, path string) consistencyFixture {
	return consistencyFixture{name: name, open: func(t *testing.T, opts ...geotiff.Option) *geotiff.Dataset {
		t.Helper()
		ds, err := geotiff.OpenFile(path, opts...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ds.Close() })
		return ds
	}}
}

func memFixture(name string, data []byte, want func(level, col, row int) geotiff.Status) consistencyFixture {
	return consistencyFixture{name: name, want: want, open: func(t *testing.T, opts ...geotiff.Option) *geotiff.Dataset {
		t.Helper()
		ds, err := geotiff.Open(cctx, bytes.NewReader(data), int64(len(data)), opts...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ds.Close() })
		return ds
	}}
}

// comboFixture is a grey band with an unassociated alpha band, the nodata
// value 7, an internal 8-bit mask and one overview with its own mask, every
// level with its own pattern. Each NoData reason occurs alone and combined
// with the others, and the alpha band holds the nodata value at valid
// pixels (it is not compared).
func comboFixture(t *testing.T, planar int) consistencyFixture {
	grey := func(l, x, y int) uint64 {
		if (x+2*y+l)%5 == 0 {
			return 7
		}
		return uint64(10 + (3*x+y+l)%200)
	}
	alpha := func(l, x, y int) uint64 {
		switch {
		case (3*x+5*y+l)%7 == 0:
			return 0
		case (x+y+l)%11 == 0:
			return 7
		}
		return 255
	}
	mask := func(l, x, y int) uint64 {
		if (5*x+3*y+l)%9 == 0 {
			return 0
		}
		return 255
	}
	level := func(l, w, h int, subfile uint32) []cImage {
		return []cImage{
			{w: w, h: h, tw: 16, th: 16, spp: 2, bits: 8, planar: planar, subfile: subfile, photometric: 1, extra: []uint16{2},
				pix: func(x, y, s int) uint64 {
					if s == 0 {
						return grey(l, x, y)
					}
					return alpha(l, x, y)
				}},
			{w: w, h: h, tw: 16, th: 16, spp: 1, bits: 8, planar: 1, subfile: subfile | 4, photometric: 4,
				pix: func(x, y, _ int) uint64 { return mask(l, x, y) }},
		}
	}
	imgs := append(level(0, 64, 48, 0), level(1, 32, 24, 1)...)
	data := buildGeoTIFF(t, "7", cGeo{west: 10, north: 0.02, res: 0.0005}, imgs...)
	want := func(l, x, y int) geotiff.Status {
		if mask(l, x, y) == 0 || alpha(l, x, y) == 0 || grey(l, x, y) == 7 {
			return geotiff.NoData
		}
		return geotiff.Valid
	}
	f := memFixture(fmt.Sprintf("alpha-mask-nodata-planar%d", planar), data, want)
	// Valid pixels whose alpha band holds the nodata value.
	f.extra = func(l int) [][2]int {
		var px [][2]int
		for y := 0; y < 24 && len(px) < 3; y++ {
			for x := 0; x < 32 && len(px) < 3; x++ {
				if alpha(l, x, y) == 7 && want(l, x, y) == geotiff.Valid {
					px = append(px, [2]int{x, y})
				}
			}
		}
		if len(px) == 0 {
			t.Fatal("no valid pixel with alpha 7")
		}
		return px
	}
	return f
}

// lercFixture is a Float32 LERC raster whose every tile, and the single
// tile of its overview, is a LERC blob with a validity mask. The finite
// nodata value -9999 does not match the NaN the decoder fills invalid
// pixels with, so only the validity bitmap marks them.
func lercFixture(t *testing.T) consistencyFixture {
	src, err := os.ReadFile("lerc/testdata/gen/v2_float32_d1_circle_lossless.lerc2")
	if err != nil {
		t.Fatal(err)
	}
	dec, err := lerc.Decode(src)
	if err != nil {
		t.Fatal(err)
	}
	b := dec[0]
	if b.Mask == nil {
		t.Fatal("LERC blob has no mask")
	}
	w, h := b.Width, b.Height
	blob := func(_, _, _ int) []byte { return src }
	imgs := []cImage{
		{w: 2 * w, h: 2 * h, tw: w, th: h, spp: 1, bits: 32, format: 3, planar: 1, photometric: 1, compression: 34887, lerc: true, blob: blob},
		{w: w, h: h, tw: w, th: h, spp: 1, bits: 32, format: 3, planar: 1, subfile: 1, photometric: 1, compression: 34887, lerc: true, blob: blob},
	}
	data := buildGeoTIFF(t, "-9999", cGeo{west: -20, north: 5, res: 0.0005}, imgs...)
	want := func(_, x, y int) geotiff.Status {
		i := (y%h)*w + x%w
		v := math.Float32frombits(binary.LittleEndian.Uint32(b.Data[4*i:]))
		if b.Mask[i] == 0 || v == -9999 {
			return geotiff.NoData
		}
		return geotiff.Valid
	}
	return memFixture("lerc-mask-overview", data, want)
}

// nanFixture is a Float32 raster with NaN nodata holding NaNs of two
// payloads; every NaN is nodata.
func nanFixture(t *testing.T) consistencyFixture {
	val := func(l, x, y int) uint32 {
		switch (x + 3*y + l) % 5 {
		case 0:
			return 0x7fc00000
		case 1:
			return 0xffc00001
		}
		return math.Float32bits(float32(x*y) - 100.5)
	}
	imgs := []cImage{
		{w: 50, h: 40, tw: 16, th: 16, spp: 1, bits: 32, format: 3, planar: 1, photometric: 1,
			pix: func(x, y, _ int) uint64 { return uint64(val(0, x, y)) }},
		{w: 25, h: 20, tw: 16, th: 16, spp: 1, bits: 32, format: 3, planar: 1, subfile: 1, photometric: 1,
			pix: func(x, y, _ int) uint64 { return uint64(val(1, x, y)) }},
	}
	data := buildGeoTIFF(t, "nan", cGeo{west: 30, north: 50, res: 0.0002}, imgs...)
	want := func(l, x, y int) geotiff.Status {
		if math.IsNaN(float64(math.Float32frombits(val(l, x, y)))) {
			return geotiff.NoData
		}
		return geotiff.Valid
	}
	return memFixture("float32-nan-nodata", data, want)
}

// int64Fixture holds 64-bit integers next to the nodata value that are
// equal to it as float64, with one overview.
func int64Fixture(t *testing.T, signed bool) consistencyFixture {
	val := func(l, x, y int) uint64 {
		d := uint64((x + 2*y + l) % 3)
		if signed {
			return 1<<63 + d // MinInt64 .. MinInt64+2 as stored bits
		}
		return math.MaxUint64 - d // MaxUint64-2 .. MaxUint64
	}
	nd, format, ndText := uint64(math.MaxUint64-1), uint16(1), "18446744073709551614"
	if signed {
		nd, format, ndText = 1<<63+1, 2, "-9223372036854775807"
	}
	imgs := []cImage{
		{w: 40, h: 36, tw: 16, th: 16, spp: 1, bits: 64, format: format, planar: 1, photometric: 1,
			pix: func(x, y, _ int) uint64 { return val(0, x, y) }},
		{w: 20, h: 18, tw: 16, th: 16, spp: 1, bits: 64, format: format, planar: 1, subfile: 1, photometric: 1,
			pix: func(x, y, _ int) uint64 { return val(1, x, y) }},
	}
	data := buildGeoTIFF(t, ndText, cGeo{west: 100, north: -3, res: 0.001}, imgs...)
	want := func(l, x, y int) geotiff.Status {
		if val(l, x, y) == nd {
			return geotiff.NoData
		}
		return geotiff.Valid
	}
	name := "uint64-exact-nodata"
	if signed {
		name = "int64-exact-nodata"
	}
	return memFixture(name, data, want)
}

// TestSamePixelAllAPIs checks that a pixel gets the same value and the
// same classification through every API that reads it: SamplePixel,
// Sample, SampleLonLat, SampleBatch (also chunked without a cache),
// ReadWindow and ReadOverviewWindow (Mask plus NoDataAt), PolygonPixels,
// PolygonStats and the opacity of the tile pixel at the pixel centre.
// Overview levels are compared through the point classification of the
// level, the windows and the tile renderer.
func TestSamePixelAllAPIs(t *testing.T) {
	fixtures := []consistencyFixture{
		comboFixture(t, 1),
		comboFixture(t, 2),
		lercFixture(t),
		int64Fixture(t, false),
		int64Fixture(t, true),
		fileFixture("gdal-mask-internal", "testdata/gdal/mask_internal.tif"),
		fileFixture("gdal-alpha-webp", "testdata/gdal/rgba_webp_lossless.tif"),
		nanFixture(t),
		fileFixture("gdal-nodata-int16", "testdata/gdal/nodata_int16.tif"),
		fileFixture("gdal-sparse-nodata", "testdata/gdal/sparse_nodata_m999.tif"),
	}
	for _, f := range fixtures {
		t.Run(f.name, func(t *testing.T) {
			ds := f.open(t, geotiff.WithCache(geotiff.NewCache(64<<20)))
			for level := 0; level <= len(ds.Overviews()); level++ {
				picks, refs := pickPixels(t, ds, level, f)
				if level == 0 {
					checkPoints(t, ds, f, picks, refs)
					checkPolygons(t, ds, picks, refs)
				}
				checkLevelWindows(t, ds, level, picks, refs)
				if level == 0 || level == len(ds.Overviews()) {
					checkTiles(t, ds, level, picks, refs)
				}
			}
		})
	}
}

// pickPixels classifies every pixel of level, compares with want and
// returns up to ten Valid and ten NoData pixels spread over the level.
func pickPixels(t *testing.T, ds *geotiff.Dataset, level int, f consistencyFixture) ([][2]int, []geotiff.PixelValue) {
	t.Helper()
	want := f.want
	w, h := ds.OverviewSize(level)
	var byStatus [3][][2]int
	all := map[[2]int]geotiff.PixelValue{}
	for row := 0; row < h; row++ {
		for col := 0; col < w; col++ {
			var p geotiff.PixelValue
			var err error
			if level == 0 {
				p, err = ds.SamplePixel(cctx, col, row)
			} else {
				p, err = ds.SampleLevelPixel(cctx, level, col, row)
			}
			if err != nil {
				t.Fatalf("level %d pixel (%d, %d): %v", level, col, row, err)
			}
			if want != nil && p.Status != want(level, col, row) {
				t.Fatalf("level %d pixel (%d, %d): status %v, want %v (values %v)", level, col, row, p.Status, want(level, col, row), p.Values)
			}
			byStatus[p.Status] = append(byStatus[p.Status], [2]int{col, row})
			all[[2]int{col, row}] = p
		}
	}
	if len(byStatus[geotiff.Valid]) == 0 || len(byStatus[geotiff.NoData]) == 0 {
		t.Fatalf("level %d: %d valid and %d nodata pixels, want both", level, len(byStatus[geotiff.Valid]), len(byStatus[geotiff.NoData]))
	}
	var picks [][2]int
	var refs []geotiff.PixelValue
	for _, st := range []geotiff.Status{geotiff.Valid, geotiff.NoData} {
		px := byStatus[st]
		n := min(10, len(px))
		for i := 0; i < n; i++ {
			p := px[i*len(px)/n]
			picks = append(picks, p)
			refs = append(refs, all[p])
		}
	}
	if f.extra != nil {
		for _, p := range f.extra(level) {
			picks = append(picks, p)
			refs = append(refs, all[p])
		}
	}
	return picks, refs
}

func sameValues(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] && !(math.IsNaN(a[i]) && math.IsNaN(b[i])) {
			return false
		}
	}
	return true
}

// centre returns the map coordinate of the centre of pixel (col, row).
func centre(t *testing.T, ds *geotiff.Dataset, col, row float64) (float64, float64) {
	t.Helper()
	x, y, err := ds.ToMap(col+0.5, row+0.5)
	if err != nil {
		t.Fatal(err)
	}
	return x, y
}

// checkPoints compares the point queries of the full resolution image.
func checkPoints(t *testing.T, ds *geotiff.Dataset, f consistencyFixture, picks [][2]int, refs []geotiff.PixelValue) {
	t.Helper()
	pts := make([]geotiff.Point, len(picks))
	for i, p := range picks {
		x, y := centre(t, ds, float64(p[0]), float64(p[1]))
		pts[i] = geotiff.Point{X: x, Y: y}
		ref := refs[i]
		s, err := ds.Sample(cctx, x, y)
		if err != nil {
			t.Fatal(err)
		}
		if s.Col != p[0] || s.Row != p[1] || s.Status != ref.Status || !sameValues(s.Values, ref.Values) {
			t.Errorf("Sample at the centre of (%d, %d): %+v, SamplePixel %+v", p[0], p[1], s, ref)
		}
		lon, lat, err := ds.ToLonLat(x, y)
		if err != nil {
			t.Fatal(err)
		}
		s, err = ds.SampleLonLat(cctx, lon, lat)
		if err != nil {
			t.Fatal(err)
		}
		if s.Col != p[0] || s.Row != p[1] || s.Status != ref.Status || !sameValues(s.Values, ref.Values) {
			t.Errorf("SampleLonLat at the centre of (%d, %d): %+v, SamplePixel %+v", p[0], p[1], s, ref)
		}
	}
	checkBatch := func(name string, ds *geotiff.Dataset) {
		t.Helper()
		got, err := ds.SampleBatch(cctx, pts)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for i, s := range got {
			if s.Col != picks[i][0] || s.Row != picks[i][1] || s.Status != refs[i].Status || !sameValues(s.Values, refs[i].Values) {
				t.Errorf("%s at the centre of %v: %+v, SamplePixel %+v", name, picks[i], s, refs[i])
			}
		}
	}
	checkBatch("SampleBatch", ds)

	// Without a cache and with a budget of two points' blocks, SampleBatch
	// evaluates the points in chunks from the blocks it fetched itself.
	cost := ds.PointBlockCost()
	small := f.open(t, geotiff.WithCache(geotiff.NewCache(0)), geotiff.WithMaxOperationBytes(int64(2*cost)))
	checkBatch("chunked SampleBatch", small)
	planes := 1
	if ds.Image().PlanarConfiguration() == 2 {
		planes = ds.BandCount()
	}
	blocks := map[[2]int]bool{}
	bw, bh := ds.Image().BlockSize()
	var mw, mh int
	if ds.Mask() != nil {
		mw, mh = ds.Mask().BlockSize()
	}
	for _, p := range picks {
		blocks[[2]int{p[0] / bw, p[1] / bh}] = true
		if ds.Mask() != nil {
			blocks[[2]int{-1 - p[0]/mw, p[1] / mh}] = true
		}
	}
	held := 2 * (planes + 1)
	if len(blocks)*planes > held {
		if peak := small.PinnedPeak(); peak < 1 || peak > int64(held) {
			t.Errorf("chunked SampleBatch held %d blocks at once, want 1..%d", peak, held)
		}
	}
}

// windowStatus classifies pixel (x, y) of a window raster like
// PolygonPixels and the tile renderer do.
func windowStatus(ds *geotiff.Dataset, r *geotiff.Raster, x, y int) geotiff.Status {
	if r.Mask != nil && r.Mask[y*r.Width+x] == 0 || ds.NoDataAt(r, x, y) {
		return geotiff.NoData
	}
	return geotiff.Valid
}

func windowValues(r *geotiff.Raster, x, y int) []float64 {
	v := make([]float64, r.Bands)
	for k := range v {
		v[k] = r.At(x, y, k)
	}
	return v
}

// checkLevelWindows compares windows of one level: the whole level, a
// window reaching beyond it on every side, the whole level resampled by
// ReadWindow, and a 1x1 window per pixel.
func checkLevelWindows(t *testing.T, ds *geotiff.Dataset, level int, picks [][2]int, refs []geotiff.PixelValue) {
	t.Helper()
	w, h := ds.OverviewSize(level)
	whole, err := ds.ReadOverviewWindow(cctx, level, geotiff.Window{Width: w, Height: h})
	if err != nil {
		t.Fatal(err)
	}
	beyond, err := ds.ReadOverviewWindow(cctx, level, geotiff.Window{Col: -2, Row: -3, Width: w + 5, Height: h + 4})
	if err != nil {
		t.Fatal(err)
	}
	if beyond.Mask == nil {
		t.Fatalf("level %d: window beyond the raster has no Mask", level)
	}
	for y := 0; y < beyond.Height; y++ {
		for x := 0; x < beyond.Width; x++ {
			if c, r := x-2, y-3; (c < 0 || r < 0 || c >= w || r >= h) && beyond.Mask[y*beyond.Width+x] != 0 {
				t.Fatalf("level %d: window pixel (%d, %d) outside the raster has Mask %d", level, x, y, beyond.Mask[y*beyond.Width+x])
			}
		}
	}
	resampled, err := ds.ReadWindow(cctx, geotiff.Window{Width: ds.Width(), Height: ds.Height()},
		geotiff.FromOverview(level), geotiff.OutputSize(w, h))
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range picks {
		col, row := p[0], p[1]
		ref := refs[i]
		one, err := ds.ReadOverviewWindow(cctx, level, geotiff.Window{Col: col, Row: row, Width: 1, Height: 1})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			name string
			r    *geotiff.Raster
			x, y int
		}{
			{"whole level", whole, col, row},
			{"beyond the raster", beyond, col + 2, row + 3},
			{"ReadWindow resampled", resampled, col, row},
			{"1x1 window", one, 0, 0},
		} {
			st, v := windowStatus(ds, c.r, c.x, c.y), windowValues(c.r, c.x, c.y)
			if st != ref.Status || !sameValues(v, ref.Values) {
				t.Errorf("level %d pixel (%d, %d), %s: status %v values %v, point query %v %v",
					level, col, row, c.name, st, v, ref.Status, ref.Values)
			}
		}
	}
}

// checkPolygons compares PolygonPixels over the whole raster and
// PolygonStats over each pixel alone.
func checkPolygons(t *testing.T, ds *geotiff.Dataset, picks [][2]int, refs []geotiff.PixelValue) {
	t.Helper()
	rect := func(c0, r0, c1, r1 float64) geotiff.Polygon {
		var ring []geotiff.Point
		for _, p := range [][2]float64{{c0, r0}, {c1, r0}, {c1, r1}, {c0, r1}} {
			x, y, err := ds.ToMap(p[0], p[1])
			if err != nil {
				t.Fatal(err)
			}
			ring = append(ring, geotiff.Point{X: x, Y: y})
		}
		return geotiff.Polygon{ring}
	}
	type visit struct {
		vals []float64
		st   geotiff.Status
		n    int
	}
	seen := map[[2]int]*visit{}
	err := ds.PolygonPixels(cctx, rect(0, 0, float64(ds.Width()), float64(ds.Height())), nil,
		func(col, row int, values []float64, st geotiff.Status) error {
			k := [2]int{col, row}
			if v := seen[k]; v != nil {
				v.n++
				return nil
			}
			seen[k] = &visit{append([]float64(nil), values...), st, 1}
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != ds.Width()*ds.Height() {
		t.Errorf("PolygonPixels visited %d pixels, want %d", len(seen), ds.Width()*ds.Height())
	}
	for i, p := range picks {
		ref := refs[i]
		v := seen[p]
		if v == nil || v.n != 1 || v.st != ref.Status || !sameValues(v.vals, ref.Values) {
			t.Errorf("PolygonPixels pixel %v: %+v, point query %v %v", p, v, ref.Status, ref.Values)
		}
		stats, err := ds.PolygonStats(cctx, rect(float64(p[0])+0.25, float64(p[1])+0.25, float64(p[0])+0.75, float64(p[1])+0.75), nil)
		if err != nil {
			t.Fatal(err)
		}
		for b, s := range stats {
			// A band counts when the pixel is valid, its value is a number
			// and the band alone does not hold the nodata value (the alpha
			// band is never compared).
			band, err := ds.ReadWindow(cctx, geotiff.Window{Col: p[0], Row: p[1], Width: 1, Height: 1}, geotiff.Bands(b))
			if err != nil {
				t.Fatal(err)
			}
			want := 0
			if ref.Status == geotiff.Valid && !math.IsNaN(ref.Values[b]) && !ds.NoDataAt(band, 0, 0) {
				want = 1
			}
			if s.Count != want || s.NoDataCount != 1-want {
				t.Errorf("PolygonStats pixel %v band %d: Count %d NoDataCount %d, want Count %d (status %v, values %v)",
					p, b, s.Count, s.NoDataCount, want, ref.Status, ref.Values)
			}
		}
	}
}

type opaque struct{}

func (opaque) Color([]float64) (color.NRGBA, bool) { return color.NRGBA{255, 255, 255, 255}, true }

const mercR = 6378137.0

func mercator(lon, lat float64) (float64, float64) {
	return lon * math.Pi / 180 * mercR, mercR * math.Log(math.Tan(math.Pi/4+lat*math.Pi/360))
}

// checkTiles renders, for every pixel of level, the tile pixel at the
// pixel centre and compares its opacity with the status. The zoom is the
// lowest at which a pixel of the level spans at least 8 tile pixels; at
// level > 0 MaxWindow = 1 makes the renderer read the coarsest overview.
func checkTiles(t *testing.T, ds *geotiff.Dataset, level int, picks [][2]int, refs []geotiff.PixelValue) {
	t.Helper()
	const size = 256
	r := &tile.Renderer{DS: ds, Colors: opaque{}, Size: size}
	if level > 0 {
		r.MaxWindow = 1
	}
	w, h := ds.OverviewSize(level)
	sx, sy := float64(ds.Width())/float64(w), float64(ds.Height())/float64(h)
	merc := func(fc, fr float64) (float64, float64) {
		x, y, err := ds.ToMap(fc, fr)
		if err != nil {
			t.Fatal(err)
		}
		lon, lat, err := ds.ToLonLat(x, y)
		if err != nil {
			t.Fatal(err)
		}
		return mercator(lon, lat)
	}
	tiles := map[[3]int]*image.NRGBA{}
	for i, p := range picks {
		fc, fr := (float64(p[0])+0.5)*sx, (float64(p[1])+0.5)*sy
		mx, my := merc(fc, fr)
		ax, ay := merc(fc+sx, fr)
		bx, by := merc(fc, fr+sy)
		d := math.Min(math.Hypot(ax-mx, ay-my), math.Hypot(bx-mx, by-my))
		z := 0
		for ; z <= tile.MaxZoom; z++ {
			if d/(2*math.Pi*mercR/float64(int64(size)<<z)) >= 8 {
				break
			}
		}
		if z > tile.MaxZoom {
			t.Fatalf("no zoom level resolves a pixel of %g m", d)
		}
		res := 2 * math.Pi * mercR / float64(int64(size)<<z)
		gx, gy := (mx+math.Pi*mercR)/res, (math.Pi*mercR-my)/res
		tx, ty := int(gx/size), int(gy/size)
		k := [3]int{z, tx, ty}
		img := tiles[k]
		if img == nil {
			var err error
			img, _, err = r.Render(cctx, z, tx, ty)
			if err != nil {
				t.Fatal(err)
			}
			tiles[k] = img
		}
		a := img.NRGBAAt(int(gx)-tx*size, int(gy)-ty*size).A
		if want := refs[i].Status == geotiff.Valid; (a == 255) != want || (a != 0 && a != 255) {
			t.Errorf("level %d pixel %v: tile %v pixel alpha %d, point query %v", level, p, k, a, refs[i].Status)
		}
	}
}
