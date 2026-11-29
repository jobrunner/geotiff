package geotiff

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"testing"
)

// tiledSpec describes a synthetic little-endian classic TIFF with
// uncompressed 8-bit tiles.
type tiledSpec struct {
	w, h, tw, th, spp int
	planar            int  // 1 or 2
	sparse            bool // every tile sparse (offset and byte count 0)
	pix               func(x, y, s int) byte
}

// buildTiled writes the tiles, then the out of line tag values, then the
// directory.
func buildTiled(t testing.TB, s tiledSpec) []byte {
	t.Helper()
	le := binary.LittleEndian
	buf := &bytes.Buffer{}
	buf.Write([]byte{'I', 'I', 42, 0, 0, 0, 0, 0})
	across, down := (s.w+s.tw-1)/s.tw, (s.h+s.th-1)/s.th
	planes, tspp := 1, s.spp
	if s.planar == 2 {
		planes, tspp = s.spp, 1
	}
	var offs, cnts []uint64
	for p := 0; p < planes; p++ {
		for ty := 0; ty < down; ty++ {
			for tx := 0; tx < across; tx++ {
				if s.sparse {
					offs, cnts = append(offs, 0), append(cnts, 0)
					continue
				}
				offs = append(offs, uint64(buf.Len()))
				tile := make([]byte, s.tw*s.th*tspp)
				for y := 0; y < s.th; y++ {
					for x := 0; x < s.tw; x++ {
						for k := 0; k < tspp; k++ {
							band := k
							if s.planar == 2 {
								band = p
							}
							tile[(y*s.tw+x)*tspp+k] = s.pix(tx*s.tw+x, ty*s.th+y, band)
						}
					}
				}
				buf.Write(tile)
				cnts = append(cnts, uint64(len(tile)))
			}
		}
	}
	rep := func(v uint64) []uint64 {
		out := make([]uint64, s.spp)
		for i := range out {
			out[i] = v
		}
		return out
	}
	entries := []testEntry{
		{TagImageWidth, uint16(TypeLong), []uint64{uint64(s.w)}},
		{TagImageLength, uint16(TypeLong), []uint64{uint64(s.h)}},
		{TagBitsPerSample, uint16(TypeShort), rep(8)},
		{TagCompression, uint16(TypeShort), []uint64{1}},
		{TagPhotometricInterpretation, uint16(TypeShort), []uint64{1}},
		{TagSamplesPerPixel, uint16(TypeShort), []uint64{uint64(s.spp)}},
		{TagPlanarConfiguration, uint16(TypeShort), []uint64{uint64(s.planar)}},
		{TagTileWidth, uint16(TypeLong), []uint64{uint64(s.tw)}},
		{TagTileLength, uint16(TypeLong), []uint64{uint64(s.th)}},
		{TagTileOffsets, uint16(TypeLong), offs},
		{TagTileByteCounts, uint16(TypeLong), cnts},
	}
	ext := make([]uint32, len(entries))
	vals := make([][]byte, len(entries))
	for i, e := range entries {
		var b []byte
		for _, v := range e.vals {
			if e.typ == uint16(TypeShort) {
				b = le.AppendUint16(b, uint16(v))
			} else {
				b = le.AppendUint32(b, uint32(v))
			}
		}
		vals[i] = b
		if len(b) > 4 {
			align(buf)
			ext[i] = uint32(buf.Len())
			buf.Write(b)
		}
	}
	align(buf)
	ifdOff := buf.Len()
	buf.Write(le.AppendUint16(nil, uint16(len(entries))))
	for i, e := range entries {
		var ent [12]byte
		le.PutUint16(ent[0:], e.id)
		le.PutUint16(ent[2:], e.typ)
		le.PutUint32(ent[4:], uint32(len(e.vals)))
		if len(vals[i]) > 4 {
			le.PutUint32(ent[8:], ext[i])
		} else {
			copy(ent[8:], vals[i])
		}
		buf.Write(ent[:])
	}
	buf.Write([]byte{0, 0, 0, 0})
	data := buf.Bytes()
	le.PutUint32(data[4:], uint32(ifdOff))
	return data
}

func tiledPix(x, y, s int) byte { return byte((x*7 + y*13 + s*31) % 251) }

// TestReadWindowBudget reads a window over 8x8 tiles through a cache that
// holds a single tile and an operation budget of four tiles. ReadWindow
// must succeed, return the right pixels and never pin more than one block
// row (here: not more than the budget allows).
func TestReadWindowBudget(t *testing.T) {
	const tile = 64 * 64
	data := buildTiled(t, tiledSpec{w: 512, h: 512, tw: 64, th: 64, spp: 1, planar: 1, pix: tiledPix})
	ds := openBuilt(t, data, WithCache(NewCache(4*(tile+64))), WithMaxOperationBytes(4*tile))
	r, err := ds.ReadWindow(bg, Window{Width: 512, Height: 512}, OutputSize(16, 16))
	if err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			sx, sy := x*32+16, y*32+16
			if got, want := r.At(x, y, 0), float64(tiledPix(sx, sy, 0)); got != want {
				t.Fatalf("pixel (%d, %d) = %v, want %v", x, y, got, want)
			}
		}
	}
	if p := ds.pinnedPeak.Load(); p < 1 || p > 4 {
		t.Errorf("peak of %d pinned blocks, want 1 to 4 (budget of 4 tiles, block row of 8)", p)
	}
}

// TestReadWindowBlockRows reads all 64 tiles at full resolution with the
// default budget: at most one block row (8 tiles) may be held at a time.
func TestReadWindowBlockRows(t *testing.T) {
	data := buildTiled(t, tiledSpec{w: 512, h: 512, tw: 64, th: 64, spp: 2, planar: 2, pix: tiledPix})
	ds := openBuilt(t, data, WithCache(NewCache(0)))
	r, err := ds.ReadWindow(bg, Window{Width: 512, Height: 512}, Bands(1))
	if err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 512; y += 7 {
		for x := 0; x < 512; x += 5 {
			if got, want := r.At(x, y, 0), float64(tiledPix(x, y, 1)); got != want {
				t.Fatalf("pixel (%d, %d) = %v, want %v", x, y, got, want)
			}
		}
	}
	if p := ds.pinnedPeak.Load(); p < 1 || p > 8 {
		t.Errorf("peak of %d pinned blocks, want at most one block row (8)", p)
	}
}

// TestReadWindowOverflow requests outputs whose byte size overflows 64 bits
// or exceeds the operation budget: ErrTooLarge, no panic, no allocation.
func TestReadWindowOverflow(t *testing.T) {
	data := buildTiled(t, tiledSpec{w: 16, h: 16, tw: 16, th: 16, spp: 8, planar: 1, pix: tiledPix})
	ds := openBuilt(t, data)
	for _, sz := range [][2]int{{1 << 31, 1 << 31}, {math.MaxInt, math.MaxInt}, {math.MaxInt, 1}, {1 << 16, 1 << 16}} {
		_, err := ds.ReadWindow(bg, Window{Width: 16, Height: 16}, OutputSize(sz[0], sz[1]))
		if !errors.Is(err, ErrTooLarge) {
			t.Errorf("OutputSize(%d, %d): error %v, want ErrTooLarge", sz[0], sz[1], err)
		}
	}
	// A budget below a single block cannot be met.
	small := openBuilt(t, data, WithMaxOperationBytes(1024))
	if _, err := small.ReadWindow(bg, Window{Width: 16, Height: 16}, OutputSize(2, 2)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("budget below one block: error %v, want ErrTooLarge", err)
	}
}
