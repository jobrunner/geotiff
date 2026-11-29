package geotiff

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"
)

// hookReader calls hook before every read at or beyond off.
type hookReader struct {
	r    *bytes.Reader
	off  int64
	hook func()
}

func (h *hookReader) ReadAt(p []byte, off int64) (int, error) {
	if off >= h.off && h.hook != nil {
		h.hook()
	}
	return h.r.ReadAt(p, off)
}

// secondIFDOffset returns the offset of the second top-level directory of a
// classic little-endian TIFF.
func secondIFDOffset(t *testing.T, data []byte) int64 {
	t.Helper()
	first := binary.LittleEndian.Uint32(data[4:])
	n := binary.LittleEndian.Uint16(data[first:])
	next := binary.LittleEndian.Uint32(data[first+2+12*uint32(n):])
	if next == 0 {
		t.Fatal("file has a single IFD")
	}
	return int64(next)
}

// A cancellation while the directory chain is read is reported as such
// and not taken for a broken link after the first directory.
func TestOpenCanceledAfterFirstIFD(t *testing.T) {
	data := buildTIFF(t,
		testIFD{w: 64, h: 64, spp: 1, bits: 8, photometric: 1},
		testIFD{w: 32, h: 32, spp: 1, bits: 8, photometric: 1, subfileType: 1},
	)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &hookReader{r: bytes.NewReader(data), off: secondIFDOffset(t, data), hook: cancel}
	ds, err := Open(ctx, r, int64(len(data)), WithCache(NewCache(1<<20)))
	if err == nil {
		ds.Close()
		t.Fatal("Open succeeded with a context canceled while reading the second IFD")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Open: %v, want context.Canceled", err)
	}
}

// A cached block is not returned to a caller whose context is canceled.
func TestCacheHitCanceled(t *testing.T) {
	data := buildTIFF(t, testIFD{w: 16, h: 16, spp: 1, bits: 8, photometric: 1, fill: 9})
	c := NewCache(1 << 20)
	ds := openBuilt(t, data, WithCache(c))
	if _, err := ds.SamplePixel(bg, 1, 1); err != nil {
		t.Fatal(err)
	}
	if st := c.Stats(); st.Entries == 0 {
		t.Fatalf("block not cached: %+v", st)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ds.SamplePixel(ctx, 1, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("SamplePixel with canceled context on a cached block: %v, want context.Canceled", err)
	}
}

// A caller waiting for another caller's load of the same block returns
// when its own context is canceled.
func TestCacheWaiterCanceled(t *testing.T) {
	c := NewCache(1 << 20)
	k := cacheKey{file: 1, image: 0, block: 0}
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := c.get(bg, k, nil, func() (*block, error) {
			close(started)
			<-release
			return &block{data: make([]byte, 4)}, nil
		})
		done <- err
	}()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.get(ctx, k, nil, func() (*block, error) {
		t.Error("second load started while the first is in flight")
		return nil, errors.New("unexpected load")
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter: %v, want context.Canceled", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// cancelReader cancels and fails the reads for which match returns true.
type cancelReader struct {
	r      *bytes.Reader
	match  func(n int, off int64) bool
	cancel context.CancelFunc
}

func (c *cancelReader) ReadAt(p []byte, off int64) (int, error) {
	if c.match(len(p), off) {
		c.cancel()
		return 0, context.Canceled
	}
	return c.r.ReadAt(p, off)
}

// A cancellation while an image is set up fails Open instead of dropping
// the image.
func TestOpenCanceledDuringImageSetup(t *testing.T) {
	data := buildTIFF(t,
		testIFD{w: 64, h: 64, spp: 1, bits: 8, photometric: 1},
		testIFD{w: 32, h: 32, spp: 1, bits: 8, photometric: 1, subfileType: 1, nodata: "0"},
	)
	// Turn the second image into old-style JPEG with a quantization table
	// at offset 8, which Open reads, by rewriting its Compression and
	// GDAL_NODATA entries.
	le := binary.LittleEndian
	second := secondIFDOffset(t, data)
	n := int(le.Uint16(data[second:]))
	for i := 0; i < n; i++ {
		e := data[int(second)+2+12*i:]
		switch le.Uint16(e) {
		case TagCompression:
			le.PutUint16(e[8:], CompressionOJPEG)
		case TagGDALNoData:
			le.PutUint16(e, TagJPEGQTables)
			le.PutUint16(e[2:], uint16(TypeLong))
			le.PutUint32(e[4:], 1)
			le.PutUint32(e[8:], 8)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &cancelReader{r: bytes.NewReader(data), cancel: cancel, match: func(n int, off int64) bool { return n == 64 && off == 8 }}
	ds, err := Open(ctx, r, int64(len(data)), WithCache(NewCache(1<<20)))
	if err == nil {
		ds.Close()
		t.Fatal("Open succeeded with a context canceled during image setup")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Open: %v, want context.Canceled", err)
	}
}
