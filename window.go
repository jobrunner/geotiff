package geotiff

import (
	"context"
	"fmt"
	"math"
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
	// Mask holds one byte per pixel, 0 for pixels invalid according to the
	// codec's validity mask (LERC), the internal mask or the alpha band,
	// 255 otherwise. It is nil when the dataset has neither an internal
	// mask nor an alpha band and no block read for the window carries a
	// codec validity mask with invalid pixels.
	Mask []byte
	// GeoTransform georeferences the raster (zero if the dataset has none).
	GeoTransform GeoTransform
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
}

// OutputSize resamples the window to w x h pixels with nearest neighbour,
// reading from the most suitable overview.
func OutputSize(w, h int) ReadOption { return func(o *readOpts) { o.outW, o.outH = w, h } }

// Bands selects bands by zero based index (default: all).
func Bands(idx ...int) ReadOption { return func(o *readOpts) { o.bands = idx } }

// FromOverview forces reading from overview level i (0 = full resolution,
// 1 = first overview, ...).
func FromOverview(i int) ReadOption { return func(o *readOpts) { o.overview = i } }

// maxWindowBytes bounds the output size of a single ReadWindow call.
const maxWindowBytes = 2 << 30

// ReadWindow reads a rectangle of the raster. Parts of the window outside
// the raster are filled with the nodata value (or zero) and masked.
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
	size := int64(o.outW) * int64(o.outH) * int64(nb) * int64(dt.Size())
	if size > maxWindowBytes {
		return nil, fmt.Errorf("geotiff: window of %d bytes exceeds limit", size)
	}
	if img.cmykPlanar {
		// CMYK to RGBA needs all four planes: read them, convert, select.
		if len(o.bands) != 4 || o.bands[0] != 0 || o.bands[1] != 1 || o.bands[2] != 2 || o.bands[3] != 3 {
			full, err := ds.ReadWindow(ctx, win, OutputSize(o.outW, o.outH), Bands(0, 1, 2, 3), FromOverview(ds.imageLevel(img)),
				func(n *readOpts) { n.native = o.native })
			if err != nil {
				return nil, err
			}
			return full.selectBands(o.bands), nil
		}
	}
	r := &Raster{Width: o.outW, Height: o.outH, Bands: nb, DataType: dt, Data: make([]byte, size)}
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
	mask := ds.mask
	if img != main {
		mask = ds.maskOvr[img]
	}
	if mask != nil || ds.alpha >= 0 {
		r.Mask = make([]byte, o.outW*o.outH)
	}
	if ds.nodata != nil && *ds.nodata != 0 {
		n := o.outW * o.outH * nb
		for i := 0; i < n; i++ {
			putSampleFloat64(r.Data, dt, i, *ds.nodata)
		}
	}

	// Source pixel for every output column and row (nearest neighbour,
	// sampling at output pixel centres), -1 when outside the image.
	fx := float64(img.width) / float64(main.width)
	fy := float64(img.height) / float64(main.height)
	if o.native {
		fx, fy = 1, 1
	}
	cols := make([]int, o.outW)
	for x := range cols {
		c := int(math.Floor((float64(win.Col) + (float64(x)+0.5)*float64(win.Width)/float64(o.outW)) * fx))
		if c < 0 || c >= img.width {
			c = -1
		}
		cols[x] = c
	}
	rows := make([]int, o.outH)
	for y := range rows {
		rr := int(math.Floor((float64(win.Row) + (float64(y)+0.5)*float64(win.Height)/float64(o.outH)) * fy))
		if rr < 0 || rr >= img.height {
			rr = -1
		}
		rows[y] = rr
	}

	// Collect and prefetch the blocks needed.
	per := img.across * img.down
	need := map[int]struct{}{}
	planes := []int{0}
	if img.planar == 2 {
		planes = o.bands
	}
	for _, rr := range rows {
		if rr < 0 {
			continue
		}
		by := rr / img.blockH
		prev := -1
		for _, c := range cols {
			if c < 0 || c/img.blockW == prev {
				continue
			}
			prev = c / img.blockW
			for _, p := range planes {
				need[p*per+by*img.across+prev] = struct{}{}
			}
		}
	}
	local, err := ds.prefetch(ctx, img, need)
	if err != nil {
		return nil, err
	}

	// Blocks used by this call, so that the shared cache is consulted once
	// per block rather than once per pixel (and so that blocks larger than
	// the cache still decode only once).
	getBlock := func(idx int) (*block, error) {
		if b, ok := local[idx]; ok {
			return b, nil
		}
		b, err := ds.block(ctx, img, idx)
		if err == nil {
			local[idx] = b
		}
		return b, err
	}
	ss := dt.Size()
	for y, rr := range rows {
		if rr < 0 {
			continue
		}
		by, iy := rr/img.blockH, rr%img.blockH
		for x, c := range cols {
			if c < 0 {
				continue
			}
			bx, ix := c/img.blockW, c%img.blockW
			dst := (y*o.outW + x) * nb
			if img.planar == 2 {
				for k, band := range o.bands {
					b, err := getBlock(band*per + by*img.across + bx)
					if err != nil {
						return nil, err
					}
					si := iy*b.w + ix
					copy(r.Data[(dst+k)*ss:(dst+k+1)*ss], b.data[si*ss:(si+1)*ss])
				}
				continue
			}
			b, err := getBlock(by*img.across + bx)
			if err != nil {
				return nil, err
			}
			base := (iy*b.w + ix) * b.spp
			for k, band := range o.bands {
				si := base + band
				copy(r.Data[(dst+k)*ss:(dst+k+1)*ss], b.data[si*ss:(si+1)*ss])
			}
		}
	}

	if img.cmykPlanar {
		cmykToRGBA(r.Data)
	}
	// Blocks with a codec validity bitmap (LERC masks) make the mask
	// necessary even without an internal mask or alpha band.
	codecMask := false
	for _, b := range local {
		if b.valid != nil {
			codecMask = true
			break
		}
	}
	if codecMask && r.Mask == nil {
		r.Mask = make([]byte, o.outW*o.outH)
	}
	if r.Mask != nil {
		var get func(int) (*block, error)
		if codecMask {
			get = getBlock
		}
		if err := ds.fillMask(ctx, img, mask, r, rows, cols, o.bands, get); err != nil {
			return nil, err
		}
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

// fillMask computes the validity mask of a window from the codec validity
// bitmaps, the internal mask and the alpha band. getBlock, when not nil,
// returns block idx of img and enables the check of the codec bitmaps.
func (ds *Dataset) fillMask(ctx context.Context, img, mask *Image, r *Raster, rows, cols, bands []int,
	getBlock func(idx int) (*block, error)) error {
	alphaIdx := -1
	for k, b := range bands {
		if b == ds.alpha {
			alphaIdx = k
		}
	}
	for y, rr := range rows {
		for x, c := range cols {
			i := y*r.Width + x
			if rr < 0 || c < 0 {
				continue
			}
			valid := true
			if getBlock != nil {
				inv, err := ds.codecInvalid(img, c, rr, getBlock)
				if err != nil {
					return err
				}
				valid = !inv
			}
			if valid && mask != nil {
				mc := c * mask.width / img.width
				mr := rr * mask.height / img.height
				b, err := ds.block(ctx, mask, (mr/mask.blockH)*mask.across+mc/mask.blockW)
				if err != nil {
					return err
				}
				valid = b.at(mc%mask.blockW, mr%mask.blockH, 0) != 0
			}
			if valid && ds.alpha >= 0 {
				var a float64
				if alphaIdx >= 0 {
					a = r.At(x, y, alphaIdx)
				} else {
					vals := make([]float64, img.spp)
					if _, err := ds.pixelValues(ctx, img, c, rr, vals); err != nil {
						return err
					}
					a = vals[ds.alpha]
				}
				valid = a != 0
			}
			if valid {
				r.Mask[i] = 255
			}
		}
	}
	return nil
}

// pixelValues reads one pixel without classification.
func (ds *Dataset) pixelValues(ctx context.Context, img *Image, col, row int, dst []float64) ([]float64, error) {
	bx, by := col/img.blockW, row/img.blockH
	bi := by*img.across + bx
	if img.planar == 2 {
		per := img.across * img.down
		for s := 0; s < img.spp; s++ {
			b, err := ds.block(ctx, img, s*per+bi)
			if err != nil {
				return nil, err
			}
			dst[s] = b.at(col%img.blockW, row%img.blockH, 0)
		}
		return dst, nil
	}
	b, err := ds.block(ctx, img, bi)
	if err != nil {
		return nil, err
	}
	for s := 0; s < img.spp; s++ {
		dst[s] = b.at(col%img.blockW, row%img.blockH, s)
	}
	return dst, nil
}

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
