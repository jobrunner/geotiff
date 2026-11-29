package geotiff

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/jobrunner/geotiff/source"
)

var nextFileID atomic.Uint64

// Dataset is an opened GeoTIFF (or plain TIFF) file. Its methods are safe for
// concurrent use; open a file once and share the Dataset between all
// goroutines that read it.
type Dataset struct {
	f      *tiffFile
	id     uint64
	cache  *Cache
	maxBlk int
	closer io.Closer
	closed atomic.Bool
	// maxOp is the memory budget of one read operation in bytes.
	maxOp int64
	// pinnedPeak is a test hook: the largest number of blocks a ReadWindow
	// call held at the same time.
	pinnedPeak atomic.Int64

	images    []*Image
	main      *Image
	overviews []*Image // reduced resolution images, largest first
	mask      *Image
	maskOvr   map[*Image]*Image // overview -> its mask

	keys   *GeoKeys
	geo    georef
	inv    GeoTransform
	nodata *float64
	// nodataInt and nodataUint hold the nodata value exactly where it is
	// an integer in the range of int64 or uint64. Int64 and Uint64 samples
	// are compared with them instead of nodata (see noDataSample).
	nodataInt  *int64
	nodataUint *uint64
	meta       Metadata
	alpha      int // index of the alpha band, -1 if none

	projOnce sync.Once
	proj     projection
	projErr  error

	// strict turns decoder recoveries into errors (WithStrictDecoding).
	strict bool
	diagMu sync.Mutex
	diags  []string // recoveries in tolerant mode, at most maxDiagnostics
	// diagsDropped counts the recoveries beyond maxDiagnostics.
	diagsDropped int
}

// maxDiagnostics bounds the number of entries Diagnostics keeps.
const maxDiagnostics = 32

// Option configures Open.
type Option func(*options)

type options struct {
	cache              *Cache
	ignorePixelIsPoint bool
	nodata             *float64
	nodataInt          *int64
	nodataUint         *uint64
	noMask             bool
	maxBlockBytes      int64
	maxOpBytes         int64
	strict             bool
	httpOpts           *source.HTTPOptions
}

// WithCache sets the block cache. By default all datasets share a 256 MiB
// package level cache.
func WithCache(c *Cache) Option { return func(o *options) { o.cache = c } }

// WithNoData overrides the nodata value of the file. Int64 and Uint64
// rasters compare their samples with the integer v denotes; a v that is not
// an integer in the range of the data type matches no sample. Integers
// beyond 2^53 are not all representable as float64: set them with
// [WithNoDataInt64] or [WithNoDataUint64], or in the GDAL_NODATA tag.
func WithNoData(v float64) Option {
	return func(o *options) {
		o.nodata = &v
		o.nodataInt, o.nodataUint = exactNoData(v)
	}
}

// WithNoDataInt64 overrides the nodata value of the file with an exact
// 64-bit integer. Int64 rasters compare their samples with v itself, Uint64
// rasters with v when it is not negative. Other data types, [Dataset.NoData]
// and [Dataset.IsNoData] use v converted to float64.
func WithNoDataInt64(v int64) Option {
	return func(o *options) {
		f := float64(v)
		o.nodata, o.nodataInt, o.nodataUint = &f, &v, nil
		if v >= 0 {
			u := uint64(v)
			o.nodataUint = &u
		}
	}
}

// WithNoDataUint64 overrides the nodata value of the file with an exact
// unsigned 64-bit integer. Uint64 rasters compare their samples with v
// itself, Int64 rasters with v when it is at most math.MaxInt64. Other data
// types, [Dataset.NoData] and [Dataset.IsNoData] use v converted to float64.
func WithNoDataUint64(v uint64) Option {
	return func(o *options) {
		f := float64(v)
		o.nodata, o.nodataInt, o.nodataUint = &f, nil, &v
		if v <= math.MaxInt64 {
			i := int64(v)
			o.nodataInt = &i
		}
	}
}

// WithIgnorePixelIsPoint disables the half pixel shift GDAL applies to
// PixelIsPoint rasters (GDAL's GTIFF_POINT_GEO_IGNORE=TRUE).
func WithIgnorePixelIsPoint() Option { return func(o *options) { o.ignorePixelIsPoint = true } }

// WithoutMask disables the use of internal transparency masks and alpha
// bands when deciding whether a sample is valid. LERC validity masks still
// apply. The alpha band then counts as an ordinary band, also for the
// nodata rule: it is compared with the nodata value like every other band,
// and AlphaBand returns -1.
func WithoutMask() Option { return func(o *options) { o.noMask = true } }

// WithMaxBlockBytes bounds the size in bytes of a single strip or tile, both
// compressed and decoded (default 256 MiB; n <= 0 keeps the default). Blocks
// above the limit fail with an error that matches both ErrTooLarge and
// ErrUnsupported (ErrFormat for a compressed size) instead of allocating,
// which protects applications from pathological files. The effective limit
// is the smaller of n and the operation budget (see WithMaxOperationBytes).
func WithMaxBlockBytes(n int64) Option { return func(o *options) { o.maxBlockBytes = n } }

// WithMaxOperationBytes sets the memory budget of one read operation in
// bytes (default 512 MiB; n <= 0 keeps the default; before this option the
// output of a read was limited to 2 GiB). For ReadWindow it covers the
// output (samples and mask) plus the decoded blocks the call holds at the
// same time; it also caps the size of a single block and its decoder
// scratch, like WithMaxBlockBytes. Operations that cannot stay within the
// budget fail with ErrTooLarge before allocating, and so do blocks whose
// size or decoder scratch exceeds the cap.
//
// Parallel prefetch decodes up to max(4, GOMAXPROCS) blocks at once. The
// scratch of each decode is bounded by the block cap, and the scratch of
// concurrent decodes is not counted in the operation budget. The block
// cache is bounded separately (see NewCache).
//
// Open fails with ErrTooLarge when the tag values it reads from the
// directories of a file exceed min(256 MiB, max(16 MiB, 2 x file size))
// bytes in total; WithMaxOperationBytes does not change that budget.
func WithMaxOperationBytes(n int64) Option { return func(o *options) { o.maxOpBytes = n } }

// WithStrictDecoding makes damaged block data an error. By default (tolerant
// mode) the library decodes what it can, like libtiff and GDAL: a stream
// that ends before the block is full leaves the rest of the block zero, a
// block whose byte count reaches beyond the end of the file is decoded from
// the bytes that exist, a JPEG or WebP image with fewer columns or rows than
// the block leaves the rest zero, and CCITT fax data with damaged or missing
// rows is decoded as far as possible. Tolerant mode records each such
// recovery in [Dataset.Diagnostics]. In strict mode the read of the block
// fails with an error matching ErrFormat instead, and the block is not
// cached.
//
// Strict mode is stricter than libtiff in one case: CCITT Group 3 data
// without EOL codes, which libtiff 4.7.1 and later decodes with a warning
// only, is an error, as are all other CCITT diagnostics.
func WithStrictDecoding() Option { return func(o *options) { o.strict = true } }

// sizer is implemented by sources that know their size.
type sizer interface{ Size() int64 }

// Open opens a TIFF from random access storage. size is the file size in
// bytes, or -1 if r implements a Size method (as *os.File's Stat does not;
// use OpenFile for files). The caller keeps ownership of r.
func Open(ctx context.Context, r io.ReaderAt, size int64, opts ...Option) (*Dataset, error) {
	if size < 0 {
		if s, ok := r.(sizer); ok {
			size = s.Size()
		}
	}
	var o options
	for _, fn := range opts {
		fn(&o)
	}
	f, err := parseTIFF(ctx, r, size)
	if err != nil {
		return nil, err
	}
	return newDataset(ctx, f, &o)
}

// OpenFile opens a local file. Close releases the file handle.
func OpenFile(path string, opts ...Option) (*Dataset, error) {
	fh, err := os.Open(path) //nolint:gosec // G304: opening the caller's path is the purpose of OpenFile
	if err != nil {
		return nil, err
	}
	st, err := fh.Stat()
	if err != nil {
		_ = fh.Close()
		return nil, err
	}
	ds, err := Open(context.Background(), fh, st.Size(), opts...)
	if err != nil {
		_ = fh.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	ds.closer = fh
	return ds, nil
}

func newDataset(ctx context.Context, f *tiffFile, o *options) (*Dataset, error) {
	ds := &Dataset{f: f, id: nextFileID.Add(1), cache: o.cache, alpha: -1, maskOvr: map[*Image]*Image{}, strict: o.strict}
	maxBlk := o.maxBlockBytes
	if maxBlk <= 0 {
		maxBlk = defaultMaxBlockBytes
	}
	ds.maxOp = o.maxOpBytes
	if ds.maxOp <= 0 {
		ds.maxOp = defaultMaxOperationBytes
	}
	// A block and its decoder scratch must fit the operation budget too.
	ds.maxBlk = int(min(maxBlk, ds.maxOp, math.MaxInt))
	if ds.cache == nil {
		ds.cache = defaultCache
	}
	// Lazily loaded block offset arrays keep their chunks in the cache.
	f.cache, f.cacheID, f.closed = ds.cache, ds.id, &ds.closed
	var firstErr error
	for i, d := range f.ifds {
		img, err := newImage(ctx, f, d, i)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if i == 0 {
				firstErr = err
			}
			continue
		}
		ds.images = append(ds.images, img)
	}
	for _, img := range ds.images {
		if img.d.parent == nil && !img.IsMask() && !img.IsOverview() {
			ds.main = img
			break
		}
	}
	if ds.main == nil {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, fmt.Errorf("%w: no full resolution image", ErrFormat)
	}
	m := ds.main
	owner := pageOwners(f)
	var masks []*Image
	for _, img := range ds.images {
		if img == m || owner[img.d] != m.d {
			continue
		}
		switch {
		case img.IsMask():
			if img.spp == 1 && (img.bits == 1 || img.bits == 8) {
				masks = append(masks, img)
			}
		case img.IsOverview() && isOverviewOf(img, m):
			ds.overviews = append(ds.overviews, img)
		}
	}
	sort.SliceStable(ds.overviews, func(i, j int) bool { return ds.overviews[i].width > ds.overviews[j].width })
	if !o.noMask {
		for _, mk := range masks {
			if mk.width == m.width && mk.height == m.height && !mk.IsOverview() {
				if ds.mask == nil {
					ds.mask = mk
				}
				continue
			}
			for _, ov := range ds.overviews {
				if mk.width == ov.width && mk.height == ov.height {
					ds.maskOvr[ov] = mk
				}
			}
		}
		for i, es := range m.extraSamples {
			if es == 1 || es == 2 { // associated or unassociated alpha
				ds.alpha = m.spp - len(m.extraSamples) + i
				break
			}
		}
	}

	var err error
	// A malformed GeoKey directory leaves the dataset without a CRS, but
	// its pixels stay readable.
	ds.keys, _ = parseGeoKeys(m.d)
	if ds.geo, err = readGeoref(m.d, ds.keys, o.ignorePixelIsPoint); err != nil {
		return nil, err
	}
	if ds.geo.ok {
		var ok bool
		if ds.inv, ok = ds.geo.gt.Invert(); !ok {
			ds.geo.ok = false
		}
	}
	if t := m.d.tag(TagGDALNoData); t != nil {
		if v, i, u, ok := parseNoData(t.ASCII()); ok {
			ds.nodata, ds.nodataInt, ds.nodataUint = &v, i, u
		}
	}
	if o.nodata != nil {
		ds.nodata, ds.nodataInt, ds.nodataUint = o.nodata, o.nodataInt, o.nodataUint
	}
	if t := m.d.tag(TagGDALMetadata); t != nil {
		// Malformed metadata is not fatal: the pixels are still readable.
		ds.meta, _ = parseGDALMetadata(t.ASCII())
	} else {
		ds.meta, _ = parseGDALMetadata("")
	}
	return ds, nil
}

// pageOwners maps every directory to the full resolution top-level
// directory (page) it belongs to: a SubIFD to the directory listing it, a
// reduced resolution image or mask of the main chain to the nearest
// preceding full resolution directory (nil if there is none).
func pageOwners(f *tiffFile) map[*ifd]*ifd {
	owner := make(map[*ifd]*ifd, len(f.ifds))
	var page *ifd
	for _, d := range f.ifds {
		if d.parent != nil {
			owner[d] = d.parent
			continue
		}
		st, _ := d.uint(TagNewSubfileType, 0)
		ph, _ := d.uint(TagPhotometricInterpretation, 0)
		if st&uint64(SubfileReducedImage|SubfileMask) == 0 && ph != uint64(PhotometricMask) {
			page = d
		}
		owner[d] = page
	}
	return owner
}

// isOverviewOf reports whether ov can serve as a reduced resolution
// version of m: same band count, data type and sample format, and a size
// that matches ceil(W/f) x ceil(H/f), with a tolerance of one pixel, for
// one integer factor f >= 2.
func isOverviewOf(ov, m *Image) bool {
	if ov.spp != m.spp || ov.dataType != m.dataType || ov.sampleFormat != m.sampleFormat {
		return false
	}
	if ov.width > m.width || ov.height > m.height || (ov.width == m.width && ov.height == m.height) {
		return false
	}
	lo, hi := 2, math.MaxInt
	for _, d := range [][2]int{{m.width, ov.width}, {m.height, ov.height}} {
		l, h := reductionFactors(d[0], d[1])
		lo, hi = max(lo, l), min(hi, h)
	}
	return lo <= hi
}

// reductionFactors returns the range [lo, hi] of integer factors f for
// which ceil(full/f) differs from reduced by at most one.
func reductionFactors(full, reduced int) (lo, hi int) {
	// ceil(full/f) <= reduced+1  <=>  f >= ceil(full/(reduced+1)).
	lo = (full + reduced) / (reduced + 1)
	hi = math.MaxInt
	if reduced > 2 {
		// ceil(full/f) >= reduced-1  <=>  f*(reduced-2) < full.
		hi = (full - 1) / (reduced - 2)
	}
	return lo, hi
}

// Close releases the underlying file (if opened by OpenFile or OpenURL) and
// drops the dataset's blocks from the cache. Reads still in progress are
// not waited for; the blocks they decode are not cached. Calls after the
// first return nil.
func (ds *Dataset) Close() error {
	if ds.closed.Swap(true) {
		return nil
	}
	ds.cache.purge(ds.id)
	if ds.closer != nil {
		return ds.closer.Close()
	}
	return nil
}

// Diagnostics returns the recoveries from damaged block data that reads
// have made so far in tolerant mode (see [WithStrictDecoding]), oldest
// first. Each entry names the image (its index in [Dataset.Images]), the
// block and what was recovered, for example "image 0, block 12: deflate
// stream ended after 3000 of 4096 bytes, rest filled with zeros". A
// recovery is reported each time the block is decoded: once while the
// block stays in the cache, again after it was evicted, and on every read
// without a cache (NewCache(0)). The first 32 recoveries are listed; when
// more occurred, a final entry "N more recoveries not listed" ("1 more
// recovery not listed" for one) counts the rest, so the result has at most 33 entries. The result is a copy; it is
// nil when nothing was recovered. Diagnostics is safe for concurrent use.
func (ds *Dataset) Diagnostics() []string {
	ds.diagMu.Lock()
	defer ds.diagMu.Unlock()
	if len(ds.diags) == 0 {
		return nil
	}
	out := append([]string(nil), ds.diags...)
	if ds.diagsDropped > 0 {
		noun := "recoveries"
		if ds.diagsDropped == 1 {
			noun = "recovery"
		}
		out = append(out, fmt.Sprintf("%d more %s not listed", ds.diagsDropped, noun))
	}
	return out
}

// addDiagnostic records one recovery, up to maxDiagnostics, and counts
// the recoveries beyond.
func (ds *Dataset) addDiagnostic(s string) {
	ds.diagMu.Lock()
	defer ds.diagMu.Unlock()
	if len(ds.diags) < maxDiagnostics {
		ds.diags = append(ds.diags, s)
		return
	}
	ds.diagsDropped++
}

// Width returns the raster width in pixels.
func (ds *Dataset) Width() int { return ds.main.width }

// Height returns the raster height in pixels.
func (ds *Dataset) Height() int { return ds.main.height }

// BandCount returns the number of bands (samples per pixel).
func (ds *Dataset) BandCount() int { return ds.main.spp }

// DataType returns the type of the decoded samples.
func (ds *Dataset) DataType() DataType { return ds.main.dataType }

// BigTIFF reports whether the file uses the BigTIFF format.
func (ds *Dataset) BigTIFF() bool { return ds.f.big }

// Image returns the full resolution image.
func (ds *Dataset) Image() *Image { return ds.main }

// Images returns every image (IFD) of the file, including overviews, masks
// and additional pages: the main IFD chain in file order, followed by the
// SubIFDs of its directories.
func (ds *Dataset) Images() []*Image { return ds.images }

// Overviews returns the reduced resolution images, largest first.
func (ds *Dataset) Overviews() []*Image { return ds.overviews }

// Mask returns the internal transparency mask, or nil.
func (ds *Dataset) Mask() *Image { return ds.mask }

// GeoKeys returns the parsed GeoKeyDirectory, or nil.
func (ds *Dataset) GeoKeys() *GeoKeys { return ds.keys }

// GeoTransform returns the affine georeferencing. ok is false for files
// without georeferencing or with GCPs only.
func (ds *Dataset) GeoTransform() (gt GeoTransform, ok bool) { return ds.geo.gt, ds.geo.ok }

// GCPs returns the ground control points of a GCP-georeferenced file.
func (ds *Dataset) GCPs() []GCP { return ds.geo.gcps }

// PixelIsPoint reports whether the file declares RasterPixelIsPoint.
func (ds *Dataset) PixelIsPoint() bool { return ds.geo.pixelIsPoint }

// NoData returns the nodata value, if any. For Int64 and Uint64 rasters
// the float64 may differ from the exact value used for classification when
// its magnitude exceeds 2^53.
func (ds *Dataset) NoData() (float64, bool) {
	if ds.nodata == nil {
		return 0, false
	}
	return *ds.nodata, true
}

// Metadata returns the GDAL metadata of the dataset.
func (ds *Dataset) Metadata() Metadata { return ds.meta }

// Band returns GDAL band metadata (scale, offset, description, unit) for the
// zero based band index. Bands without metadata report Scale 1.
func (ds *Dataset) Band(i int) BandMetadata {
	if b := ds.meta.Bands[i]; b != nil {
		return *b
	}
	return BandMetadata{Scale: 1}
}

// AlphaBand returns the zero based index of the alpha band, or -1.
func (ds *Dataset) AlphaBand() int { return ds.alpha }

// Bounds returns the extent of the raster in map coordinates.
func (ds *Dataset) Bounds() (Bounds, error) {
	if !ds.geo.ok {
		return Bounds{}, ErrNoGeoreference
	}
	w, h := float64(ds.main.width), float64(ds.main.height)
	b := Bounds{MinX: math.Inf(1), MinY: math.Inf(1), MaxX: math.Inf(-1), MaxY: math.Inf(-1)}
	for _, c := range [][2]float64{{0, 0}, {w, 0}, {0, h}, {w, h}} {
		x, y := ds.geo.gt.Apply(c[0], c[1])
		b.MinX, b.MaxX = math.Min(b.MinX, x), math.Max(b.MaxX, x)
		b.MinY, b.MaxY = math.Min(b.MinY, y), math.Max(b.MaxY, y)
	}
	return b, nil
}

// Resolution returns the pixel size in map units (absolute values).
func (ds *Dataset) Resolution() (dx, dy float64, err error) {
	if !ds.geo.ok {
		return 0, 0, ErrNoGeoreference
	}
	gt := ds.geo.gt
	return math.Hypot(gt[1], gt[4]), math.Hypot(gt[2], gt[5]), nil
}

// Point is a 2D coordinate.
type Point struct{ X, Y float64 }

// Bounds is an axis aligned rectangle.
type Bounds struct{ MinX, MinY, MaxX, MaxY float64 }

// Contains reports whether p lies inside the bounds (edges inclusive).
func (b Bounds) Contains(p Point) bool {
	return p.X >= b.MinX && p.X <= b.MaxX && p.Y >= b.MinY && p.Y <= b.MaxY
}

// ToPixel converts map coordinates to fractional pixel coordinates.
func (ds *Dataset) ToPixel(x, y float64) (col, row float64, err error) {
	if !ds.geo.ok {
		return 0, 0, ErrNoGeoreference
	}
	col, row = ds.fractionalPixel(x, y)
	return col, row, nil
}

// ToMap converts pixel coordinates to map coordinates. Use col+0.5, row+0.5
// for the centre of a pixel.
func (ds *Dataset) ToMap(col, row float64) (x, y float64, err error) {
	if !ds.geo.ok {
		return 0, 0, ErrNoGeoreference
	}
	x, y = ds.geo.gt.Apply(col, row)
	return x, y, nil
}

// block returns decoded block idx of img through the cache.
func (ds *Dataset) block(ctx context.Context, img *Image, idx int) (*block, error) {
	if ds.closed.Load() {
		return nil, ErrClosed
	}
	return ds.cache.get(ctx, cacheKey{file: ds.id, image: img.index, block: idx}, &ds.closed, func() (*block, error) {
		b, recovered, err := img.decodeBlock(ctx, idx, ds.noDataFill(), ds.maxBlk)
		if err != nil || len(recovered) == 0 {
			return b, err
		}
		if ds.strict {
			return nil, fmt.Errorf("%w: image %d, block %d: %s", ErrFormat, img.index, idx, strings.Join(recovered, "; "))
		}
		for _, r := range recovered {
			ds.addDiagnostic(fmt.Sprintf("image %d, block %d: %s", img.index, idx, r))
		}
		return b, nil
	})
}

// isNoData reports whether v equals the nodata value (NaN aware).
func (ds *Dataset) isNoData(v float64) bool {
	if ds.nodata == nil {
		return false
	}
	nd := *ds.nodata
	if math.IsNaN(nd) {
		return math.IsNaN(v)
	}
	if v == nd {
		return true
	}
	// Float32 rasters store the nodata value with float32 precision.
	if ds.main.dataType == Float32 || ds.main.dataType == CFloat32 {
		return float32(v) == float32(nd)
	}
	return false
}

// IsNoData reports whether a raw sample value equals the dataset nodata
// value. NaN nodata matches NaN samples.
//
// Int64 and Uint64 samples beyond 2^53 are not exact as float64, so
// distinct samples can compare equal here. [Dataset.NoDataAt] compares the
// stored integers exactly.
func (ds *Dataset) IsNoData(v float64) bool { return ds.isNoData(v) }

// noDataSample reports whether sample i of buf, of data type dt, equals
// the nodata value. Int64 and Uint64 samples are compared as integers with
// the exact nodata value, all other types through isNoData.
func (ds *Dataset) noDataSample(buf []byte, dt DataType, i int) bool {
	switch dt {
	case Int64:
		return ds.nodataInt != nil && int64(le.Uint64(buf[8*i:])) == *ds.nodataInt
	case Uint64:
		return ds.nodataUint != nil && le.Uint64(buf[8*i:]) == *ds.nodataUint
	}
	return ds.isNoData(sampleFloat64(buf, dt, i))
}

// noDataFill returns the value that fills pixels without data: sparse
// blocks and window pixels outside the raster.
func (ds *Dataset) noDataFill() noDataFill {
	return noDataFill{f: ds.nodata, i: ds.nodataInt, u: ds.nodataUint}
}

// noDataFill is the nodata value used to fill buffers, with its exact
// 64-bit integer forms.
type noDataFill struct {
	f *float64
	i *int64
	u *uint64
}

// fill writes the nodata value to the first n samples of buf, of data type
// dt. It leaves buf unchanged (zero) without a nodata value or when the
// value is zero. Int64 and Uint64 buffers take the exact integer, or zero
// when the nodata value is none in their range.
func (nd noDataFill) fill(buf []byte, dt DataType, n int) {
	if nd.f == nil || *nd.f == 0 {
		return
	}
	switch dt {
	case Int64, Uint64:
		var v uint64
		switch {
		case dt == Int64 && nd.i != nil:
			v = uint64(*nd.i)
		case dt == Uint64 && nd.u != nil:
			v = *nd.u
		default:
			return
		}
		for k := 0; k < n; k++ {
			le.PutUint64(buf[8*k:], v)
		}
		return
	}
	for k := 0; k < n; k++ {
		putSampleFloat64(buf, dt, k, *nd.f)
	}
}
