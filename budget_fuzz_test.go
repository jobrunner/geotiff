package geotiff

import (
	"bytes"
	"context"
	"errors"
	"os"
	"runtime/metrics"
	"testing"
	"time"
)

// heapAllocs returns the bytes allocated on the heap so far.
func heapAllocs() uint64 {
	s := []metrics.Sample{{Name: "/gc/heap/allocs:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64()
}

// FuzzBudget opens arbitrary files with small values for WithMaxBlockBytes
// and WithMaxOperationBytes, reads a pixel and a window of one band and
// checks that the budgets hold: a block larger than the block cap must not
// be decoded, a window whose output exceeds the operation budget must fail
// with ErrTooLarge, and the heap allocations of the reads must stay within
// a bound derived from the caps, so that a file cannot make the reader
// allocate far beyond them.
func FuzzBudget(f *testing.F) {
	for _, name := range []string{"byte_deflate_p2_tiled.tif", "int16_packbits_p1_strip.tif", "uint16_zstd_p1_tiled.tif",
		"float32_lzma_p2_strip.tif", "float32_lzw_p3_strip.tif", "uint32_bigendian_zstd_p2.tif", "cfloat32_bigendian_none_p1.tif",
		"int64_packbits_p1_tiled.tif", "rgb_byte_band_deflate_p2.tif", "rgb_jpeg_ycbcr_strip.tif", "rgb_webp_lossless.tif",
		"mask_internal.tif", "sparse_nodata.tif", "byte_nbits3.tif", "float16_deflate_p3.tif", "bigtiff_int16_lzw.tif"} {
		b, err := os.ReadFile("testdata/gdal/" + name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b, uint8(6), uint8(8), uint16(0), uint16(0), uint8(15))
		f.Add(b, uint8(0), uint8(11), uint16(30), uint16(20), uint8(7))
	}
	lerc, err := os.ReadFile("lerc/testdata/gdal/lerc_float32_with_mask.tif")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(lerc, uint8(4), uint8(6), uint16(1), uint16(2), uint8(3))
	// blockExp and opExp select caps of 1 KiB to 1 MiB and 1 KiB to 2 MiB;
	// the window of one band starts at (col, row) and has size%16+1 pixels
	// per side.
	f.Fuzz(func(t *testing.T, data []byte, blockExp, opExp uint8, col, row uint16, size uint8) {
		maxBlock := int64(1) << (10 + blockExp%11)
		maxOp := int64(1) << (10 + opExp%12)
		blockCap := min(maxBlock, maxOp)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		ds, err := Open(ctx, bytes.NewReader(data), int64(len(data)), WithCache(NewCache(1<<20)),
			WithMaxBlockBytes(maxBlock), WithMaxOperationBytes(maxOp))
		if err != nil {
			return
		}
		defer ds.Close()
		img := ds.Image()
		before := heapAllocs()

		// The first block of the image holds pixel (0, 0).
		bw, bh := img.BlockSize()
		spp := img.SamplesPerPixel()
		if img.PlanarConfiguration() == 2 {
			spp = 1
		}
		first := int64(bw) * int64(min(bh, img.Height())) * int64(spp) * int64(img.DataType().Size())
		if pv, err := ds.SamplePixel(ctx, 0, 0); err == nil && pv.Values != nil && first > blockCap {
			t.Fatalf("pixel (0, 0) read from a block of %d bytes, block cap %d", first, blockCap)
		}

		s := int(size)%16 + 1
		win := Window{Col: int(col) % ds.Width(), Row: int(row) % ds.Height(), Width: s, Height: s}
		r, err := ds.ReadWindow(ctx, win, Bands(0))
		out := int64(s) * int64(s) * int64(ds.DataType().Size())
		switch {
		case err == nil && int64(len(r.Data)) > maxOp:
			t.Fatalf("window output of %d bytes, operation budget %d", len(r.Data), maxOp)
		case err != nil && out > maxOp && !errors.Is(err, ErrTooLarge):
			t.Fatalf("window output of %d bytes, operation budget %d: %v, want ErrTooLarge", out, maxOp, err)
		}

		// A window of at most 16 x 16 pixels of one band touches at most
		// 16 block rows and 16 block columns of the image, and as many of
		// the alpha plane and the mask. Each block costs its decoded and
		// raw size, the stored bytes and the decoder scratch, all bounded
		// by the block cap.
		const blocks = 3 * 16 * 16
		if got, limit := heapAllocs()-before, uint64(blocks*4*blockCap+16<<20); got > limit {
			t.Fatalf("reads allocated %d bytes, limit %d (block cap %d, operation budget %d)", got, limit, blockCap, maxOp)
		}
	})
}
