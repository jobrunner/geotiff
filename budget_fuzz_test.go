package geotiff

import (
	"bytes"
	"errors"
	"os"
	"runtime/metrics"
	"testing"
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
		ctx, done := fuzzContext(t)
		defer done()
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

		// The reads may allocate, per block they touch, its decoded and raw
		// size, the stored bytes and the decoder scratch, each bounded by
		// the block cap, plus a fixed allowance for decoder state and
		// pools. Open is not measured: its tag values have their own
		// budget (see WithMaxOperationBytes), which the caps do not set.
		blocks := budgetBlocks(ds, win)
		if got, limit := heapAllocs()-before, uint64(blocks)*4*uint64(blockCap)+budgetAllowance; got > limit {
			t.Fatalf("reads allocated %d bytes, limit %d (%d blocks, block cap %d, operation budget %d)", got, limit, blocks, blockCap, maxOp)
		}
	})
}

// budgetAllowance is the allocation allowance of FuzzBudget that does not
// depend on the number of blocks: decoder state such as the zstd and LZMA
// decoders and the pools of package codec.
const budgetAllowance = 4 << 20

// budgetBlocks returns the number of blocks FuzzBudget's reads touch at
// most: the blocks of pixel (0, 0) in every plane, and the blocks of band 0
// that win covers, with those of the alpha plane and of the mask.
func budgetBlocks(ds *Dataset, win Window) int64 {
	img := ds.Image()
	planes := int64(1)
	if img.PlanarConfiguration() == 2 {
		planes = int64(img.SamplesPerPixel())
	}
	winPlanes := int64(1)
	if img.PlanarConfiguration() == 2 && ds.AlphaBand() > 0 {
		winPlanes = 2
	}
	n := planes + winPlanes*windowBlocks(img, win)
	if m := ds.Mask(); m != nil {
		n += 1 + windowBlocks(m, win)
	}
	return n
}

// windowBlocks returns the number of blocks of img that win covers, for an
// image of the size of the full resolution image.
func windowBlocks(img *Image, win Window) int64 {
	bw, bh := img.BlockSize()
	if bw <= 0 || bh <= 0 {
		return 0
	}
	lastCol := min(win.Col+win.Width, img.Width()) - 1
	lastRow := min(win.Row+win.Height, img.Height()) - 1
	if lastCol < win.Col || lastRow < win.Row {
		return 0
	}
	return int64(lastCol/bw-win.Col/bw+1) * int64(lastRow/bh-win.Row/bh+1)
}
