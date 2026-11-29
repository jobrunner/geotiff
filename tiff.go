package geotiff

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"sync/atomic"
)

// FieldType is the data type of a TIFF tag value.
type FieldType uint16

// TIFF field types (TIFF 6.0 plus the BigTIFF 64-bit types).
const (
	TypeByte      FieldType = 1
	TypeASCII     FieldType = 2
	TypeShort     FieldType = 3
	TypeLong      FieldType = 4
	TypeRational  FieldType = 5
	TypeSByte     FieldType = 6
	TypeUndefined FieldType = 7
	TypeSShort    FieldType = 8
	TypeSLong     FieldType = 9
	TypeSRational FieldType = 10
	TypeFloat     FieldType = 11
	TypeDouble    FieldType = 12
	TypeIFD       FieldType = 13
	TypeLong8     FieldType = 16
	TypeSLong8    FieldType = 17
	TypeIFD8      FieldType = 18
)

// Size returns the size in bytes of one value of the type, or 0 for unknown types.
func (t FieldType) Size() int {
	switch t {
	case TypeByte, TypeASCII, TypeSByte, TypeUndefined:
		return 1
	case TypeShort, TypeSShort:
		return 2
	case TypeLong, TypeSLong, TypeFloat, TypeIFD:
		return 4
	case TypeRational, TypeSRational, TypeDouble, TypeLong8, TypeSLong8, TypeIFD8:
		return 8
	}
	return 0
}

const (
	// maxTagBytes bounds the size of a single eagerly loaded tag value. It
	// protects against hostile files that announce gigantic tag arrays.
	maxTagBytes = 64 << 20
	// lazyArrayThreshold is the size above which block offset and byte count
	// arrays are not read at open time but on demand, chunk by chunk.
	lazyArrayThreshold = 64 << 10
	// lazyChunkEntries is the number of array entries fetched per lazy read.
	lazyChunkEntries = 4096
	// maxIFDs bounds the length of the IFD chain.
	maxIFDs = 1 << 16
	// maxIFDEntries bounds the number of entries in one IFD.
	maxIFDEntries = 1 << 16
	// maxSubIFDReads bounds the number of SubIFD read attempts per file,
	// failed ones included. Real files carry a few SubIFDs per page
	// (overviews, masks, DNG previews); 256 leaves ample room for them.
	maxSubIFDReads = 256
	// minDirBudget and maxDirBudget bound the directory budget of Open
	// (see directoryBudget).
	minDirBudget = 16 << 20
	maxDirBudget = 256 << 20
)

// directoryBudget returns how many bytes of directory entries and tag
// values Open may read and allocate for a file of size bytes (-1:
// unknown). A well-formed file stores every directory and value once, so
// their total stays below the file size; twice the size leaves room for
// writers that share values between directories. Small files get at least
// 16 MiB, and no file more than 256 MiB, which is still four maximal tag
// values (maxTagBytes). Overlapping directories in a hostile file can no
// longer multiply reads and allocations beyond that.
func directoryBudget(size int64) uint64 {
	if size < 0 {
		return maxDirBudget
	}
	return min(maxDirBudget, max(minDirBudget, 2*uint64(size)))
}

// chargeDir takes n bytes from the directory budget.
func (f *tiffFile) chargeDir(n uint64, what string, off uint64) error {
	if n > f.dirBudget {
		return fmt.Errorf("%w: reading %d bytes of %s at offset %d exceeds the directory budget of %d bytes",
			ErrTooLarge, n, what, off, directoryBudget(f.size))
	}
	f.dirBudget -= n
	return nil
}

// Tag is a TIFF directory entry.
type Tag struct {
	ID    uint16
	Type  FieldType
	Count uint64

	bo     binary.ByteOrder
	data   []byte // raw value in file byte order; nil while deferred
	offset uint64 // file offset of the value when not stored inline
}

// Loaded reports whether the tag value has been read. Large block offset and
// byte count arrays are loaded on demand and report false.
func (t *Tag) Loaded() bool { return t.data != nil || t.Count == 0 }

// Bytes returns the raw value bytes in file byte order.
func (t *Tag) Bytes() []byte { return t.data }

// ASCII returns the value of an ASCII tag without the trailing NUL bytes.
// Multiple NUL separated strings are returned joined by "|".
func (t *Tag) ASCII() string {
	b := t.data
	for len(b) > 0 && b[len(b)-1] == 0 {
		b = b[:len(b)-1]
	}
	out := make([]byte, len(b))
	for i, c := range b {
		if c == 0 {
			c = '|'
		}
		out[i] = c
	}
	return string(out)
}

// Uints returns the value of an integer tag as unsigned integers. Signed
// values are converted with two's complement semantics; rationals and floats
// yield an error.
func (t *Tag) Uints() ([]uint64, error) {
	if !t.Loaded() {
		return nil, fmt.Errorf("tag %d: value not loaded", t.ID)
	}
	n := int(t.Count)
	out := make([]uint64, n)
	d := t.data
	switch t.Type {
	case TypeByte, TypeUndefined, TypeASCII:
		for i := range out {
			out[i] = uint64(d[i])
		}
	case TypeSByte:
		for i := range out {
			out[i] = uint64(int64(int8(d[i])))
		}
	case TypeShort:
		for i := range out {
			out[i] = uint64(t.bo.Uint16(d[2*i:]))
		}
	case TypeSShort:
		for i := range out {
			out[i] = uint64(int64(int16(t.bo.Uint16(d[2*i:]))))
		}
	case TypeLong, TypeIFD:
		for i := range out {
			out[i] = uint64(t.bo.Uint32(d[4*i:]))
		}
	case TypeSLong:
		for i := range out {
			out[i] = uint64(int64(int32(t.bo.Uint32(d[4*i:]))))
		}
	case TypeLong8, TypeSLong8, TypeIFD8:
		for i := range out {
			out[i] = t.bo.Uint64(d[8*i:])
		}
	default:
		return nil, fmt.Errorf("tag %d: type %d is not an integer type", t.ID, t.Type)
	}
	return out, nil
}

// Floats returns the value of a numeric tag as float64 values.
func (t *Tag) Floats() ([]float64, error) {
	if !t.Loaded() {
		return nil, fmt.Errorf("tag %d: value not loaded", t.ID)
	}
	n := int(t.Count)
	d := t.data
	switch t.Type {
	case TypeFloat:
		out := make([]float64, n)
		for i := range out {
			out[i] = float64(math.Float32frombits(t.bo.Uint32(d[4*i:])))
		}
		return out, nil
	case TypeDouble:
		out := make([]float64, n)
		for i := range out {
			out[i] = math.Float64frombits(t.bo.Uint64(d[8*i:]))
		}
		return out, nil
	case TypeRational:
		out := make([]float64, n)
		for i := range out {
			num, den := t.bo.Uint32(d[8*i:]), t.bo.Uint32(d[8*i+4:])
			if den == 0 {
				out[i] = math.NaN()
			} else {
				out[i] = float64(num) / float64(den)
			}
		}
		return out, nil
	case TypeSRational:
		out := make([]float64, n)
		for i := range out {
			num, den := int32(t.bo.Uint32(d[8*i:])), int32(t.bo.Uint32(d[8*i+4:]))
			if den == 0 {
				out[i] = math.NaN()
			} else {
				out[i] = float64(num) / float64(den)
			}
		}
		return out, nil
	case TypeSByte, TypeSShort, TypeSLong, TypeSLong8:
		u, err := t.Uints()
		if err != nil {
			return nil, err
		}
		out := make([]float64, n)
		for i, v := range u {
			out[i] = float64(int64(v))
		}
		return out, nil
	}
	u, err := t.Uints()
	if err != nil {
		return nil, err
	}
	out := make([]float64, n)
	for i, v := range u {
		out[i] = float64(v)
	}
	return out, nil
}

// String formats the tag for diagnostics.
func (t *Tag) String() string {
	name := TagName(t.ID)
	if name == "" {
		name = fmt.Sprintf("Tag%d", t.ID)
	}
	if !t.Loaded() {
		return fmt.Sprintf("%s: %d values (deferred)", name, t.Count)
	}
	if t.Type == TypeASCII {
		return fmt.Sprintf("%s: %q", name, t.ASCII())
	}
	const maxShown = 16
	var vals any
	if f, err := t.Floats(); err == nil {
		if len(f) > maxShown {
			return fmt.Sprintf("%s: %v ... (%d values)", name, f[:maxShown], len(f))
		}
		vals = f
	} else {
		vals = fmt.Sprintf("%d bytes", len(t.data))
	}
	return fmt.Sprintf("%s: %v", name, vals)
}

// ifd is one parsed image file directory.
type ifd struct {
	offset uint64
	tags   map[uint16]*Tag
	next   uint64
	// parent is the top-level IFD whose SubIFDs tag lists this directory,
	// nil for directories of the main IFD chain.
	parent *ifd
}

func (d *ifd) tag(id uint16) *Tag { return d.tags[id] }

// sortedTags returns the directory entries ordered by tag number.
func (d *ifd) sortedTags() []*Tag {
	out := make([]*Tag, 0, len(d.tags))
	for _, t := range d.tags {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (d *ifd) uint(id uint16, def uint64) (uint64, error) {
	t := d.tags[id]
	if t == nil || t.Count == 0 {
		return def, nil
	}
	v, err := t.Uints()
	if err != nil {
		return 0, err
	}
	return v[0], nil
}

func (d *ifd) uints(id uint16) ([]uint64, error) {
	t := d.tags[id]
	if t == nil {
		return nil, nil
	}
	return t.Uints()
}

func (d *ifd) floats(id uint16) ([]float64, error) {
	t := d.tags[id]
	if t == nil {
		return nil, nil
	}
	return t.Floats()
}

// contextReaderAt is implemented by sources that can honour a context, such
// as the HTTP range reader in package source.
type contextReaderAt interface {
	ReadAtContext(ctx context.Context, p []byte, off int64) (int, error)
}

// tiffFile is the low-level view of a TIFF or BigTIFF file.
type tiffFile struct {
	r    io.ReaderAt
	size int64
	bo   binary.ByteOrder
	big  bool
	ifds []*ifd

	// cache and cacheID store the chunks of lazily loaded arrays (nil
	// cache: chunks are read on every access). closed is the closed flag
	// of the Dataset: chunks loaded after Close are not cached. All three
	// are set by the Dataset.
	cache   *Cache
	cacheID uint64
	closed  *atomic.Bool
	// arrays counts the lazily loaded arrays; each gets its own cache key.
	arrays int
	// dirBudget is what is left of the directory budget while parsing.
	dirBudget uint64
}

// readAt reads exactly len(p) bytes at off.
func (f *tiffFile) readAt(ctx context.Context, p []byte, off uint64) error {
	if off > math.MaxInt64 || (f.size >= 0 && int64(off)+int64(len(p)) > f.size) {
		return fmt.Errorf("%w: read of %d bytes at offset %d beyond end of file (%d bytes)", ErrFormat, len(p), off, f.size)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var n int
	var err error
	if cr, ok := f.r.(contextReaderAt); ok {
		n, err = cr.ReadAtContext(ctx, p, int64(off))
	} else {
		n, err = f.r.ReadAt(p, int64(off))
	}
	if n == len(p) {
		return nil
	}
	if err == nil || errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return err
}

// parseTIFF reads the header and the complete IFD chain.
func parseTIFF(ctx context.Context, r io.ReaderAt, size int64) (*tiffFile, error) {
	f := &tiffFile{r: r, size: size, dirBudget: directoryBudget(size)}
	var hdr [16]byte
	n := 16
	if size >= 0 && size < 16 {
		n = int(size)
	}
	if n < 8 {
		return nil, fmt.Errorf("%w: file too small", ErrFormat)
	}
	if err := f.readAt(ctx, hdr[:n], 0); err != nil {
		return nil, err
	}
	switch string(hdr[:2]) {
	case "II":
		f.bo = binary.LittleEndian
	case "MM":
		f.bo = binary.BigEndian
	default:
		return nil, fmt.Errorf("%w: not a TIFF file (bad byte order mark)", ErrFormat)
	}
	var first uint64
	switch f.bo.Uint16(hdr[2:]) {
	case 42:
		first = uint64(f.bo.Uint32(hdr[4:]))
	case 43:
		if n < 16 {
			return nil, fmt.Errorf("%w: truncated BigTIFF header", ErrFormat)
		}
		if f.bo.Uint16(hdr[4:]) != 8 || f.bo.Uint16(hdr[6:]) != 0 {
			return nil, fmt.Errorf("%w: unsupported BigTIFF offset size", ErrFormat)
		}
		f.big = true
		first = f.bo.Uint64(hdr[8:])
	default:
		return nil, fmt.Errorf("%w: unknown TIFF version %d", ErrFormat, f.bo.Uint16(hdr[2:]))
	}

	seen := map[uint64]bool{}
	for off := first; off != 0; {
		if seen[off] {
			return nil, fmt.Errorf("%w: IFD loop at offset %d", ErrFormat, off)
		}
		if len(f.ifds) >= maxIFDs {
			return nil, fmt.Errorf("%w: too many IFDs", ErrFormat)
		}
		seen[off] = true
		d, err := f.readIFD(ctx, off)
		if err != nil {
			if ctx.Err() != nil {
				// A cancellation is not a broken link.
				return nil, ctx.Err()
			}
			if len(f.ifds) > 0 && !errors.Is(err, ErrTooLarge) {
				// A broken link after valid directories is tolerated, as
				// libtiff does: keep what was read.
				break
			}
			return nil, err
		}
		f.ifds = append(f.ifds, d)
		off = d.next
	}
	if len(f.ifds) == 0 {
		return nil, fmt.Errorf("%w: no image file directory", ErrFormat)
	}
	if err := f.readSubIFDs(ctx, seen); err != nil {
		return nil, err
	}
	return f, nil
}

// readSubIFDs appends the SubIFDs (tag 330) of the top-level directories,
// one level deep, after the main chain, so that the positions of the
// top-level directories do not change. Every read attempt, failed or not,
// counts against maxSubIFDReads, and a parent's list ends at its first
// unreadable entry, so that a hostile offset list cannot make Open slow.
func (f *tiffFile) readSubIFDs(ctx context.Context, seen map[uint64]bool) error {
	budget := maxSubIFDReads
	top := len(f.ifds)
	for _, parent := range f.ifds[:top] {
		offs, err := parent.uints(TagSubIFDs)
		if err != nil {
			continue
		}
	list:
		for _, first := range offs {
			for off := first; off != 0 && !seen[off]; {
				if budget == 0 || len(f.ifds) >= maxIFDs {
					return nil
				}
				budget--
				seen[off] = true
				d, err := f.readIFD(ctx, off)
				if err != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					if errors.Is(err, ErrTooLarge) {
						return err
					}
					break list
				}
				d.parent = parent
				f.ifds = append(f.ifds, d)
				off = d.next
			}
		}
	}
	return nil
}

func (f *tiffFile) readIFD(ctx context.Context, off uint64) (*ifd, error) {
	countSize, entrySize, nextSize := 2, 12, 4
	if f.big {
		countSize, entrySize, nextSize = 8, 20, 8
	}
	var cb [8]byte
	if err := f.readAt(ctx, cb[:countSize], off); err != nil {
		return nil, fmt.Errorf("reading IFD at %d: %w", off, err)
	}
	var count uint64
	if f.big {
		count = f.bo.Uint64(cb[:])
	} else {
		count = uint64(f.bo.Uint16(cb[:]))
	}
	if count == 0 || count > maxIFDEntries {
		return nil, fmt.Errorf("%w: IFD at %d has %d entries", ErrFormat, off, count)
	}
	if err := f.chargeDir(count*uint64(entrySize)+uint64(nextSize), "IFD entries", off); err != nil {
		return nil, err
	}
	buf := make([]byte, int(count)*entrySize+nextSize)
	if err := f.readAt(ctx, buf, off+uint64(countSize)); err != nil {
		// The next-IFD pointer of the last directory is sometimes missing.
		buf = buf[:int(count)*entrySize]
		if err := f.chargeDir(uint64(len(buf)), "IFD entries", off); err != nil {
			return nil, err
		}
		if err2 := f.readAt(ctx, buf, off+uint64(countSize)); err2 != nil {
			return nil, fmt.Errorf("reading IFD entries at %d: %w", off, err)
		}
		buf = append(buf, make([]byte, nextSize)...)
	}
	d := &ifd{offset: off, tags: make(map[uint16]*Tag, count)}
	for i := 0; i < int(count); i++ {
		e := buf[i*entrySize : (i+1)*entrySize]
		t := &Tag{ID: f.bo.Uint16(e), Type: FieldType(f.bo.Uint16(e[2:])), bo: f.bo}
		var field []byte
		if f.big {
			t.Count = f.bo.Uint64(e[4:])
			field = e[12:20]
		} else {
			t.Count = uint64(f.bo.Uint32(e[4:]))
			field = e[8:12]
		}
		ts := uint64(t.Type.Size())
		if ts == 0 {
			continue // unknown field type: ignore, as the spec requires
		}
		if _, dup := d.tags[t.ID]; dup {
			continue // the first valid entry wins; do not read the value
		}
		if t.Count > maxTagBytes/ts && !isLazyTag(t.ID) {
			continue // implausible size: ignore the tag, as libtiff does
		}
		nbytes := t.Count * ts
		if nbytes <= uint64(len(field)) {
			t.data = append([]byte(nil), field[:nbytes]...)
		} else {
			if f.big {
				t.offset = f.bo.Uint64(field)
			} else {
				t.offset = uint64(f.bo.Uint32(field))
			}
			if !isLazyTag(t.ID) || nbytes <= lazyArrayThreshold {
				if nbytes > maxTagBytes {
					continue
				}
				if f.size >= 0 && (t.offset > uint64(f.size) || nbytes > uint64(f.size)-t.offset) {
					continue // value lies beyond the end of the file: ignore the tag like libtiff
				}
				if err := f.chargeDir(nbytes, fmt.Sprintf("tag %d", t.ID), t.offset); err != nil {
					return nil, err
				}
				t.data = make([]byte, nbytes)
				if err := f.readAt(ctx, t.data, t.offset); err != nil {
					if ctx.Err() != nil {
						return nil, err
					}
					// Unreadable value (points beyond the end of the file):
					// ignore the tag like libtiff.
					continue
				}
			}
		}
		d.tags[t.ID] = t
	}
	nb := buf[int(count)*entrySize:]
	if f.big {
		d.next = f.bo.Uint64(nb)
	} else {
		d.next = uint64(f.bo.Uint32(nb))
	}
	return d, nil
}

func isLazyTag(id uint16) bool {
	return id == TagTileOffsets || id == TagTileByteCounts || id == TagStripOffsets || id == TagStripByteCounts
}

// uintArray gives indexed access to an integer tag array that may be loaded
// lazily from the file. Lazy chunks live in the dataset's block cache
// under a negative image number, so that they are evicted and purged like
// blocks instead of staying for the lifetime of the dataset. It is safe
// for concurrent use.
type uintArray struct {
	f      *tiffFile
	tag    *Tag
	loaded []uint64 // complete array when the tag was read eagerly
	key    int      // cache image number of the chunks (negative)
}

func newUintArray(f *tiffFile, t *Tag) (*uintArray, error) {
	a := &uintArray{f: f, tag: t}
	if t.Loaded() {
		v, err := t.Uints()
		if err != nil {
			return nil, err
		}
		a.loaded = v
		return a, nil
	}
	switch t.Type {
	case TypeShort, TypeLong, TypeLong8, TypeIFD, TypeIFD8:
	default:
		return nil, fmt.Errorf("%w: tag %d has non-integer type %d", ErrFormat, t.ID, t.Type)
	}
	f.arrays++
	a.key = -f.arrays
	return a, nil
}

func (a *uintArray) len() uint64 { return a.tag.Count }

func (a *uintArray) get(ctx context.Context, i uint64) (uint64, error) {
	if a.loaded != nil {
		if i >= uint64(len(a.loaded)) {
			return 0, fmt.Errorf("%w: index %d out of range for tag %d", ErrFormat, i, a.tag.ID)
		}
		return a.loaded[i], nil
	}
	if i >= a.tag.Count {
		return 0, fmt.Errorf("%w: index %d out of range for tag %d", ErrFormat, i, a.tag.ID)
	}
	ci := i / lazyChunkEntries
	if a.f.cache == nil {
		c, err := a.loadChunk(ctx, ci)
		if err != nil {
			return 0, err
		}
		return c[i%lazyChunkEntries], nil
	}
	b, err := a.f.cache.get(ctx, cacheKey{file: a.f.cacheID, image: a.key, block: int(ci)}, a.f.closed, func() (*block, error) {
		c, err := a.loadChunk(ctx, ci)
		if err != nil {
			return nil, err
		}
		return &block{vals: c}, nil
	})
	if err != nil {
		return 0, err
	}
	return b.vals[i%lazyChunkEntries], nil
}

func (a *uintArray) loadChunk(ctx context.Context, ci uint64) ([]uint64, error) {
	first := ci * lazyChunkEntries
	n := a.tag.Count - first
	if n > lazyChunkEntries {
		n = lazyChunkEntries
	}
	ts := uint64(a.tag.Type.Size())
	buf := make([]byte, n*ts)
	if err := a.f.readAt(ctx, buf, a.tag.offset+first*ts); err != nil {
		return nil, fmt.Errorf("reading tag %d entries: %w", a.tag.ID, err)
	}
	tmp := Tag{ID: a.tag.ID, Type: a.tag.Type, Count: n, bo: a.f.bo, data: buf}
	return tmp.Uints()
}
