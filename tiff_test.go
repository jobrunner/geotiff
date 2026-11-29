package geotiff

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// countingReader counts the reads and bytes Open requests.
type countingReader struct {
	r            *bytes.Reader
	calls, bytes int
}

func (c *countingReader) ReadAt(p []byte, off int64) (int, error) {
	c.calls++
	c.bytes += len(p)
	return c.r.ReadAt(p, off)
}

func openCounting(t *testing.T, data []byte) (*Dataset, *countingReader) {
	t.Helper()
	cr := &countingReader{r: bytes.NewReader(data)}
	ds, err := Open(bg, cr, int64(len(data)), WithCache(NewCache(1<<20)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	return ds, cr
}

// TestSubIFDHostileList lists many SubIFD offsets into a run of 0xFF
// bytes: each would parse as a 65535 entry directory of about 786 KB.
// Open must give up after the first unreadable entry instead of trying
// every offset.
func TestSubIFDHostileList(t *testing.T) {
	const n = 1000
	const run = 800 << 10
	m := mainByte(4, 4, 10)
	m.rawSubIFDs = make([]uint64, n)
	base := len(buildTIFF(t, m)) // the values do not change the layout
	for i := range m.rawSubIFDs {
		m.rawSubIFDs[i] = uint64(base + 2*i)
	}
	data := buildTIFF(t, m)
	if len(data) != base {
		t.Fatalf("layout changed: %d != %d", len(data), base)
	}
	data = append(data, bytes.Repeat([]byte{0xff}, run)...)

	ds, cr := openCounting(t, data)
	if got := len(ds.Images()); got != 1 {
		t.Fatalf("%d images, want 1", got)
	}
	if cr.bytes > 4<<20 || cr.calls > 100 {
		t.Fatalf("Open read %d bytes in %d calls, want at most 4 MiB in 100 calls", cr.bytes, cr.calls)
	}
}

func TestSubIFDBudget(t *testing.T) {
	m := mainByte(4, 4, 10)
	for i := 0; i < maxSubIFDReads+50; i++ {
		m.subIFDs = append(m.subIFDs, ovrByte(1, 1, 20))
	}
	ds, cr := openCounting(t, buildTIFF(t, m))
	if got := len(ds.Images()); got != 1+maxSubIFDReads {
		t.Fatalf("%d images, want %d", got, 1+maxSubIFDReads)
	}
	if cr.calls > 4*(maxSubIFDReads+10) {
		t.Fatalf("Open made %d reads", cr.calls)
	}
}

// subIFDOffsets opens data and returns the offsets of the first top-level
// directory and of its first SubIFD (0 if there is none).
func subIFDOffsets(t *testing.T, data []byte) (parent, sub uint64) {
	t.Helper()
	ds := openBuilt(t, data)
	parent = ds.Images()[0].d.offset
	if len(ds.Images()) > 1 {
		sub = ds.Images()[1].d.offset
	}
	return parent, sub
}

func TestSubIFDCycle(t *testing.T) {
	m := mainByte(4, 4, 10)
	m.subIFDs = []testIFD{ovrByte(2, 2, 20)}
	data := buildTIFF(t, m)
	parent, sub := subIFDOffsets(t, data)
	next := int(sub) + 2 + 12*testEntryCount(m.subIFDs[0])
	for name, target := range map[string]uint64{"self": sub, "parent": parent} {
		t.Run(name, func(t *testing.T) {
			d := append([]byte(nil), data...)
			binary.LittleEndian.PutUint32(d[next:], uint32(target))
			ds, _ := openCounting(t, d)
			if got := len(ds.Images()); got != 2 {
				t.Fatalf("%d images, want 2", got)
			}
		})
	}
}

func TestSubIFDSelfReference(t *testing.T) {
	m := mainByte(4, 4, 10)
	m.rawSubIFDs = []uint64{0}
	parent, _ := subIFDOffsets(t, buildTIFF(t, m))
	m.rawSubIFDs = []uint64{parent}
	ds, _ := openCounting(t, buildTIFF(t, m))
	if got := len(ds.Images()); got != 1 {
		t.Fatalf("%d images, want 1", got)
	}
}

func TestSubIFDBeyondEOF(t *testing.T) {
	m := mainByte(4, 4, 10)
	m.rawSubIFDs = []uint64{1 << 30, 1<<30 + 100}
	ds, cr := openCounting(t, buildTIFF(t, m))
	if got := len(ds.Images()); got != 1 {
		t.Fatalf("%d images, want 1", got)
	}
	if cr.calls > 20 {
		t.Fatalf("Open made %d reads", cr.calls)
	}
}

// TestLazyOffsetsEvictable opens a sparse tiled image whose offset and
// byte count arrays (17408 entries) are loaded lazily. The loaded chunks
// live in the block cache: after a purge they are gone and the next read
// fetches them from the file again.
func TestLazyOffsetsEvictable(t *testing.T) {
	data := buildTiled(t, tiledSpec{w: 136 * 16, h: 128 * 16, tw: 16, th: 16, spp: 1, planar: 1, sparse: true})
	cr := &countingReader{r: bytes.NewReader(data)}
	cache := NewCache(1 << 20)
	ds, err := Open(bg, cr, int64(len(data)), WithCache(cache))
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	if ds.Image().offsets.loaded != nil {
		t.Fatal("offsets were loaded eagerly")
	}
	read := func() int {
		before := cr.calls
		if _, err := ds.SamplePixel(bg, 100, 1000); err != nil {
			t.Fatal(err)
		}
		return cr.calls - before
	}
	if n := read(); n != 2 {
		t.Fatalf("first read made %d calls, want 2 (offset and byte count chunk)", n)
	}
	if n := read(); n != 0 {
		t.Fatalf("cached read made %d calls, want 0", n)
	}
	if st := cache.Stats(); st.Entries != 3 {
		t.Fatalf("cache holds %d entries, want 3 (block and two offset chunks)", st.Entries)
	}
	cache.purge(ds.id)
	if n := read(); n != 2 {
		t.Fatalf("read after purge made %d calls, want 2: offset chunks must not outlive the cache", n)
	}
}
