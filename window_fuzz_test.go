package geotiff

import (
	"bytes"
	"errors"
	"math"
	"math/big"
	"os"
	"testing"
)

// windowFuzzBudget is the operation budget of the datasets FuzzWindow
// reads from: windows whose output does not fit fail with ErrTooLarge.
const windowFuzzBudget = 1 << 20

// FuzzWindow reads windows with arbitrary offsets and sizes up to
// math.MaxInt, output sizes, band selections and overview levels from
// datasets with overviews, an internal mask, an alpha band, separate
// planes and sparse blocks. Nothing may panic or hang, a window whose
// output exceeds the budget must fail with ErrTooLarge, and a read without
// error must return a raster of the requested size that is masked when the
// window extends beyond the raster.
func FuzzWindow(f *testing.F) {
	var datasets []*Dataset
	for _, name := range []string{"cog_uint16_deflate.tif", "mask_internal.tif", "rgb_byte_band_deflate_p2.tif",
		"rgba_webp_lossless.tif", "sparse_nodata.tif"} {
		b, err := os.ReadFile("testdata/gdal/" + name)
		if err != nil {
			f.Fatal(err)
		}
		ds, err := Open(bg, bytes.NewReader(b), int64(len(b)), WithCache(NewCache(4<<20)), WithMaxOperationBytes(windowFuzzBudget))
		if err != nil {
			f.Fatal(err)
		}
		f.Cleanup(func() { ds.Close() })
		datasets = append(datasets, ds)
	}
	// file, col, row, width, height, output width and height, bands (bit
	// set, 0: all), overview (negative: automatic), native overview pixels.
	f.Add(uint8(0), int64(0), int64(0), int64(256), int64(200), int32(0), int32(0), uint8(0), int8(-1), false)
	f.Add(uint8(0), int64(-10), int64(190), int64(64), int64(64), int32(16), int32(16), uint8(0), int8(-1), false)
	f.Add(uint8(0), int64(3), int64(5), int64(40), int64(30), int32(0), int32(0), uint8(0), int8(2), true)
	f.Add(uint8(1), int64(-5), int64(-5), int64(70), int64(60), int32(0), int32(0), uint8(0), int8(-1), false)
	f.Add(uint8(1), int64(0), int64(0), int64(20), int64(20), int32(0), int32(0), uint8(0), int8(1), true)
	f.Add(uint8(2), int64(10), int64(10), int64(30), int64(20), int32(7), int32(5), uint8(5), int8(-1), false)
	f.Add(uint8(3), int64(50), int64(40), int64(20), int64(20), int32(0), int32(0), uint8(3), int8(-1), false)
	f.Add(uint8(4), int64(0), int64(0), int64(96), int64(96), int32(0), int32(0), uint8(0), int8(0), false)
	f.Add(uint8(0), int64(math.MaxInt64), int64(math.MinInt64), int64(math.MaxInt64), int64(math.MaxInt64), int32(4), int32(4), uint8(0), int8(-1), false)
	f.Add(uint8(0), int64(math.MinInt64+1), int64(0), int64(math.MaxInt64), int64(1), int32(8), int32(1), uint8(0), int8(-1), false)
	f.Fuzz(func(t *testing.T, file uint8, col, row, width, height int64, outW, outH int32, bandSet uint8, overview int8, native bool) {
		ds := datasets[int(file)%len(datasets)]
		win := Window{Col: saturateInt(col), Row: saturateInt(row), Width: saturateInt(width), Height: saturateInt(height)}
		var opts []ReadOption
		if outW != 0 || outH != 0 {
			opts = append(opts, OutputSize(int(outW), int(outH)))
		}
		var bands []int
		for b := range ds.BandCount() {
			if bandSet&(1<<b) != 0 {
				bands = append(bands, b)
			}
		}
		if bands != nil {
			opts = append(opts, Bands(bands...))
		} else {
			for b := range ds.BandCount() {
				bands = append(bands, b)
			}
		}
		ctx, done := fuzzContext(t)
		defer done()
		var r *Raster
		var err error
		bw, bh := ds.Width(), ds.Height()
		switch {
		case native:
			r, err = ds.ReadOverviewWindow(ctx, int(overview), win, Bands(bands...))
			bw, bh = ds.OverviewSize(int(overview))
		case overview >= 0:
			r, err = ds.ReadWindow(ctx, win, append(opts, FromOverview(int(overview)))...)
		default:
			r, err = ds.ReadWindow(ctx, win, opts...)
		}
		wantW, wantH := int(outW), int(outH)
		if native || wantW <= 0 || wantH <= 0 {
			wantW, wantH = win.Width, win.Height
		}
		if err != nil {
			if win.Width > 0 && win.Height > 0 && (!native || (overview >= 0 && int(overview) <= len(ds.Overviews()))) {
				size := new(big.Int).Mul(big.NewInt(int64(wantW)), big.NewInt(int64(wantH)))
				size.Mul(size, big.NewInt(int64(len(bands)*ds.DataType().Size())))
				if size.Cmp(big.NewInt(windowFuzzBudget)) > 0 && !errors.Is(err, ErrTooLarge) {
					t.Fatalf("window %+v with output of %v bytes: %v, want ErrTooLarge", win, size, err)
				}
			}
			return
		}
		if r.Width != wantW || r.Height != wantH || r.Bands != len(bands) {
			t.Fatalf("window %+v: raster %d x %d x %d, want %d x %d x %d", win, r.Width, r.Height, r.Bands, wantW, wantH, len(bands))
		}
		if len(r.Data) != r.Width*r.Height*r.Bands*r.DataType.Size() {
			t.Fatalf("window %+v: %d bytes of data", win, len(r.Data))
		}
		if r.Mask != nil && len(r.Mask) != r.Width*r.Height {
			t.Fatalf("window %+v: mask of %d bytes", win, len(r.Mask))
		}
		if windowBeyond(win, bw, bh) && r.Mask == nil {
			t.Fatalf("window %+v extends beyond the %d x %d raster but has no mask", win, bw, bh)
		}
		// Without resampling, output pixel (x, y) of the full resolution
		// image is source pixel (Col+x, Row+y). Check the first, the last
		// and a central pixel that lie inside the raster. The bounds on
		// Col and Row keep Col+x and Row+y from overflowing.
		if native || overview > 0 || r.Width != win.Width || r.Height != win.Height ||
			win.Col < -win.Width || win.Col >= bw || win.Row < -win.Height || win.Row >= bh {
			return
		}
		for _, px := range [][2]int{{0, 0}, {r.Width - 1, r.Height - 1}, {r.Width / 2, r.Height / 2}} {
			c, rr := win.Col+px[0], win.Row+px[1]
			if c < 0 || rr < 0 || c >= bw || rr >= bh {
				continue
			}
			pv, err := ds.SamplePixel(ctx, c, rr)
			if err != nil || pv.Values == nil {
				continue
			}
			for k, b := range bands {
				got, want := r.At(px[0], px[1], k), pv.Values[b]
				if got != want && !(math.IsNaN(got) && math.IsNaN(want)) {
					t.Fatalf("window %+v band %d: pixel (%d, %d) = %v, SamplePixel(%d, %d) = %v", win, b, px[0], px[1], got, c, rr, want)
				}
			}
		}
	})
}

// saturateInt converts v to int, clamped to math.MinInt and math.MaxInt,
// so that on 32-bit platforms large inputs test the int boundaries.
func saturateInt(v int64) int {
	if int64(int(v)) == v {
		return int(v)
	}
	if v > 0 {
		return math.MaxInt
	}
	return math.MinInt
}

// windowBeyond reports whether win extends beyond a raster of w x h pixels,
// computed without overflow.
func windowBeyond(win Window, w, h int) bool {
	end := func(a, b int) *big.Int { return new(big.Int).Add(big.NewInt(int64(a)), big.NewInt(int64(b))) }
	return win.Col < 0 || win.Row < 0 ||
		end(win.Col, win.Width).Cmp(big.NewInt(int64(w))) > 0 ||
		end(win.Row, win.Height).Cmp(big.NewInt(int64(h))) > 0
}
