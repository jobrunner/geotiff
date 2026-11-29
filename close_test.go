package geotiff

import (
	"bytes"
	"encoding/binary"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// gateReader blocks reads at or beyond off, once armed, until release is
// closed. The first blocked read closes blocked.
type gateReader struct {
	r       *bytes.Reader
	off     int64
	armed   atomic.Bool
	once    sync.Once
	blocked chan struct{}
	release chan struct{}
}

func newGateReader(data []byte, off int64) *gateReader {
	return &gateReader{r: bytes.NewReader(data), off: off, blocked: make(chan struct{}), release: make(chan struct{})}
}

func (g *gateReader) ReadAt(p []byte, off int64) (int, error) {
	if g.armed.Load() && off+int64(len(p)) > g.off {
		g.once.Do(func() { close(g.blocked) })
		<-g.release
	}
	return g.r.ReadAt(p, off)
}

// closeDuringLoad starts a SamplePixel call whose read blocks in g, closes
// the dataset while the read is blocked, releases it and returns the number
// of cache entries left afterwards.
func closeDuringLoad(t *testing.T, data []byte, g *gateReader) int {
	t.Helper()
	c := NewCache(1 << 20)
	ds, err := Open(bg, g, int64(len(data)), WithCache(c))
	if err != nil {
		t.Fatal(err)
	}
	g.armed.Store(true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = ds.SamplePixel(bg, 0, 0)
	}()
	select {
	case <-g.blocked:
	case <-time.After(10 * time.Second):
		t.Fatal("read did not reach the reader")
	}
	closed := make(chan error, 1)
	go func() { closed <- ds.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close blocks on an in-flight decode")
	}
	close(g.release)
	<-done
	if err := ds.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	return c.Stats().Entries
}

// A decode that finishes after Close does not put its block into the
// cache.
func TestDecodeAfterClose(t *testing.T) {
	data := buildTIFF(t, testIFD{w: 16, h: 16, spp: 1, bits: 8, photometric: 1, fill: 3})
	// The pixel data is the first thing after the header.
	if n := closeDuringLoad(t, data, newGateReader(data, 8)); n != 0 {
		t.Fatalf("%d cache entries after Close", n)
	}
}

// manyStripsTIFF returns a 1 pixel wide, h rows high uncompressed 8-bit
// TIFF with one row per strip, so that its StripOffsets and StripByteCounts
// arrays (4*h bytes each) are loaded lazily when h exceeds 16384. It also
// returns the offset of the StripOffsets array.
func manyStripsTIFF(h int) ([]byte, int64) {
	le := binary.LittleEndian
	pix := 8
	offs := pix + h
	offs += offs % 2
	counts := offs + 4*h
	ifd := counts + 4*h
	buf := make([]byte, ifd+2+9*12+4)
	copy(buf, "II*\x00")
	le.PutUint32(buf[4:], uint32(ifd))
	for i := 0; i < h; i++ {
		buf[pix+i] = byte(i)
		le.PutUint32(buf[offs+4*i:], uint32(pix+i))
		le.PutUint32(buf[counts+4*i:], 1)
	}
	entries := []struct {
		id, typ uint16
		n, v    uint32
	}{
		{TagImageWidth, uint16(TypeLong), 1, 1},
		{TagImageLength, uint16(TypeLong), 1, uint32(h)},
		{TagBitsPerSample, uint16(TypeShort), 1, 8},
		{TagCompression, uint16(TypeShort), 1, 1},
		{TagPhotometricInterpretation, uint16(TypeShort), 1, 1},
		{TagStripOffsets, uint16(TypeLong), uint32(h), uint32(offs)},
		{TagSamplesPerPixel, uint16(TypeShort), 1, 1},
		{TagRowsPerStrip, uint16(TypeLong), 1, 1},
		{TagStripByteCounts, uint16(TypeLong), uint32(h), uint32(counts)},
	}
	le.PutUint16(buf[ifd:], uint16(len(entries)))
	for i, e := range entries {
		p := buf[ifd+2+12*i:]
		le.PutUint16(p, e.id)
		le.PutUint16(p[2:], e.typ)
		le.PutUint32(p[4:], e.n)
		le.PutUint32(p[8:], e.v)
	}
	return buf, int64(offs)
}

// A lazily loaded offset chunk that arrives after Close does not enter the
// cache either.
func TestOffsetChunkAfterClose(t *testing.T) {
	data, offs := manyStripsTIFF(20000)
	g := newGateReader(data, offs)
	if n := closeDuringLoad(t, data, g); n != 0 {
		t.Fatalf("%d cache entries after Close", n)
	}
}
