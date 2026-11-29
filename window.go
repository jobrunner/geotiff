package geotiff

import (
	"context"
	"fmt"
	"math"
	"math/bits"
)

// Window is a rectangle in pixel coordinates of the full resolution image.
type Window struct{ Col, Row, Width, Height int }

// Raster is a block of decoded pixels returned by ReadWindow.
type Raster struct {
	Width, Height int
	Bands         int
	DataType      DataType
	// Data holds the samples little-endian and pixel interleaved:
	// sample (x, y, band) starts at ((y*Width+x)*Bands+band)*DataType.Size().
	Data []byte
	// Mask holds one byte per pixel, 0 for pixels outside the raster and
	// for pixels invalid according to the codec's validity mask (LERC), the
	// internal mask or the alpha band, 255 otherwise. It is nil when the
	// window lies inside the raster, the dataset has neither an internal
	// mask nor an alpha band and no block read for the window carries a
	// codec validity mask with invalid pixels. The nodata value is not
	// reflected in Mask; see [Dataset.NoDataAt].
	Mask []byte
	// GeoTransform georeferences the raster (zero if the dataset has none).
	GeoTransform GeoTransform
	// bands are the dataset bands of the raster's bands (nil: band k is
	// dataset band k). NoDataAt uses them to skip the alpha band.
	bands []int
}

// At returns sample band of pixel (x, y).
func (r *Raster) At(x, y, band int) float64 {
	return sampleFloat64(r.Data, r.DataType, (y*r.Width+x)*r.Bands+band)
}

// ComplexAt returns sample band of pixel (x, y) as a complex number.
func (r *Raster) ComplexAt(x, y, band int) complex128 {
	return sampleComplex(r.Data, r.DataType, (y*r.Width+x)*r.Bands+band)
}

// Float64s returns one band as float64 values in row-major order.
func (r *Raster) Float64s(band int) []float64 {
	out := make([]float64, r.Width*r.Height)
	for i := range out {
		out[i] = sampleFloat64(r.Data, r.DataType, i*r.Bands+band)
	}
	return out
}

// ReadOption configures ReadWindow.
type ReadOption func(*readOpts)

type readOpts struct {
	outW, outH int
	bands      []int
	overview   int  // -1: automatic
	native     bool // window in pixels of the selected overview, no resampling
	// reserve is memory the caller holds for the result beyond this
	// call's output; it counts against the operation budget.
	reserve uint64
}

// OutputSize resamples the window to w x h pixels with nearest neighbour,
// reading from the most suitable overview.
func OutputSize(w, h int) ReadOption { return func(o *readOpts) { o.outW, o.outH = w, h } }

// Bands selects bands by zero based index (default: all).
func Bands(idx ...int) ReadOption { return func(o *readOpts) { o.bands = idx } }

// FromOverview forces reading from overview level i (0 = full resolution,
// 1 = first overview, ...).
func FromOverview(i int) ReadOption { return func(o *readOpts) { o.overview = i } }

// ReadWindow reads a rectangle of the raster. Parts of the window outside
// the raster are filled with the nodata value (or zero) and masked: when
// the window extends beyond the raster, Raster.Mask is always set and is 0
// for every output pixel whose source lies outside.
//
// The call decodes blocks in batches of block rows and holds the output plus
// as many blocks as the operation budget allows (all of them with the
// default budget). The output and one batch must fit the operation budget
// (see WithMaxOperationBytes); otherwise the call fails with ErrTooLarge
// before reading anything.
func (ds *Dataset) ReadWindow(ctx context.Context, win Window, opts ...ReadOption) (*Raster, error) {
	o := readOpts{overview: -1}
	for _, fn := range opts {
		fn(&o)
	}
	if win.Width <= 0 || win.Height <= 0 {
		return nil, fmt.Errorf("geotiff: empty window %+v", win)
	}
	if o.outW <= 0 || o.outH <= 0 || o.native {
		o.outW, o.outH = win.Width, win.Height
	}
	main := ds.main
	if o.bands == nil {
		o.bands = make([]int, main.spp)
		for i := range o.bands {
			o.bands[i] = i
		}
	}
	for _, b := range o.bands {
		if b < 0 || b >= main.spp {
			return nil, fmt.Errorf("geotiff: band %d out of range (%d bands)", b, main.spp)
		}
	}
	img := ds.pickImage(win, o)
	// Samples are copied as stored in the selected image; overviews are
	// only accepted with the data type of the full resolution image.
	dt := img.dataType
	nb := len(o.bands)
	budget := uint64(ds.maxOp)
	size, ok := mulBytes(o.outW, o.outH, nb, dt.Size())
	if !ok || size > budget || size > math.MaxInt {
		return nil, fmt.Errorf("%w: window output of %d x %d pixels with %d bands of %s (budget %d bytes, see WithMaxOperationBytes)",
			ErrTooLarge, o.outW, o.outH, nb, dt, budget)
	}
	if img.cmykPlanar {
		// CMYK to RGBA needs all four planes: read them, convert, select.
		if len(o.bands) != 4 || o.bands[0] != 0 || o.bands[1] != 1 || o.bands[2] != 2 || o.bands[3] != 3 {
			reserve, ok := addBytes(o.reserve, size)
			if !ok {
				return nil, fmt.Errorf("%w: window output", ErrTooLarge)
			}
			full, err := ds.ReadWindow(ctx, win, OutputSize(o.outW, o.outH), Bands(0, 1, 2, 3), FromOverview(ds.imageLevel(img)),
				func(n *readOpts) { n.native, n.reserve = o.native, reserve })
			if err != nil {
				return nil, err
			}
			return full.selectBands(o.bands), nil
		}
	}
	mask := ds.mask
	if img != main {
		mask = ds.maskOvr[img]
	}
	w := &windowRead{ds: ds, img: img, mask: mask, bands: o.bands, ss: dt.Size(), per: img.across * img.down, alphaIdx: -1}
	w.inPlanes = make([]bool, img.spp)
	w.planes = []int{0}
	if img.planar == 2 {
		w.planes = w.planes[:0]
		for _, b := range o.bands {
			if !w.inPlanes[b] {
				w.inPlanes[b] = true
				w.planes = append(w.planes, b)
			}
		}
		if ds.alpha >= 0 && ds.alpha < img.spp && !w.inPlanes[ds.alpha] {
			// The alpha plane decides the mask even when not selected.
			w.inPlanes[ds.alpha] = true
			w.planes = append(w.planes, ds.alpha)
		}
	}
	for k, b := range o.bands {
		if b == ds.alpha {
			w.alphaIdx = k
		}
	}

	// Memory that lives for the whole call: output samples and mask,
	// source index arrays, the caller's reserve and one mask block. The
	// rest of the budget is for the blocks of one group of block columns.
	fixed, ok := sumBytes(size, uint64(o.outW)*uint64(o.outH), 8*uint64(o.outW), 8*uint64(o.outH), o.reserve)
	if ok && mask != nil {
		mc, mok := blockCost(mask, 1)
		fixed, ok = sumBytes(fixed, mc)
		ok = ok && mok
	}
	unit, uok := blockCost(img, len(w.planes))
	if !ok || !uok || fixed > budget || unit > budget-fixed {
		return nil, fmt.Errorf("%w: window needs %d bytes for its output and %d bytes per block column (budget %d bytes, see WithMaxOperationBytes)",
			ErrTooLarge, fixed, unit, budget)
	}
	w.avail = budget - fixed
	groupCols := w.avail / unit

	r := &Raster{Width: o.outW, Height: o.outH, Bands: nb, DataType: dt, Data: make([]byte, size),
		bands: append([]int(nil), o.bands...)}
	w.r = r
	if ds.geo.ok {
		gt := ds.geo.gt
		sx, sy := float64(win.Width)/float64(o.outW), float64(win.Height)/float64(o.outH)
		c0, r0 := float64(win.Col), float64(win.Row)
		if o.native {
			// Pixels of the overview: scale the transform by its ratio.
			sx, sy = float64(main.width)/float64(img.width), float64(main.height)/float64(img.height)
			c0, r0 = c0*sx, r0*sy
		}
		x0, y0 := gt.Apply(c0, r0)
		r.GeoTransform = GeoTransform{x0, gt[1] * sx, gt[2] * sy, y0, gt[4] * sx, gt[5] * sy}
	}
	ds.noDataFill().fill(r.Data, dt, o.outW*o.outH*nb)

	// Source pixel for every output column and row (nearest neighbour,
	// sampling at output pixel centres), -1 when outside the image.
	fx := float64(img.width) / float64(main.width)
	fy := float64(img.height) / float64(main.height)
	if o.native {
		fx, fy = 1, 1
	}
	w.cols = make([]int, o.outW)
	for x := range w.cols {
		c := int(math.Floor((float64(win.Col) + (float64(x)+0.5)*float64(win.Width)/float64(o.outW)) * fx))
		if c < 0 || c >= img.width {
			c = -1
		}
		w.cols[x] = c
	}
	w.rows = make([]int, o.outH)
	for y := range w.rows {
		rr := int(math.Floor((float64(win.Row) + (float64(y)+0.5)*float64(win.Height)/float64(o.outH)) * fy))
		if rr < 0 || rr >= img.height {
			rr = -1
		}
		w.rows[y] = rr
	}
	// The window extends beyond the raster when it does in pixels of the
	// full resolution image (of the selected overview with native).
	bw, bh := main.width, main.height
	if o.native {
		bw, bh = img.width, img.height
	}
	beyond := win.Col < 0 || win.Row < 0 || win.Width > bw-win.Col || win.Height > bh-win.Row
	switch {
	case mask != nil || ds.alpha >= 0:
		// fillMask sets the pixels inside the raster.
		r.Mask = make([]byte, o.outW*o.outH)
	case beyond:
		w.initMask()
	}

	// Source rows and columns grow with the output position, so every
	// block row and column maps to one contiguous run of output pixels.
	colSpans := blockSpans(w.cols, img.blockW)
	rowSpans := blockSpans(w.rows, img.blockH)
	if n := uint64(len(colSpans)); n > 0 && groupCols >= n {
		// Whole block rows fit: fetch as many of them in one parallel
		// batch as the budget holds (all of them with the default
		// budget), which keeps remote reads to few round trips.
		batch := int(min(w.avail/(unit*n), uint64(len(rowSpans))))
		for i := 0; i < len(rowSpans); i += batch {
			if err := w.group(ctx, rowSpans[i:min(i+batch, len(rowSpans))], colSpans); err != nil {
				return nil, err
			}
		}
	} else if n > 0 {
		// A block row exceeds the budget: split it into column groups.
		g := int(groupCols)
		for i := range rowSpans {
			for k := 0; k < len(colSpans); k += g {
				if err := w.group(ctx, rowSpans[i:i+1], colSpans[k:min(k+g, len(colSpans))]); err != nil {
					return nil, err
				}
			}
		}
	}
	if img.cmykPlanar {
		cmykToRGBA(r.Data)
	}
	return r, nil
}

// ReadOverviewWindow reads a window given in pixel coordinates of overview
// level (0 = full resolution, 1 = first overview, ...) without resampling.
// Renderers that map coordinates to overview pixels themselves use it to
// sample exactly the pixels GDAL would. Supported options: Bands.
func (ds *Dataset) ReadOverviewWindow(ctx context.Context, level int, win Window, opts ...ReadOption) (*Raster, error) {
	if level < 0 || level > len(ds.overviews) {
		return nil, fmt.Errorf("geotiff: overview level %d out of range (%d overviews)", level, len(ds.overviews))
	}
	opts = append(opts, FromOverview(level), func(o *readOpts) { o.native = true })
	return ds.ReadWindow(ctx, win, opts...)
}

// OverviewSize returns the size of overview level (0 = full resolution).
func (ds *Dataset) OverviewSize(level int) (w, h int) {
	if level <= 0 || level > len(ds.overviews) {
		return ds.main.width, ds.main.height
	}
	return ds.overviews[level-1].width, ds.overviews[level-1].height
}

// windowRead holds the state of one ReadWindow call.
type windowRead struct {
	ds        *Dataset
	img, mask *Image
	r         *Raster
	bands     []int
	// planes are the planes read for planar-separate images: the selected
	// bands plus the alpha band; {0} for pixel interleaved images.
	planes   []int
	inPlanes []bool // per sample: listed in planes
	rows     []int
	cols     []int
	ss, per  int
	alphaIdx int    // position of the alpha band in bands, -1 if absent
	avail    uint64 // budget left for blocks held at the same time
}

// span is a run [lo, hi) of output rows or columns that read from block
// row or column b.
type span struct{ b, lo, hi int }

// blockSpans groups source positions (-1: outside) by block.
func blockSpans(src []int, size int) []span {
	var out []span
	for i, s := range src {
		if s < 0 {
			continue
		}
		b := s / size
		if n := len(out); n > 0 && out[n-1].b == b && out[n-1].hi == i {
			out[n-1].hi = i + 1
			continue
		}
		out = append(out, span{b, i, i + 1})
	}
	return out
}

// group copies the output pixels of block rows rss and block columns grp
// and computes their mask. The blocks are fetched in one parallel batch
// and released when it returns.
func (w *windowRead) group(ctx context.Context, rss, grp []span) error {
	img := w.img
	need := make(map[int]struct{}, len(rss)*len(grp)*len(w.planes))
	for _, rs := range rss {
		for _, cs := range grp {
			for _, p := range w.planes {
				need[p*w.per+rs.b*img.across+cs.b] = struct{}{}
			}
		}
	}
	local, err := w.ds.prefetch(ctx, img, need)
	if err != nil {
		return err
	}
	w.ds.notePinned(len(local))
	for _, rs := range rss {
		if err := w.blockRow(ctx, rs, grp, local); err != nil {
			return err
		}
	}
	return nil
}

// blockRow copies the output pixels of block row rs and block columns grp
// from the fetched blocks and computes their mask.
func (w *windowRead) blockRow(ctx context.Context, rs span, grp []span, local map[int]*block) error {
	img, r := w.img, w.r
	nb, ss := len(w.bands), w.ss
	for y := rs.lo; y < rs.hi; y++ {
		iy := w.rows[y] % img.blockH
		for _, cs := range grp {
			bi := rs.b*img.across + cs.b
			if img.planar == 2 {
				for k, band := range w.bands {
					b := local[band*w.per+bi]
					row := iy * b.w
					for x := cs.lo; x < cs.hi; x++ {
						si := (row + w.cols[x]%img.blockW) * ss
						dst := ((y*r.Width+x)*nb + k) * ss
						copy(r.Data[dst:dst+ss], b.data[si:si+ss])
					}
				}
				continue
			}
			b := local[bi]
			for x := cs.lo; x < cs.hi; x++ {
				base := (iy*b.w + w.cols[x]%img.blockW) * b.spp
				dst := (y*r.Width + x) * nb
				for k, band := range w.bands {
					si := (base + band) * ss
					copy(r.Data[(dst+k)*ss:(dst+k+1)*ss], b.data[si:si+ss])
				}
			}
		}
	}
	// Blocks with a codec validity bitmap (LERC masks) make the mask
	// necessary even without an internal mask or alpha band.
	codecMask := false
	for _, cs := range grp {
		for _, p := range w.planes {
			if local[p*w.per+rs.b*img.across+cs.b].valid != nil {
				codecMask = true
			}
		}
	}
	if codecMask && r.Mask == nil {
		// Earlier groups had neither bitmaps nor a mask or alpha band, so
		// all their pixels inside the image are valid. This group's pixels
		// are overwritten below.
		w.initMask()
	}
	if !codecMask && w.mask == nil && w.ds.alpha < 0 {
		// A mask set by initMask already holds 255 for these pixels.
		return nil
	}
	return w.fillMask(ctx, rs, grp, local, codecMask)
}

// initMask allocates the mask with 255 for the pixels inside the image
// and 0 outside. It serves datasets without internal mask and alpha band,
// whose pixels inside are valid unless a codec validity bitmap says
// otherwise.
func (w *windowRead) initMask() {
	r := w.r
	r.Mask = make([]byte, r.Width*r.Height)
	for y, rr := range w.rows {
		if rr < 0 {
			continue
		}
		for x, c := range w.cols {
			if c >= 0 {
				r.Mask[y*r.Width+x] = 255
			}
		}
	}
}

// fillMask computes the mask of the group's pixels from the codec validity
// bitmaps (when codec is set), the internal mask and the alpha band.
func (w *windowRead) fillMask(ctx context.Context, rs span, grp []span, local map[int]*block, codec bool) error {
	img, r, ds := w.img, w.r, w.ds
	var held uint64
	for _, b := range local {
		held += uint64(b.bytes())
	}
	// Planes outside w.planes are fetched only for pixels that every listed
	// plane marks invalid. They are memoized for this group as long as they
	// fit the budget left.
	var extra map[int]*block
	var extraBytes uint64
	getPlane := func(idx int) (*block, error) {
		if b, ok := extra[idx]; ok {
			return b, nil
		}
		b, err := ds.block(ctx, img, idx)
		if err != nil {
			return nil, err
		}
		sz := uint64(b.bytes())
		if held+extraBytes+sz > w.avail {
			extra, extraBytes = nil, 0
		}
		if held+sz <= w.avail {
			if extra == nil {
				extra = map[int]*block{}
			}
			extra[idx] = b
			extraBytes += sz
			ds.notePinned(len(local) + len(extra))
		}
		return b, nil
	}
	mask := w.mask
	var mblk *block
	midx := -1
	for y := rs.lo; y < rs.hi; y++ {
		rr := w.rows[y]
		iy := rr % img.blockH
		for _, cs := range grp {
			bi := rs.b*img.across + cs.b
			for x := cs.lo; x < cs.hi; x++ {
				c := w.cols[x]
				ix := c % img.blockW
				valid := true
				if codec {
					inv, err := w.codecInvalid(bi, ix, iy, local, getPlane)
					if err != nil {
						return err
					}
					valid = !inv
				}
				if valid && mask != nil {
					mc := c * mask.width / img.width
					mr := rr * mask.height / img.height
					if idx := (mr/mask.blockH)*mask.across + mc/mask.blockW; idx != midx {
						b, err := ds.block(ctx, mask, idx)
						if err != nil {
							return err
						}
						mblk, midx = b, idx
					}
					valid = mblk.at(mc%mask.blockW, mr%mask.blockH, 0) != 0
				}
				if valid && ds.alpha >= 0 {
					var a float64
					switch {
					case w.alphaIdx >= 0:
						a = r.At(x, y, w.alphaIdx)
					case img.planar == 2:
						a = local[ds.alpha*w.per+bi].at(ix, iy, 0)
					default:
						a = local[bi].at(ix, iy, ds.alpha)
					}
					valid = a != 0
				}
				v := byte(0)
				if valid {
					v = 255
				}
				r.Mask[y*r.Width+x] = v
			}
		}
	}
	return nil
}

// codecInvalid reports whether the codec validity bitmaps mark pixel
// (ix, iy) of block bi invalid, with the rule of Dataset.codecInvalid. The
// planes already held decide first; others are fetched with get only when
// all of those mark the pixel invalid.
func (w *windowRead) codecInvalid(bi, ix, iy int, local map[int]*block, get func(int) (*block, error)) (bool, error) {
	if w.img.planar != 2 {
		return !local[bi].isValid(ix, iy), nil
	}
	for _, p := range w.planes {
		if local[p*w.per+bi].isValid(ix, iy) {
			return false, nil
		}
	}
	for s := 0; s < w.img.spp; s++ {
		if w.inPlanes[s] {
			continue
		}
		b, err := get(s*w.per + bi)
		if err != nil {
			return false, err
		}
		if b.isValid(ix, iy) {
			return false, nil
		}
	}
	return true, nil
}

// notePinned records n blocks held at the same time for the pinnedPeak
// test hook.
func (ds *Dataset) notePinned(n int) {
	for {
		p := ds.pinnedPeak.Load()
		if int64(n) <= p || ds.pinnedPeak.CompareAndSwap(p, int64(n)) {
			return
		}
	}
}

// blockCost returns the memory n decoded blocks of img take at most:
// samples, validity bitmap and the bookkeeping counted by block.bytes.
func blockCost(img *Image, n int) (uint64, bool) {
	px, ok1 := mulBytes(img.blockW, img.blockH)
	data, ok2 := mulBytes(img.blockW, img.blockH, img.blockSamples(), img.dataType.Size())
	if !ok1 || !ok2 {
		return 0, false
	}
	one, ok := sumBytes(data, (px+63)/64*8, 64)
	if !ok {
		return 0, false
	}
	hi, lo := bits.Mul64(one, uint64(max(n, 0)))
	return lo, hi == 0
}

// mulBytes multiplies non-negative factors and reports false on overflow
// of 64 bits or a negative factor.
func mulBytes(fs ...int) (uint64, bool) {
	p := uint64(1)
	for _, f := range fs {
		if f < 0 {
			return 0, false
		}
		hi, lo := bits.Mul64(p, uint64(f))
		if hi != 0 {
			return 0, false
		}
		p = lo
	}
	return p, true
}

// sumBytes adds sizes and reports false on overflow.
func sumBytes(vs ...uint64) (uint64, bool) {
	var s, carry uint64
	for _, v := range vs {
		s, carry = bits.Add64(s, v, 0)
		if carry != 0 {
			return 0, false
		}
	}
	return s, true
}

// addBytes adds two sizes and reports false on overflow.
func addBytes(a, b uint64) (uint64, bool) { return sumBytes(a, b) }

// pickImage chooses the image to read a window from: the smallest overview
// whose resolution is still at least as fine as the requested output, like
// GDAL's default overview selection.
func (ds *Dataset) pickImage(win Window, o readOpts) *Image {
	if o.overview >= 0 {
		if o.overview == 0 || o.overview > len(ds.overviews) {
			return ds.main
		}
		return ds.overviews[o.overview-1]
	}
	factor := math.Min(float64(win.Width)/float64(o.outW), float64(win.Height)/float64(o.outH))
	best := ds.main
	for _, ov := range ds.overviews {
		f := float64(ds.main.width) / float64(ov.width)
		if f <= factor*1.0001 {
			best = ov
		}
	}
	return best
}

// imageLevel returns the overview level of img (0 for full resolution).
func (ds *Dataset) imageLevel(img *Image) int {
	for i, ov := range ds.overviews {
		if ov == img {
			return i + 1
		}
	}
	return 0
}

// selectBands returns a raster holding only the given bands of r.
func (r *Raster) selectBands(bands []int) *Raster {
	out := *r
	out.Bands = len(bands)
	out.bands = make([]int, len(bands))
	for k, b := range bands {
		out.bands[k] = b
		if r.bands != nil {
			out.bands[k] = r.bands[b]
		}
	}
	ss := r.DataType.Size()
	n := r.Width * r.Height
	out.Data = make([]byte, n*len(bands)*ss)
	for i := 0; i < n; i++ {
		for k, b := range bands {
			copy(out.Data[(i*len(bands)+k)*ss:], r.Data[(i*r.Bands+b)*ss:(i*r.Bands+b+1)*ss])
		}
	}
	return &out
}
