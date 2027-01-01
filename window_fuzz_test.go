package geotiff

import (
	"bytes"
	"context"
	"errors"
	"math"
	"math/big"
	"os"
	"testing"
	"time"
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
		if int64(int(col)) != col || int64(int(row)) != row || int64(int(width)) != width || int64(int(height)) != height {
			return // not representable as int on 32-bit platforms
		}
		ds := datasets[int(file)%len(datasets)]
		win := Window{Col: int(col), Row: int(row), Width: int(width), Height: int(height)}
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
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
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
		// Without resampling, output pixel (0, 0) of the full resolution
		// image is source pixel (Col, Row).
		if !native && overview <= 0 && r.Width == win.Width && r.Height == win.Height &&
			win.Col >= 0 && win.Row >= 0 && win.Col < bw && win.Row < bh {
			pv, err := ds.SamplePixel(ctx, win.Col, win.Row)
			if err != nil || pv.Values == nil {
				return
			}
			for k, b := range bands {
				got, want := r.At(0, 0, k), pv.Values[b]
				if got != want && !(math.IsNaN(got) && math.IsNaN(want)) {
					t.Fatalf("window %+v band %d: pixel (0, 0) = %v, SamplePixel(%d, %d) = %v", win, b, got, win.Col, win.Row, want)
				}
			}
		}
	})
}

// windowBeyond reports whether win extends beyond a raster of w x h pixels,
// computed without overflow.
func windowBeyond(win Window, w, h int) bool {
	end := func(a, b int) *big.Int { return new(big.Int).Add(big.NewInt(int64(a)), big.NewInt(int64(b))) }
	return win.Col < 0 || win.Row < 0 ||
		end(win.Col, win.Width).Cmp(big.NewInt(int64(w))) > 0 ||
		end(win.Row, win.Height).Cmp(big.NewInt(int64(h))) > 0
}
