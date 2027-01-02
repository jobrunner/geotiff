package geotiff

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/jobrunner/geotiff/codec"
)

// tiledSpec describes a synthetic little-endian classic TIFF with
// uncompressed 8-bit tiles.
type tiledSpec struct {
	w, h, tw, th, spp int
	planar            int  // 1 or 2
	sparse            bool // every tile sparse (offset and byte count 0)
	pix               func(x, y, s int) byte
	compression       uint16   // 0: none
	extraSamples      []uint16 // ExtraSamples tag, omitted when empty
	// encode, when set, turns the raw tile (plane p, tile tx, ty) into
	// the stored bytes.
	encode func(tx, ty, p int, raw []byte) []byte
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
				if s.encode != nil {
					tile = s.encode(tx, ty, p, tile)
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
	comp := uint64(s.compression)
	if comp == 0 {
		comp = 1
	}
	entries := []testEntry{
		{TagImageWidth, uint16(TypeLong), []uint64{uint64(s.w)}},
		{TagImageLength, uint16(TypeLong), []uint64{uint64(s.h)}},
		{TagBitsPerSample, uint16(TypeShort), rep(8)},
		{TagCompression, uint16(TypeShort), []uint64{comp}},
		{TagPhotometricInterpretation, uint16(TypeShort), []uint64{1}},
		{TagSamplesPerPixel, uint16(TypeShort), []uint64{uint64(s.spp)}},
		{TagPlanarConfiguration, uint16(TypeShort), []uint64{uint64(s.planar)}},
		{TagTileWidth, uint16(TypeLong), []uint64{uint64(s.tw)}},
		{TagTileLength, uint16(TypeLong), []uint64{uint64(s.th)}},
		{TagTileOffsets, uint16(TypeLong), offs},
		{TagTileByteCounts, uint16(TypeLong), cnts},
	}
	if len(s.extraSamples) > 0 {
		ex := make([]uint64, len(s.extraSamples))
		for i, v := range s.extraSamples {
			ex[i] = uint64(v)
		}
		entries = append(entries, testEntry{TagExtraSamples, uint16(TypeShort), ex})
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

// TestReadWindowBlockRows reads all 64 tiles of one plane at full
// resolution with a budget for the output plus about four block rows:
// several block rows are fetched per batch, but never more blocks than
// the budget holds.
func TestReadWindowBlockRows(t *testing.T) {
	const budget = 700_000 // output and index arrays take 532480 bytes
	data := buildTiled(t, tiledSpec{w: 512, h: 512, tw: 64, th: 64, spp: 2, planar: 2, pix: tiledPix})
	ds := openBuilt(t, data, WithCache(NewCache(0)), WithMaxOperationBytes(budget))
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
	cost, _ := blockCost(ds.Image(), 1)
	p := ds.pinnedPeak.Load()
	if p <= 8 || uint64(p)*cost > budget {
		t.Errorf("peak of %d pinned blocks of %d bytes, want more than one block row (8) within the budget of %d bytes", p, cost, budget)
	}
}

// TestReadWindowOverflow requests outputs whose byte size overflows 64 bits
// or exceeds the operation budget: ErrTooLarge, no panic, no allocation.
func TestReadWindowOverflow(t *testing.T) {
	data := buildTiled(t, tiledSpec{w: 16, h: 16, tw: 16, th: 16, spp: 8, planar: 1, pix: tiledPix})
	ds := openBuilt(t, data)
	// math.MaxInt32 rather than 1 << 31, which overflows int on 32-bit
	// platforms.
	for _, sz := range [][2]int{{math.MaxInt32, math.MaxInt32}, {math.MaxInt, math.MaxInt}, {math.MaxInt, 1}, {1 << 16, 1 << 16}} {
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

// gatedReader serves a file from memory. Reads at offsets in [lo, hi)
// (the tile data) count as block reads: each waits until want of them are
// in flight at the same time, or until wait passes, and sleeps delay.
type gatedReader struct {
	r        *bytes.Reader
	lo, hi   int64
	want     int
	wait     time.Duration
	delay    time.Duration
	mu       sync.Mutex
	inflight int
	peak     int
	full     chan struct{}
}

func (g *gatedReader) ReadAt(p []byte, off int64) (int, error) {
	if off >= g.lo && off < g.hi {
		g.mu.Lock()
		g.inflight++
		g.peak = max(g.peak, g.inflight)
		if g.full != nil && g.inflight >= g.want {
			select {
			case <-g.full:
			default:
				close(g.full)
			}
		}
		full := g.full
		g.mu.Unlock()
		if full != nil {
			select {
			case <-full:
			case <-time.After(g.wait):
			}
		}
		time.Sleep(g.delay)
		g.mu.Lock()
		g.inflight--
		g.mu.Unlock()
	}
	return g.r.ReadAt(p, off)
}

// tallTiled is a 16 pixel wide image of rows block rows of 16x16 tiles.
// It returns the file and the end of the tile data.
func tallTiled(t testing.TB, tile, rows int) ([]byte, int64) {
	data := buildTiled(t, tiledSpec{w: tile, h: tile * rows, tw: tile, th: tile, spp: 1, planar: 1, pix: tiledPix})
	return data, int64(8 + tile*tile*rows)
}

// TestReadWindowBatchesBlockRows reads a window over four block rows of a
// single tile column. Within the budget all four blocks must be requested
// in one parallel wave, not one block row after the other: every block
// read waits until all four are in flight (or gives up after a second,
// which the test reports as serialized prefetching).
func TestReadWindowBatchesBlockRows(t *testing.T) {
	data, end := tallTiled(t, 16, 4)
	g := &gatedReader{r: bytes.NewReader(data), lo: 8, hi: end, want: 4, wait: time.Second, full: make(chan struct{})}
	ds, err := Open(bg, g, int64(len(data)), WithCache(NewCache(0)))
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	r, err := ds.ReadWindow(bg, Window{Width: 16, Height: 64})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := r.At(3, 50, 0), float64(tiledPix(3, 50, 0)); got != want {
		t.Fatalf("pixel (3, 50) = %v, want %v", got, want)
	}
	if g.peak != 4 {
		t.Errorf("at most %d block reads in flight, want all 4 block rows in one wave", g.peak)
	}
}

// BenchmarkReadWindowLatency reads 16 block rows of one tile column from a
// source with 1 ms latency per block read, like a remote file.
func BenchmarkReadWindowLatency(b *testing.B) {
	data, end := tallTiled(b, 64, 16)
	g := &gatedReader{r: bytes.NewReader(data), lo: 8, hi: end, delay: time.Millisecond}
	ds, err := Open(bg, g, int64(len(data)), WithCache(NewCache(0)))
	if err != nil {
		b.Fatal(err)
	}
	defer ds.Close()
	win := Window{Width: 64, Height: 64 * 16}
	warmUp(b, func() error {
		_, err := ds.ReadWindow(bg, win)
		return err
	})
	b.ReportAllocs()
	for b.Loop() {
		if _, err := ds.ReadWindow(bg, win); err != nil {
			b.Fatal(err)
		}
	}
}

// testValidityCodec is a compression value private to the tests: tiles are
// stored raw behind a (tx, ty, plane) prefix, and the decoder reports the
// validity bitmap that invalid(plane, x, y) describes, like LERC does.
const testValidityCodec = 65000

type validityCodec struct {
	invalid func(p, x, y int) bool
	mu      sync.Mutex
	decodes map[[2]int]int // (plane, tx) -> decodes
}

func (c *validityCodec) register() {
	codec.Register(testValidityCodec, func(dst, src []byte, p *codec.Params) error {
		tx, ty, plane := int(src[0]), int(src[1]), int(src[2])
		copy(dst, src[3:])
		c.mu.Lock()
		c.decodes[[2]int{plane, tx}]++
		c.mu.Unlock()
		valid := make([]uint64, (p.Width*p.Height+63)/64)
		any := false
		for i := 0; i < p.Width*p.Height; i++ {
			if c.invalid(plane, tx*p.Width+i%p.Width, ty*p.Height+i/p.Width) {
				any = true
			} else {
				valid[i>>6] |= 1 << (i & 63)
			}
		}
		if any {
			p.Valid = valid
		}
		return nil
	})
}

func prefixTile(tx, ty, p int, raw []byte) []byte {
	return append([]byte{byte(tx), byte(ty), byte(p)}, raw...)
}

// TestReadWindowGroupsWithBitmaps reads 4x4 planar tiles of 16x16 pixels
// with budgets that force one tile column per group or one block row per
// batch. Codec validity bitmaps appear only in later tile columns, so the
// mask is allocated lazily; unselected planes are fetched only for pixels
// the selected planes mark invalid, memoized or not depending on the
// budget; and the alpha plane decides the mask when not selected.
func TestReadWindowGroupsWithBitmaps(t *testing.T) {
	inv := func(p, x, y int) bool {
		tx := x / 16
		switch p {
		case 0:
			return tx >= 2 && (x+y)%3 == 0
		case 1:
			return tx == 3 && x%2 == 0
		default:
			return tx >= 2 && x%2 == 0
		}
	}
	pix := func(x, y, s int) byte {
		if s == 2 {
			if y%5 == 0 {
				return 0
			}
			return 200
		}
		return tiledPix(x, y, s)
	}
	// Output 64x64 with one band: 4096 samples, 4096 mask bytes and 1024
	// bytes of index arrays; a decoded tile counts 352 bytes.
	const fixed, tile = 9216, 352
	cases := []struct {
		name   string
		spp    int
		band   int
		budget int64
		// unselected[tx] reports whether tile column tx needs another plane.
		unselected func(tx int) bool
	}{
		{"lazy mask, no memo", 2, 1, fixed + tile + 100, func(tx int) bool { return tx == 3 }},
		{"lazy mask, memo", 2, 1, fixed + 4*tile + 100, func(tx int) bool { return tx == 3 }},
		{"band 0, no memo", 2, 0, fixed + tile + 100, func(tx int) bool { return tx >= 2 }},
		{"alpha, one column", 3, 0, fixed + 2*tile + 100, func(tx int) bool { return tx >= 2 }},
		{"alpha, memo", 3, 0, fixed + 12*tile + 100, func(tx int) bool { return tx >= 2 }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			vc := &validityCodec{invalid: inv, decodes: map[[2]int]int{}}
			vc.register()
			spec := tiledSpec{w: 64, h: 64, tw: 16, th: 16, spp: c.spp, planar: 2, pix: pix,
				compression: testValidityCodec, encode: prefixTile}
			if c.spp == 3 {
				spec.extraSamples = []uint16{2}
			}
			ds := openBuilt(t, buildTiled(t, spec), WithCache(NewCache(0)), WithMaxOperationBytes(c.budget))
			r, err := ds.ReadWindow(bg, Window{Width: 64, Height: 64}, Bands(c.band))
			if err != nil {
				t.Fatal(err)
			}
			if r.Mask == nil {
				t.Fatal("Mask is nil")
			}
			for y := 0; y < 64; y++ {
				for x := 0; x < 64; x++ {
					if got, want := r.At(x, y, 0), float64(pix(x, y, c.band)); got != want {
						t.Fatalf("pixel (%d, %d) = %v, want %v", x, y, got, want)
					}
					all := true
					for p := 0; p < c.spp; p++ {
						all = all && inv(p, x, y)
					}
					want := byte(255)
					if all || (c.spp == 3 && pix(x, y, 2) == 0) {
						want = 0
					}
					if got := r.Mask[y*64+x]; got != want {
						t.Fatalf("mask (%d, %d) = %d, want %d", x, y, got, want)
					}
				}
			}
			for p := 0; p < c.spp; p++ {
				if p == c.band || (c.spp == 3 && p == 2) {
					continue
				}
				for tx := 0; tx < 4; tx++ {
					if n := vc.decodes[[2]int{p, tx}]; (n > 0) != c.unselected(tx) {
						t.Errorf("unselected plane %d, tile column %d: %d decodes", p, tx, n)
					}
				}
			}
		})
	}
}

// TestReadWindowOutsideMask reads windows that extend beyond a raster
// without internal mask, alpha band or nodata value: the outside pixels
// read as 0 like valid zeros, so only the mask tells them apart.
func TestReadWindowOutsideMask(t *testing.T) {
	ds := openBuilt(t, buildTIFF(t, testIFD{w: 4, h: 3, spp: 1, bits: 8, photometric: 1, fill: 0}))
	cases := []struct {
		name string
		win  Window
		// inside reports whether output pixel (x, y) lies in the raster.
		inside func(x, y int) bool
	}{
		{"left edge", Window{Col: -1, Width: 3, Height: 2}, func(x, _ int) bool { return x >= 1 }},
		{"top edge", Window{Row: -2, Width: 4, Height: 3}, func(_, y int) bool { return y >= 2 }},
		{"bottom right", Window{Col: 2, Row: 1, Width: 4, Height: 4}, func(x, y int) bool { return x < 2 && y < 2 }},
		{"all outside", Window{Col: 10, Width: 2, Height: 2}, func(_, _ int) bool { return false }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, err := ds.ReadWindow(bg, c.win)
			if err != nil {
				t.Fatal(err)
			}
			if r.Mask == nil {
				t.Fatal("Mask is nil")
			}
			for y := 0; y < r.Height; y++ {
				for x := 0; x < r.Width; x++ {
					want := byte(0)
					if c.inside(x, y) {
						want = 255
					}
					if got := r.Mask[y*r.Width+x]; got != want {
						t.Errorf("mask (%d, %d) = %d, want %d", x, y, got, want)
					}
					if got := r.At(x, y, 0); got != 0 {
						t.Errorf("pixel (%d, %d) = %v, want 0", x, y, got)
					}
				}
			}
		})
	}
	// Windows inside the raster keep Mask nil.
	r, err := ds.ReadWindow(bg, Window{Width: 4, Height: 3})
	if err != nil {
		t.Fatal(err)
	}
	if r.Mask != nil {
		t.Errorf("inside window: Mask %v, want nil", r.Mask)
	}
}

// TestReadWindowOutsideMaskLazyBitmap combines a window beyond the raster
// with codec validity bitmaps that appear only in a later group: the mask
// allocated for the outside pixels takes the bitmap's invalid pixels, and
// the outside pixels stay 0.
func TestReadWindowOutsideMaskLazyBitmap(t *testing.T) {
	inv := func(p, x, y int) bool { return x >= 48 && (x+y)%2 == 0 }
	vc := &validityCodec{invalid: inv, decodes: map[[2]int]int{}}
	vc.register()
	spec := tiledSpec{w: 64, h: 64, tw: 16, th: 16, spp: 1, planar: 1, pix: tiledPix,
		compression: testValidityCodec, encode: prefixTile}
	// Output 72x64 with one band; a budget for the output plus one tile
	// forces one tile column per group.
	ds := openBuilt(t, buildTiled(t, spec), WithCache(NewCache(0)), WithMaxOperationBytes(2*72*64+8*(72+64)+352+100))
	r, err := ds.ReadWindow(bg, Window{Col: -8, Width: 72, Height: 64})
	if err != nil {
		t.Fatal(err)
	}
	if r.Mask == nil {
		t.Fatal("Mask is nil")
	}
	for y := 0; y < 64; y++ {
		for x := 0; x < 72; x++ {
			c := x - 8
			want := byte(255)
			if c < 0 || inv(0, c, y) {
				want = 0
			}
			if got := r.Mask[y*72+x]; got != want {
				t.Fatalf("mask (%d, %d) = %d, want %d", x, y, got, want)
			}
		}
	}
}
