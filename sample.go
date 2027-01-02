package geotiff

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"sync"
)

// Status classifies the result of a point query. It keeps apart the three
// reasons a query can come back without a usable value, which a consumer
// usually has to treat differently.
type Status int

const (
	// Outside means the location is not covered by the raster at all.
	Outside Status = iota
	// NoData means the location is covered, but the pixel is marked as
	// having no data: by the codec's validity mask (LERC), the internal
	// mask, a zero alpha value or the nodata value (all bands except the
	// alpha band), checked in this order.
	NoData
	// Valid means the pixel holds data.
	Valid
)

// String returns "outside", "nodata" or "valid".
func (s Status) String() string {
	switch s {
	case Outside:
		return "outside"
	case NoData:
		return "nodata"
	case Valid:
		return "valid"
	}
	return "unknown"
}

// PixelValue is the result of a point query.
type PixelValue struct {
	// Col and Row are the pixel containing the location. They are set even
	// for locations outside the raster.
	Col, Row int
	// Values holds the raw value of every band (nil when Status is Outside).
	// Apply BandMetadata Scale/Offset for physical values.
	Values []float64
	Status Status
}

// SamplePixel returns the band values of pixel (col, row) of the full
// resolution image.
func (ds *Dataset) SamplePixel(ctx context.Context, col, row int) (PixelValue, error) {
	s := PixelValue{Col: col, Row: row}
	if col < 0 || row < 0 || col >= ds.main.width || row >= ds.main.height {
		return s, nil
	}
	s.Values = make([]float64, ds.main.spp)
	st, err := ds.pixelInto(ctx, ds.main, col, row, s.Values)
	if err != nil {
		return PixelValue{}, err
	}
	s.Status = st
	return s, nil
}

// Sample returns the band values of the pixel containing the map
// coordinate (x, y), given in the raster's CRS. Nearest neighbour: the pixel
// whose area contains the point is returned.
func (ds *Dataset) Sample(ctx context.Context, x, y float64) (PixelValue, error) {
	col, row, err := ds.pixelOf(x, y)
	if err != nil {
		return PixelValue{}, err
	}
	return ds.SamplePixel(ctx, col, row)
}

// SampleInto is the allocation free variant of Sample: it writes the band
// values into dst, which must have room for BandCount values.
func (ds *Dataset) SampleInto(ctx context.Context, x, y float64, dst []float64) (Status, error) {
	col, row, err := ds.pixelOf(x, y)
	if err != nil {
		return Outside, err
	}
	if col < 0 || row < 0 || col >= ds.main.width || row >= ds.main.height {
		return Outside, nil
	}
	return ds.pixelInto(ctx, ds.main, col, row, dst)
}

// pixelOf maps a coordinate to the containing pixel. Points exactly on the
// right or bottom edge of the raster belong to the last column or row.
func (ds *Dataset) pixelOf(x, y float64) (int, int, error) {
	if !ds.geo.ok {
		return 0, 0, ErrNoGeoreference
	}
	fc, fr := ds.fractionalPixel(x, y)
	if math.IsNaN(fc) || math.IsNaN(fr) || math.Abs(fc) > 1<<40 || math.Abs(fr) > 1<<40 {
		return -1, -1, nil
	}
	col, row := int(math.Floor(fc)), int(math.Floor(fr))
	if fc == float64(ds.main.width) {
		col--
	}
	if fr == float64(ds.main.height) {
		row--
	}
	return col, row, nil
}

// blockGetter returns block idx of img: of the image itself, or of its
// internal mask when img is that mask.
type blockGetter func(img *Image, idx int) (*block, error)

// pixelInto reads all bands of one pixel of img into dst and classifies it,
// fetching blocks through the cache.
func (ds *Dataset) pixelInto(ctx context.Context, img *Image, col, row int, dst []float64) (Status, error) {
	return ds.pixelFrom(func(im *Image, idx int) (*block, error) { return ds.block(ctx, im, idx) }, img, col, row, dst)
}

// pixelFrom is pixelInto with the blocks supplied by get, which is the only
// place blocks come from: image blocks, the planes of a separate planar
// pixel and the blocks of the internal mask.
func (ds *Dataset) pixelFrom(get blockGetter, img *Image, col, row int, dst []float64) (Status, error) {
	bx, by := col/img.blockW, row/img.blockH
	ix, iy := col%img.blockW, row%img.blockH
	bi := by*img.across + bx
	// Int64 and Uint64 samples are compared with the nodata value before
	// the conversion to float64, which is not exact beyond 2^53.
	exact := img.dataType == Int64 || img.dataType == Uint64
	exactND := ds.nodata != nil
	compared := false // a non-alpha sample took part in exactND
	var codecValid bool
	if img.planar == 2 {
		per := img.across * img.down
		for s := 0; s < img.spp && s < len(dst); s++ {
			b, err := get(img, s*per+bi)
			if err != nil {
				return Outside, err
			}
			dst[s] = b.at(ix, iy, 0)
			if exact && s != ds.alpha {
				exactND = exactND && ds.noDataSample(b.data, b.dt, (iy*b.w+ix)*b.spp)
				compared = true
			}
			codecValid = codecValid || b.isValid(ix, iy)
		}
		if img.cmykPlanar && len(dst) >= 4 {
			cmykToRGBAFloat(dst)
		}
		if !codecValid && len(dst) < img.spp {
			// Planes beyond dst were not read; any of them may be valid.
			inv, err := ds.codecInvalid(img, col, row, func(idx int) (*block, error) { return get(img, idx) })
			if err != nil {
				return Outside, err
			}
			codecValid = !inv
		}
	} else {
		b, err := get(img, bi)
		if err != nil {
			return Outside, err
		}
		base := (iy*b.w + ix) * b.spp
		for s := 0; s < b.spp && s < len(dst); s++ {
			dst[s] = sampleFloat64(b.data, b.dt, base+s)
			if exact && s != ds.alpha {
				exactND = exactND && ds.noDataSample(b.data, b.dt, base+s)
				compared = true
			}
		}
		codecValid = b.isValid(ix, iy)
	}
	if !codecValid {
		return NoData, nil
	}
	vals := dst[:min(len(dst), img.spp)]
	nodata := compared && exactND
	if !exact {
		nodata = ds.noDataPixel(vals)
	}
	return ds.classify(get, img, col, row, vals, nodata)
}

// codecInvalid reports whether the codec validity bitmaps (LERC masks) of
// the blocks holding pixel (col, row) of img mark it invalid. With separate
// planes the pixel is invalid only when every plane marks it invalid, the
// rule the LERC decoder applies to one blob per sample (see
// codec.Params.Valid). get returns block idx of img.
func (ds *Dataset) codecInvalid(img *Image, col, row int, get func(idx int) (*block, error)) (bool, error) {
	bi := (row/img.blockH)*img.across + col/img.blockW
	ix, iy := col%img.blockW, row%img.blockH
	planes, per := 1, 0
	if img.planar == 2 {
		planes, per = img.spp, img.across*img.down
	}
	for s := 0; s < planes; s++ {
		b, err := get(s*per + bi)
		if err != nil {
			return false, err
		}
		if b.isValid(ix, iy) {
			return false, nil
		}
	}
	return true, nil
}

// classify decides between Valid and NoData for a decoded pixel. nodata
// reports whether the pixel's bands equal the nodata value (the rule of
// noDataPixel, exact for Int64 and Uint64).
func (ds *Dataset) classify(get blockGetter, img *Image, col, row int, vals []float64, nodata bool) (Status, error) {
	if ds.alpha >= 0 && ds.alpha < len(vals) && vals[ds.alpha] == 0 {
		return NoData, nil
	}
	mask := ds.mask
	if img != ds.main {
		mask = ds.maskOvr[img]
	}
	if mask != nil {
		b, err := get(mask, (row/mask.blockH)*mask.across+col/mask.blockW)
		if err != nil {
			return Outside, err
		}
		if b.at(col%mask.blockW, row%mask.blockH, 0) == 0 {
			return NoData, nil
		}
	}
	if nodata {
		return NoData, nil
	}
	return Valid, nil
}

// noDataPixel reports whether every band value in vals equals the dataset's
// nodata value. The alpha band is skipped, and the result is false when the
// dataset has no nodata value or vals holds no band besides the alpha band.
// Only the values are examined: the codec validity bitmap, the internal mask
// and alpha == 0 are handled by the callers. SamplePixel uses it for every
// data type except Int64 and Uint64, whose values beyond 2^53 are not exact
// as float64 and are compared on the stored integers instead.
func (ds *Dataset) noDataPixel(vals []float64) bool {
	if ds.nodata == nil {
		return false
	}
	compared := false
	for i, v := range vals {
		if i == ds.alpha {
			continue
		}
		if !ds.isNoData(v) {
			return false
		}
		compared = true
	}
	return compared
}

// NoDataAt reports whether pixel (x, y) of r, a raster returned by
// [Dataset.ReadWindow] or [Dataset.ReadOverviewWindow] of ds, equals the
// nodata value on every band except the alpha band, compared on the stored
// samples. Int64 and Uint64 samples are compared as integers with the exact
// nodata value. Band k of r is the band ReadWindow selected for it; the
// alpha band is skipped, and a raster holding only the alpha band is never
// nodata (it is false). For a Raster built by the caller, band k of r is
// band k of the dataset. r.Mask is not examined.
func (ds *Dataset) NoDataAt(r *Raster, x, y int) bool {
	if ds.nodata == nil {
		return false
	}
	base := (y*r.Width + x) * r.Bands
	compared := false
	for k := 0; k < r.Bands; k++ {
		band := k
		if r.bands != nil {
			band = r.bands[k]
		}
		if band == ds.alpha {
			continue
		}
		if !ds.noDataSample(r.Data, r.DataType, base+k) {
			return false
		}
		compared = true
	}
	return compared
}

// SampleBatch queries many map coordinates (in the raster's CRS) at once.
// Pixels are grouped by block so every block is fetched and decoded at most
// once, and distinct blocks are loaded in parallel, which matters for remote
// files. Points are evaluated from the blocks fetched for them, so the
// result does not depend on the block cache keeping them.
//
// The blocks held at the same time stay within the operation budget (see
// WithMaxOperationBytes). A batch that needs more distinct blocks is
// processed in chunks of blocks, ordered by block, so a block is still read
// once; only a block shared through the internal mask can be read again by
// a later chunk. SampleBatch fails with ErrTooLarge, and returns no
// results, only when the blocks of a single point exceed the budget.
func (ds *Dataset) SampleBatch(ctx context.Context, pts []Point) ([]PixelValue, error) {
	if !ds.geo.ok {
		return nil, ErrNoGeoreference
	}
	out := make([]PixelValue, len(pts))
	img, mask := ds.main, ds.mask
	per := img.across * img.down
	planes := 1
	if img.planar == 2 {
		planes = img.spp
	}
	type batchPoint struct{ i, col, row, bi, mi int }
	var todo []batchPoint
	for i, p := range pts {
		col, row, _ := ds.pixelOf(p.X, p.Y)
		out[i] = PixelValue{Col: col, Row: row}
		if col < 0 || row < 0 || col >= img.width || row >= img.height {
			continue
		}
		bp := batchPoint{i: i, col: col, row: row, bi: (row/img.blockH)*img.across + col/img.blockW, mi: -1}
		if mask != nil {
			bp.mi = (row/mask.blockH)*mask.across + col/mask.blockW
		}
		todo = append(todo, bp)
	}
	slices.SortStableFunc(todo, func(a, b batchPoint) int {
		if a.bi != b.bi {
			return a.bi - b.bi
		}
		return a.mi - b.mi
	})

	budget := uint64(ds.maxOp)
	// fits reports whether nImg blocks of img and nMask mask blocks can be
	// held at once.
	fits := func(nImg, nMask int) bool {
		cost, ok := blockCost(img, nImg)
		if mask != nil {
			mc, mok := blockCost(mask, nMask)
			var sok bool
			cost, sok = sumBytes(cost, mc)
			ok = ok && mok && sok
		}
		return ok && cost <= budget
	}

	var (
		chunk []batchPoint
		bis   = map[int]struct{}{}
		mis   = map[int]struct{}{}
		flush = func() error {
			need := make(map[int]struct{}, len(bis)*planes+len(mis))
			for bi := range bis {
				for s := 0; s < planes; s++ {
					need[s*per+bi] = struct{}{}
				}
			}
			for mi := range mis {
				need[-1-mi] = struct{}{}
			}
			got, err := ds.prefetch(ctx, img, need)
			if err != nil {
				return err
			}
			ds.notePinned(len(got))
			get := func(im *Image, idx int) (*block, error) {
				k := idx
				if im == mask {
					k = -1 - idx
				}
				if b := got[k]; b != nil {
					return b, nil
				}
				return nil, errors.New("geotiff: internal error: SampleBatch block was not prefetched")
			}
			for _, bp := range chunk {
				s := &out[bp.i]
				s.Values = make([]float64, img.spp)
				st, err := ds.pixelFrom(get, img, bp.col, bp.row, s.Values)
				if err != nil {
					return err
				}
				s.Status = st
			}
			chunk = chunk[:0]
			clear(bis)
			clear(mis)
			return nil
		}
	)
	for _, bp := range todo {
		for {
			nImg, nMask := len(bis), len(mis)
			if _, ok := bis[bp.bi]; !ok {
				nImg++
			}
			if _, ok := mis[bp.mi]; bp.mi >= 0 && !ok {
				nMask++
			}
			if fits(nImg*planes, nMask) {
				break
			}
			if len(chunk) == 0 {
				return nil, fmt.Errorf("%w: the blocks of one point need more than the budget of %d bytes (see WithMaxOperationBytes)",
					ErrTooLarge, budget)
			}
			if err := flush(); err != nil {
				return nil, err
			}
		}
		chunk = append(chunk, bp)
		bis[bp.bi] = struct{}{}
		if bp.mi >= 0 {
			mis[bp.mi] = struct{}{}
		}
	}
	if len(chunk) > 0 {
		if err := flush(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// prefetchWorkers returns the number of blocks prefetch loads at the same
// time. It is a variable so that the allocation tests can load one block at
// a time: blocks loaded at the same time need one pooled decoder each, and
// how many that is depends on when the scheduler preempts a goroutine, even
// with GOMAXPROCS 1.
var prefetchWorkers = func() int { return max(4, runtime.GOMAXPROCS(0)) }

// prefetch loads blocks in parallel and returns them keyed like the input.
// Negative keys -1-i denote block i of the mask.
func (ds *Dataset) prefetch(ctx context.Context, img *Image, blocks map[int]struct{}) (map[int]*block, error) {
	got := make(map[int]*block, len(blocks))
	if len(blocks) <= 1 {
		for k := range blocks {
			b, err := ds.prefetchOne(ctx, img, k)
			if err != nil {
				return nil, err
			}
			got[k] = b
		}
		return got, nil
	}
	var gotMu sync.Mutex
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sem := make(chan struct{}, prefetchWorkers())
	var (
		wg       sync.WaitGroup
		once     sync.Once
		firstErr error
	)
	for k := range blocks {
		wg.Add(1)
		sem <- struct{}{}
		go func(k int) {
			defer wg.Done()
			defer func() { <-sem }()
			b, err := ds.prefetchOne(ctx, img, k)
			if err != nil {
				once.Do(func() { firstErr = err; cancel() })
				return
			}
			gotMu.Lock()
			got[k] = b
			gotMu.Unlock()
		}(k)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return got, nil
}

func (ds *Dataset) prefetchOne(ctx context.Context, img *Image, k int) (*block, error) {
	if k < 0 {
		if ds.mask == nil {
			return nil, fmt.Errorf("%w: mask block %d of a dataset without a mask", ErrFormat, -1-k)
		}
		return ds.block(ctx, ds.mask, -1-k)
	}
	return ds.block(ctx, img, k)
}

// cmykToRGBAFloat converts one CMYK pixel like cmykToRGBA.
func cmykToRGBAFloat(v []float64) {
	var b [4]byte
	for i := range b {
		b[i] = byte(v[i])
	}
	cmykToRGBA(b[:])
	for i := range b {
		v[i] = float64(b[i])
	}
}

// fractionalPixel converts map to pixel coordinates. North-up transforms are
// inverted directly, which is exact at pixel boundaries; results within
// 1e-9 pixels of an integer are snapped to it, so that points on a pixel
// edge are not lost to floating point noise.
func (ds *Dataset) fractionalPixel(x, y float64) (float64, float64) {
	gt := ds.geo.gt
	var fc, fr float64
	if gt[2] == 0 && gt[4] == 0 {
		fc, fr = (x-gt[0])/gt[1], (y-gt[3])/gt[5]
	} else {
		fc, fr = ds.inv.Apply(x, y)
	}
	snap := func(v float64) float64 {
		if r := math.Round(v); math.Abs(v-r) < 1e-9 {
			return r
		}
		return v
	}
	return snap(fc), snap(fr)
}
