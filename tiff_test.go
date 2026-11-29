package geotiff

import (
	"bytes"
	"encoding/binary"
	"errors"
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

// TestOpenDirectoryBudget chains 4096 directories whose single tag points
// at the same 256 KiB value: about 330 KB of file that would make Open
// read and allocate 1 GiB. The directory budget must stop it early with
// ErrTooLarge.
func TestOpenDirectoryBudget(t *testing.T) {
	const n, value = 4096, 256 << 10
	le := binary.LittleEndian
	data := make([]byte, 8+value)
	copy(data, []byte{'I', 'I', 42, 0})
	le.PutUint32(data[4:], uint32(len(data)))
	for i := 0; i < n; i++ {
		next := uint32(len(data) + 18)
		if i == n-1 {
			next = 0
		}
		data = le.AppendUint16(data, 1)
		data = le.AppendUint16(data, 65000)
		data = le.AppendUint16(data, uint16(TypeUndefined))
		data = le.AppendUint32(data, value)
		data = le.AppendUint32(data, 8)
		data = le.AppendUint32(data, next)
	}
	cr := &countingReader{r: bytes.NewReader(data)}
	_, err := Open(bg, cr, int64(len(data)), WithCache(NewCache(0)))
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("error %v, want ErrTooLarge", err)
	}
	if cr.bytes > 32<<20 || cr.calls > 1000 {
		t.Errorf("Open read %d bytes in %d calls, want at most 32 MiB in 1000 calls", cr.bytes, cr.calls)
	}
}

// TestOpenDuplicateTagNotRead repeats a tag, the second time with a 1 MiB
// value: the duplicate is ignored before its value is read.
func TestOpenDuplicateTagNotRead(t *testing.T) {
	le := binary.LittleEndian
	data := buildTIFF(t, mainByte(4, 4, 10))
	ifdOff := int(le.Uint32(data[4:]))
	cnt := int(le.Uint16(data[ifdOff:]))
	const value = 1 << 20
	valOff := len(data)
	data = append(data, make([]byte, value)...)
	// A copy of the directory with two entries of tag 65001 appended.
	newOff := len(data)
	data = le.AppendUint16(data, uint16(cnt+2))
	data = append(data, data[ifdOff+2:ifdOff+2+12*cnt]...)
	for _, count := range []uint32{16, value} {
		data = le.AppendUint16(data, 65001)
		data = le.AppendUint16(data, uint16(TypeUndefined))
		data = le.AppendUint32(data, count)
		data = le.AppendUint32(data, uint32(valOff))
	}
	data = le.AppendUint32(data, 0)
	le.PutUint32(data[4:], uint32(newOff))
	ds, cr := openCounting(t, data)
	if got := ds.Image().Tag(65001).Count; got != 16 {
		t.Fatalf("tag 65001 has %d values, want the first entry's 16", got)
	}
	if cr.bytes > value/2 {
		t.Errorf("Open read %d bytes, want the 1 MiB duplicate value skipped", cr.bytes)
	}
}

// TestOpenTagBeyondEOF adds a tag that claims 32 MiB at an offset beyond
// the end of a small file. Open ignores the tag, as it did before the
// directory budget, without reading the value and without charging the
// budget (which would fail with ErrTooLarge).
func TestOpenTagBeyondEOF(t *testing.T) {
	le := binary.LittleEndian
	data := buildTIFF(t, mainByte(4, 4, 10))
	ifdOff := int(le.Uint32(data[4:]))
	cnt := int(le.Uint16(data[ifdOff:]))
	newOff := len(data)
	data = le.AppendUint16(data, uint16(cnt+1))
	data = append(data, data[ifdOff+2:ifdOff+2+12*cnt]...)
	data = le.AppendUint16(data, 65001)
	data = le.AppendUint16(data, uint16(TypeUndefined))
	data = le.AppendUint32(data, 32<<20)
	data = le.AppendUint32(data, uint32(len(data)+1000))
	data = le.AppendUint32(data, 0)
	le.PutUint32(data[4:], uint32(newOff))
	ds, cr := openCounting(t, data)
	if got := ds.Image().Tag(65001); got != nil && got.Count != 0 {
		t.Errorf("tag 65001 was kept: %+v", got)
	}
	if cr.bytes > 4<<10 {
		t.Errorf("Open read %d bytes, want the out-of-file value skipped", cr.bytes)
	}
}
