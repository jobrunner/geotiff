package geotiff

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jobrunner/geotiff/lerc"
)

// TestLERCFiles reads the LERC TIFFs of GDAL's autotest suite (copied to
// lerc/testdata/gdal) through the full Dataset API and compares the
// checksums GDAL's own tests expect.
func TestLERCFiles(t *testing.T) {
	byteW := []int{4672}
	rgb := []int{21212, 21053, 21349}
	want := map[string][]int{
		"byte_lerc.tif": byteW, "gtiff_byte_LERC.tif": byteW, "byte_LERC_tiled.tif": byteW,
		"byte_LERC_DEFLATE.tif": byteW, "byte_LERC_DEFLATE_tiled.tif": byteW,
		"lerc_int8.tif": {4776}, "lerc_uint16.tif": byteW, "lerc_int16.tif": byteW,
		"lerc_uint32.tif": byteW, "lerc_int32.tif": byteW,
		"lerc_float32_with_mask.tif": {2755}, "lerc_float64_with_mask.tif": {2755},
		"rgbsmall_LERC.tif": rgb, "rgbsmall_LERC_tiled.tif": rgb, "rgbsmall_LERC_separate.tif": rgb,
		"rgbsmall_LERC_tiled_separate.tif": rgb, "rgbsmall_LERC_DEFLATE.tif": rgb,
		"rgbsmall_LERC_DEFLATE_tiled.tif": rgb, "rgbsmall_LERC_DEFLATE_separate.tif": rgb,
		"rgbsmall_LERC_DEFLATE_tiled_separate.tif": rgb,
		// LERC wrapped in Zstandard (LercParameters [4, 2]); the lerc package
		// itself is stdlib-only, so these live in their own directory.
		"gdal-zstd/byte_LERC_ZSTD.tif": byteW, "gdal-zstd/byte_LERC_ZSTD_tiled.tif": byteW,
		"gdal-zstd/rgbsmall_LERC_ZSTD.tif": rgb, "gdal-zstd/rgbsmall_LERC_ZSTD_tiled.tif": rgb,
		"gdal-zstd/rgbsmall_LERC_ZSTD_separate.tif": rgb, "gdal-zstd/rgbsmall_LERC_ZSTD_tiled_separate.tif": rgb,
	}
	for name, sums := range want {
		t.Run(name, func(t *testing.T) {
			dir := "lerc/testdata/gdal"
			if strings.HasPrefix(name, "gdal-zstd/") {
				dir = "lerc/testdata"
			}
			ds, err := OpenFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			defer ds.Close()
			r := readAll(t, ds)
			for b, w := range sums {
				if got := gdalChecksum(r.Float64s(b), r.DataType.IsFloat()); got != w {
					t.Errorf("band %d checksum %d, want %d", b+1, got, w)
				}
			}
		})
	}
}

// lercMaskFixture is GDAL's Float32 LERC test file: one 22x24 block whose
// LERC mask marks 128 pixels invalid (pixel (20, 0) is the first). It has
// no nodata tag and no georeferencing.
const lercMaskFixture = "lerc/testdata/gdal/lerc_float32_with_mask.tif"

// openLERCMask opens lercMaskFixture with a finite nodata value and an
// identity geotransform, so that polygon queries work on it.
func openLERCMask(t *testing.T) *Dataset {
	t.Helper()
	ds, err := OpenFile(lercMaskFixture, WithNoData(123), WithCache(NewCache(0)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	ds.geo = georef{gt: GeoTransform{0, 1, 0, 0, 0, 1}, ok: true}
	ds.inv, _ = ds.geo.gt.Invert()
	return ds
}

// TestLERCMaskInvalidWithFiniteNoData checks that pixels the LERC mask
// marks invalid are NoData even when the nodata value is finite and thus
// does not match the NaN the decoder fills in.
func TestLERCMaskInvalidWithFiniteNoData(t *testing.T) {
	ds := openLERCMask(t)
	const invCol, invRow = 20, 0 // masked
	const okCol, okRow = 0, 0    // valid

	t.Run("SamplePixel", func(t *testing.T) {
		p, err := ds.SamplePixel(bg, invCol, invRow)
		if err != nil {
			t.Fatal(err)
		}
		if p.Status != NoData {
			t.Errorf("masked pixel: status %v (value %v), want NoData", p.Status, p.Values)
		}
		if !math.IsNaN(p.Values[0]) {
			t.Errorf("masked pixel: value %v, want the NaN fill", p.Values[0])
		}
		p, err = ds.SamplePixel(bg, okCol, okRow)
		if err != nil {
			t.Fatal(err)
		}
		if p.Status != Valid || math.IsNaN(p.Values[0]) {
			t.Errorf("unmasked pixel: status %v value %v, want Valid", p.Status, p.Values)
		}
	})

	t.Run("ReadWindow", func(t *testing.T) {
		r := readAll(t, ds)
		if r.Mask == nil {
			t.Fatal("Mask is nil, want the LERC validity")
		}
		invalid := 0
		for y := 0; y < r.Height; y++ {
			for x := 0; x < r.Width; x++ {
				nan := math.IsNaN(r.At(x, y, 0))
				if m := r.Mask[y*r.Width+x]; (m == 0) != nan {
					t.Fatalf("pixel (%d, %d): mask %d, value %v", x, y, m, r.At(x, y, 0))
				}
				if nan {
					invalid++
				}
			}
		}
		if invalid != 128 {
			t.Errorf("%d invalid pixels, want 128", invalid)
		}
		// A window of the masked pixel alone.
		r1, err := ds.ReadWindow(bg, Window{Col: invCol, Row: invRow, Width: 1, Height: 1})
		if err != nil {
			t.Fatal(err)
		}
		if r1.Mask == nil || r1.Mask[0] != 0 {
			t.Errorf("1x1 window of the masked pixel: Mask %v, want [0]", r1.Mask)
		}
	})

	t.Run("Polygon", func(t *testing.T) {
		w, h := float64(ds.Width()), float64(ds.Height())
		poly := Polygon{{{0, 0}, {w, 0}, {w, h}, {0, h}}}
		masked := 0
		err := ds.PolygonPixels(bg, poly, nil, func(col, row int, vals []float64, st Status) error {
			if math.IsNaN(vals[0]) {
				masked++
				if st != NoData {
					t.Errorf("PolygonPixels: masked pixel (%d, %d) has status %v", col, row, st)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if masked != 128 {
			t.Errorf("PolygonPixels visited %d masked pixels, want 128", masked)
		}
		// 66 valid pixels hold the value 123 and count as nodata, too.
		st, err := ds.PolygonStats(bg, poly, nil)
		if err != nil {
			t.Fatal(err)
		}
		if st[0].Count != 22*24-128-66 || st[0].NoDataCount != 128+66 {
			t.Errorf("Count %d NoDataCount %d, want %d and %d", st[0].Count, st[0].NoDataCount, 22*24-128-66, 128+66)
		}
	})
}

// TestLERCAllValidNoBitmap checks that blocks without invalid pixels carry
// no validity bitmap (Review Focus 3) and keep their results.
func TestLERCAllValidNoBitmap(t *testing.T) {
	ds, err := OpenFile("lerc/testdata/gdal/byte_LERC_tiled.tif", WithCache(NewCache(0)))
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	for i := 0; i < ds.main.across*ds.main.down; i++ {
		b, err := ds.block(bg, ds.main, i)
		if err != nil {
			t.Fatal(err)
		}
		if b.valid != nil {
			t.Errorf("block %d: valid bitmap allocated for an all-valid block", i)
		}
		if !b.isValid(0, 0) {
			t.Errorf("block %d: nil bitmap reports pixel (0, 0) invalid", i)
		}
	}
	if r := readAll(t, ds); r.Mask != nil {
		t.Error("ReadWindow returned a Mask for an all-valid LERC raster")
	}

	// The masked fixture does get a bitmap with exactly its valid pixels.
	ds2, err := OpenFile(lercMaskFixture, WithCache(NewCache(0)))
	if err != nil {
		t.Fatal(err)
	}
	defer ds2.Close()
	b, err := ds2.block(bg, ds2.main, 0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, w := range b.valid {
		n += bits.OnesCount64(w)
	}
	if n != 22*24-128 {
		t.Errorf("bitmap has %d valid pixels, want %d", n, 22*24-128)
	}
	if b.isValid(20, 0) || !b.isValid(0, 0) {
		t.Error("isValid disagrees with the LERC mask")
	}
}

// lercTIFF builds a little-endian single-strip-per-plane Float32 TIFF with
// LERC compression around the given strips.
func lercTIFF(w, h, spp, planar int, strips [][]byte) []byte {
	type entry struct {
		tag, typ uint16
		vals     []uint32
	}
	shorts := func(v uint32) []uint32 {
		s := make([]uint32, spp)
		for i := range s {
			s[i] = v
		}
		return s
	}
	var data []byte
	var offs, cnts []uint32
	const header = 8
	for _, s := range strips {
		offs = append(offs, uint32(header+len(data)))
		cnts = append(cnts, uint32(len(s)))
		data = append(data, s...)
	}
	entries := []entry{
		{256, 3, []uint32{uint32(w)}}, {257, 3, []uint32{uint32(h)}},
		{258, 3, shorts(32)}, {259, 3, []uint32{34887}}, {262, 3, []uint32{1}},
		{273, 4, offs}, {277, 3, []uint32{uint32(spp)}}, {278, 3, []uint32{uint32(h)}},
		{279, 4, cnts}, {284, 3, []uint32{uint32(planar)}}, {339, 3, shorts(3)},
		{50674, 4, []uint32{4, 0}},
	}
	le := binary.LittleEndian
	ifdOff := header + len(data)
	extra := ifdOff + 2 + 12*len(entries) + 4
	ifd := le.AppendUint16(nil, uint16(len(entries)))
	var ext []byte
	for _, e := range entries {
		size := 2
		if e.typ == 4 {
			size = 4
		}
		var val []byte
		for _, v := range e.vals {
			if size == 2 {
				val = le.AppendUint16(val, uint16(v))
			} else {
				val = le.AppendUint32(val, v)
			}
		}
		ifd = le.AppendUint16(ifd, e.tag)
		ifd = le.AppendUint16(ifd, e.typ)
		ifd = le.AppendUint32(ifd, uint32(len(e.vals)))
		if len(val) <= 4 {
			ifd = append(ifd, append(val, make([]byte, 4-len(val))...)...)
		} else {
			ifd = le.AppendUint32(ifd, uint32(extra+len(ext)))
			ext = append(ext, val...)
		}
	}
	ifd = le.AppendUint32(ifd, 0)
	out := []byte{'I', 'I', 42, 0}
	out = le.AppendUint32(out, uint32(ifdOff))
	out = append(out, data...)
	out = append(out, ifd...)
	return append(out, ext...)
}

// TestLERCPerSampleMasks checks the rule for LERC data with one mask per
// sample, both as one blob per sample in a contiguous strip and as
// separate planes: a pixel is NoData only when every sample is invalid.
func TestLERCPerSampleMasks(t *testing.T) {
	read := func(name string) ([]byte, []lerc.Blob) {
		src, err := os.ReadFile(filepath.Join("lerc/testdata/gen", name))
		if err != nil {
			t.Fatal(err)
		}
		dec, err := lerc.Decode(src)
		if err != nil {
			t.Fatal(err)
		}
		return src, dec
	}
	// Three blobs of one stream, each with its own mask.
	contig, contigDec := read("v6_float32_3bands_maskperband.lerc2")
	// Three single-band blobs: circle masks with different random holes,
	// and one plane that is invalid everywhere.
	var planes [][]byte
	var planesDec []lerc.Blob
	for _, n := range []string{"v6_float32_d1_circle_lossless.lerc2", "v6_float32_allinvalid.lerc2", "v4_float32_d1_circle_lossless.lerc2"} {
		src, dec := read(n)
		planes = append(planes, src)
		planesDec = append(planesDec, dec...)
	}
	w, h := contigDec[0].Width, contigDec[0].Height
	type tc struct {
		file    []byte
		decoded []lerc.Blob
	}
	files := map[string]tc{
		"contiguous": {lercTIFF(w, h, 3, 1, [][]byte{contig}), contigDec},
		"separate":   {lercTIFF(w, h, 3, 2, planes), planesDec},
	}
	for name, c := range files {
		t.Run(name, func(t *testing.T) {
			invalid := func(i, s int) bool { return c.decoded[s].Mask != nil && c.decoded[s].Mask[i] == 0 }
			ds, err := Open(bg, bytes.NewReader(c.file), int64(len(c.file)), WithNoData(-9999), WithCache(NewCache(0)))
			if err != nil {
				t.Fatal(err)
			}
			defer ds.Close()
			full := readAll(t, ds)
			band1 := readAll(t, ds, Bands(1))
			if full.Mask == nil || band1.Mask == nil {
				t.Fatal("Mask is nil")
			}
			var none, partly int
			for i := 0; i < w*h; i++ {
				col, row := i%w, i/w
				all, some := true, false
				for s := 0; s < 3; s++ {
					all = all && invalid(i, s)
					some = some || invalid(i, s)
				}
				want := Valid
				if all {
					want = NoData
					none++
				} else if some {
					partly++
				}
				p, err := ds.SamplePixel(bg, col, row)
				if err != nil {
					t.Fatal(err)
				}
				if p.Status != want {
					t.Fatalf("pixel (%d, %d): status %v, want %v", col, row, p.Status, want)
				}
				for s := 0; s < 3; s++ {
					if math.IsNaN(p.Values[s]) != invalid(i, s) {
						t.Fatalf("pixel (%d, %d) band %d: value %v, invalid %v", col, row, s, p.Values[s], invalid(i, s))
					}
				}
				wantMask := byte(255)
				if all {
					wantMask = 0
				}
				if full.Mask[i] != wantMask || band1.Mask[i] != wantMask {
					t.Fatalf("pixel (%d, %d): Mask %d (band 1 only: %d), want %d", col, row, full.Mask[i], band1.Mask[i], wantMask)
				}
			}
			if none == 0 || partly == 0 {
				t.Errorf("fixture has %d invalid and %d partly valid pixels, want both > 0", none, partly)
			}
		})
	}
}
