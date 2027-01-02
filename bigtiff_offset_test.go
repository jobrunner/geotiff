package geotiff

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// sparseRecipe is testdata/gdal/bigtiff_offset_4gib.json, which
// testdata/gen.py writes: how to turn each committed template into a
// BigTIFF whose last tile lies beyond 4 GiB, and GDAL's pixel hash of
// that file.
type sparseRecipe struct {
	Shift int64 `json:"shift"`
	Cases []struct {
		Template  string `json:"template"`
		ByteOrder string `json:"byte_order"`
		Split     int64  `json:"split"`
		Size      int64  `json:"size"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		Type      string `json:"type"`
		SHA256    string `json:"sha256"`
	} `json:"cases"`
}

// sparseBigTIFF is the file of gen.py --sparse-bigtiff as an io.ReaderAt,
// without writing 4 GiB to a file system that has no sparse files: the
// template up to split at offset 0, zeros up to split + shift, then the
// rest of the template (the data of the last tile). holeReads counts the
// reads that start inside the zeros.
type sparseBigTIFF struct {
	template           []byte
	split, shift, size int64
	holeReads          atomic.Int64
}

func (s *sparseBigTIFF) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("sparseBigTIFF: negative offset")
	}
	if off >= s.split && off < s.split+s.shift {
		s.holeReads.Add(1)
	}
	n := 0
	for n < len(p) && off+int64(n) < s.size {
		o := off + int64(n)
		switch {
		case o < s.split:
			n += copy(p[n:], s.template[o:s.split])
		case o < s.split+s.shift:
			k := int(min(int64(len(p)-n), s.split+s.shift-o))
			clear(p[n : n+k])
			n += k
		default:
			n += copy(p[n:], s.template[s.split+o-s.split-s.shift:])
		}
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// TestBigTIFFOffsetAbove4GiB reads BigTIFFs in both byte orders whose
// second tile starts beyond 4 GiB and compares the pixels with GDAL's
// decoding of the same files (CI-008). A reader that cuts offsets to 32
// bits reads the zeros at split instead of the tile, so no read may start
// inside them.
func TestBigTIFFOffsetAbove4GiB(t *testing.T) {
	b, err := os.ReadFile("testdata/gdal/bigtiff_offset_4gib.json")
	if err != nil {
		t.Fatal(err)
	}
	var recipe sparseRecipe
	if err := json.Unmarshal(b, &recipe); err != nil {
		t.Fatal(err)
	}
	if recipe.Shift != 1<<32 || len(recipe.Cases) != 2 {
		t.Fatalf("recipe with shift %d and %d cases, want 1 << 32 and 2", recipe.Shift, len(recipe.Cases))
	}
	for _, c := range recipe.Cases {
		t.Run(c.ByteOrder, func(t *testing.T) {
			template, err := os.ReadFile(filepath.Join("testdata/gdal", c.Template))
			if err != nil {
				t.Fatal(err)
			}
			if c.Split < 0 || c.Split > int64(len(template)) || c.Size != recipe.Shift+int64(len(template)) {
				t.Fatalf("inconsistent recipe: split %d, size %d for a template of %d bytes", c.Split, c.Size, len(template))
			}
			f := &sparseBigTIFF{template: template, split: c.Split, shift: recipe.Shift, size: c.Size}
			ds, err := Open(bg, f, c.Size)
			if err != nil {
				t.Fatal(err)
			}
			defer ds.Close()
			// GDAL's UInt16 is Uint16 here.
			if ds.Width() != c.Width || ds.Height() != c.Height || c.Type != "UInt16" || ds.Image().DataType() != Uint16 {
				t.Fatalf("%d x %d %s, want %d x %d %s", ds.Width(), ds.Height(), ds.Image().DataType(), c.Width, c.Height, c.Type)
			}
			across, down := ds.Image().BlockCount()
			off, _, err := ds.Image().BlockLocation(bg, across*down-1)
			if err != nil {
				t.Fatal(err)
			}
			if want := uint64(c.Split + recipe.Shift); off != want || off <= 1<<32 {
				t.Fatalf("last tile at offset %d, want %d beyond 4 GiB", off, want)
			}
			sum := sha256.Sum256(bandSequential(readAll(t, ds), false))
			if got := hex.EncodeToString(sum[:]); got != c.SHA256 {
				t.Errorf("pixel sha256 %s, want %s (GDAL)", got, c.SHA256)
			}
			if n := f.holeReads.Load(); n != 0 {
				t.Errorf("%d reads started inside the zeros between split and split + 4 GiB, want none", n)
			}
		})
	}
}

// tileCountTIFF returns a classic little-endian TIFF of w x h pixels with
// spp 8-bit samples in tiles of tw x th pixels. Only the first tile (of the
// first plane, for a planar-separate image) is stored, filled with 0x5a;
// the TileOffsets and TileByteCounts arrays hold that single entry, so
// every other tile reads as sparse, as libtiff pads short arrays. The image
// sizes are int64, so that the cases compile on 32-bit platforms.
func tileCountTIFF(w, h, tw, th int64, spp, planar uint16) []byte {
	le := binary.LittleEndian
	tileBytes := tw * th
	if planar == 1 {
		tileBytes *= int64(spp)
	}
	type entry struct {
		id, typ uint16
		val     uint32
	}
	entries := []entry{
		{TagImageWidth, 4, uint32(w)},
		{TagImageLength, 4, uint32(h)},
		{TagBitsPerSample, 3, 8},
		{TagCompression, 3, 1},
		{TagPhotometricInterpretation, 3, 1},
		{TagSamplesPerPixel, 3, uint32(spp)},
		{TagPlanarConfiguration, 3, uint32(planar)},
		{TagTileWidth, 4, uint32(tw)},
		{TagTileLength, 4, uint32(th)},
		{TagTileOffsets, 4, 0}, // patched below
		{TagTileByteCounts, 4, uint32(tileBytes)},
	}
	buf := &bytes.Buffer{}
	buf.Write([]byte{'I', 'I', 42, 0, 8, 0, 0, 0})
	_ = binary.Write(buf, le, uint16(len(entries)))
	dataOff := uint32(8 + 2 + 12*len(entries) + 4)
	for _, e := range entries {
		if e.id == TagTileOffsets {
			e.val = dataOff
		}
		_ = binary.Write(buf, le, e.id)
		_ = binary.Write(buf, le, e.typ)
		_ = binary.Write(buf, le, uint32(1))
		if e.typ == 3 {
			_ = binary.Write(buf, le, uint16(e.val))
			_ = binary.Write(buf, le, uint16(0))
		} else {
			_ = binary.Write(buf, le, e.val)
		}
	}
	_ = binary.Write(buf, le, uint32(0)) // no next IFD
	buf.Write(bytes.Repeat([]byte{0x5a}, int(tileBytes)))
	return buf.Bytes()
}

// TestTileCountNearMaxInt32 opens images whose block count lies near or
// above math.MaxInt32, where the product of tiles across and down (times
// the planes of a planar-separate image) overflows int on 32-bit
// platforms, and near math.MaxInt64, and reads the first and the last
// pixel (CI-008). Open fails with ErrTooLarge exactly when the block count
// exceeds math.MaxInt of the platform; otherwise every read returns the
// correct value from the right tile. Test (linux/386) and the s390x run
// execute it with a 32-bit and a big-endian int.
func TestTileCountNearMaxInt32(t *testing.T) {
	const maxInt32 = int64(math.MaxInt32)
	for _, c := range []struct {
		w, h, tw, th int64
		spp, planar  uint16
	}{
		{maxInt32, 1, 1, 1, 1, 1},              // math.MaxInt32 tiles
		{maxInt32, 2, 1, 1, 1, 1},              // 2 * math.MaxInt32 tiles
		{1 << 16, 1 << 15, 1, 1, 1, 1},         // 1 << 31 tiles
		{1 << 16, 1<<15 - 1, 1, 1, 1, 1},       // just below 1 << 31
		{maxInt32, maxInt32, 1, 1, 1, 1},       // about 1 << 62 tiles
		{maxInt32, maxInt32, 16, 16, 1, 1},     // about 1 << 54 tiles
		{1 << 16, 1 << 14, 1, 1, 2, 2},         // 1 << 30 tiles in each of two planes
		{1 << 16, 1 << 15, 1, 1, 3, 2},         // 1 << 31 tiles in each of three planes
		{maxInt32, maxInt32, 1 << 20, 1, 1, 1}, // 2048 tiles across, math.MaxInt32 down
		// 218934409 * 859764727 * 49 is math.MaxInt64 exactly.
		{218934409, 859764727, 1, 1, 49, 2},
		{218934409, 859764727, 1, 1, 50, 2},    // just above math.MaxInt64
		{maxInt32, maxInt32, 1, 1, 1 << 15, 2}, // about 1 << 77 tiles, beyond 64 bits
	} {
		name := fmt.Sprintf("%dx%d_tile%dx%d_spp%d_planar%d", c.w, c.h, c.tw, c.th, c.spp, c.planar)
		t.Run(name, func(t *testing.T) {
			blocks := new(big.Int).Mul(big.NewInt((c.w+c.tw-1)/c.tw), big.NewInt((c.h+c.th-1)/c.th))
			if c.planar == 2 {
				blocks.Mul(blocks, big.NewInt(int64(c.spp)))
			}
			tooLarge := blocks.Cmp(big.NewInt(int64(math.MaxInt))) > 0
			data := tileCountTIFF(c.w, c.h, c.tw, c.th, c.spp, c.planar)
			ds, err := Open(bg, bytes.NewReader(data), int64(len(data)))
			switch {
			case tooLarge && !errors.Is(err, ErrTooLarge):
				t.Fatalf("Open with %v blocks: %v, want ErrTooLarge", blocks, err)
			case tooLarge:
				return
			case err != nil:
				t.Fatalf("Open with %v blocks: %v", blocks, err)
			}
			defer ds.Close()
			if int64(ds.Width()) != c.w || int64(ds.Height()) != c.h {
				t.Fatalf("size %d x %d, want %d x %d", ds.Width(), ds.Height(), c.w, c.h)
			}
			// The first pixel lies in the stored tile, the last one in a
			// sparse tile, which reads as zero, and so do the other
			// planes of a planar-separate image.
			last := [2]int{int(c.w - 1), int(c.h - 1)}
			want := func(col, row, band int) float64 {
				if col == 0 && row == 0 && (c.planar == 1 || band == 0) {
					return 0x5a
				}
				return 0
			}
			for _, p := range [][2]int{{0, 0}, last} {
				s, err := ds.SamplePixel(bg, p[0], p[1])
				if err != nil {
					t.Fatalf("SamplePixel(%d, %d): %v", p[0], p[1], err)
				}
				if len(s.Values) != int(c.spp) {
					t.Fatalf("SamplePixel(%d, %d): %d values, want %d", p[0], p[1], len(s.Values), c.spp)
				}
				for b, v := range s.Values {
					if w := want(p[0], p[1], b); v != w {
						t.Errorf("SamplePixel(%d, %d) band %d = %v, want %v", p[0], p[1], b, v, w)
					}
				}
			}
			for _, win := range []Window{{Width: 1, Height: 1}, {Col: last[0], Row: last[1], Width: 1, Height: 1}} {
				r, err := ds.ReadWindow(bg, win)
				if err != nil {
					t.Fatalf("ReadWindow(%+v): %v", win, err)
				}
				for b := range int(c.spp) {
					if w := want(win.Col, win.Row, b); r.At(0, 0, b) != w {
						t.Errorf("ReadWindow(%+v) band %d = %v, want %v", win, b, r.At(0, 0, b), w)
					}
				}
			}
		})
	}
}

// TestPrefetchMaskWithoutMask asks prefetchOne for a mask block (a negative
// key) of a dataset without a mask: ErrFormat.
func TestPrefetchMaskWithoutMask(t *testing.T) {
	ds := openTest(t, "byte_none_p1_tiled.tif")
	if ds.mask != nil {
		t.Fatal("byte_none_p1_tiled.tif has a mask")
	}
	if _, err := ds.prefetchOne(bg, ds.main, -1); !errors.Is(err, ErrFormat) {
		t.Fatalf("mask block without a mask: error %v, want ErrFormat", err)
	}
}
