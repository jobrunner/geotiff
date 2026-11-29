package geotiff

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
)

// Polygon is a polygon in map coordinates: the first ring is the exterior,
// further rings are holes. Rings may be open or closed. Inside-ness uses the
// even-odd rule, so ring orientation does not matter.
type Polygon [][]Point

// ErrTooManyPixels is returned when a polygon query would touch more pixels
// than allowed by PolygonOptions.MaxPixels.
var ErrTooManyPixels = errors.New("geotiff: polygon covers too many pixels")

// PolygonOptions configures polygon queries.
type PolygonOptions struct {
	// Bands selects bands (zero based); nil means all bands.
	Bands []int
	// MaxPixels bounds the number of pixels of the polygon's bounding box,
	// bounding the cost of a single call. 0 means 50 million.
	MaxPixels int64
	// Histogram collects a value histogram per band, useful for categorical
	// rasters (land cover classes etc.).
	Histogram bool
}

// BandStats summarizes the valid pixels of one band inside a polygon.
type BandStats struct {
	Band  int
	Count int // valid pixels
	// NoDataCount counts the pixels inside the polygon that are NoData,
	// whose band value is NaN, or whose band equals the nodata value (the
	// alpha band is not compared unless WithoutMask is set).
	NoDataCount int
	Min, Max    float64
	Sum, Mean   float64
	Histogram   map[float64]int // value -> pixel count (only if requested)
}

// PolygonPixels calls fn for every pixel whose centre lies inside the
// polygon. values holds the selected bands of the pixel; the slice is reused
// between calls. Returning an error from fn stops the iteration.
func (ds *Dataset) PolygonPixels(ctx context.Context, poly Polygon, opt *PolygonOptions,
	fn func(col, row int, values []float64, st Status) error) error {
	return ds.polygonPixels(ctx, poly, opt, func(col, row int, values []float64, st Status, _ *Raster, _, _ int) error {
		return fn(col, row, values, st)
	})
}

// polygonPixels is PolygonPixels; fn also receives the window raster
// holding the pixel and its position (x, y) there.
func (ds *Dataset) polygonPixels(ctx context.Context, poly Polygon, opt *PolygonOptions,
	fn func(col, row int, values []float64, st Status, ras *Raster, x, y int) error) error {
	if !ds.geo.ok {
		return ErrNoGeoreference
	}
	if opt == nil {
		opt = &PolygonOptions{}
	}
	maxPix := opt.MaxPixels
	if maxPix <= 0 {
		maxPix = 50_000_000
	}
	// Polygon in fractional pixel coordinates.
	rings := make([][]Point, 0, len(poly))
	minC, minR := math.Inf(1), math.Inf(1)
	maxC, maxR := math.Inf(-1), math.Inf(-1)
	for _, ring := range poly {
		if len(ring) < 3 {
			continue
		}
		pr := make([]Point, len(ring))
		for i, p := range ring {
			c, r := ds.inv.Apply(p.X, p.Y)
			pr[i] = Point{c, r}
			minC, maxC = math.Min(minC, c), math.Max(maxC, c)
			minR, maxR = math.Min(minR, r), math.Max(maxR, r)
		}
		rings = append(rings, pr)
	}
	if len(rings) == 0 {
		return fmt.Errorf("geotiff: polygon has no ring with at least 3 points")
	}
	c0 := max(0, int(math.Floor(minC)))
	r0 := max(0, int(math.Floor(minR)))
	c1 := min(ds.main.width, int(math.Ceil(maxC)))
	r1 := min(ds.main.height, int(math.Ceil(maxR)))
	if c0 >= c1 || r0 >= r1 {
		return nil // no overlap with the raster
	}
	if int64(c1-c0)*int64(r1-r0) > maxPix {
		return ErrTooManyPixels
	}
	bands := opt.Bands
	if bands == nil {
		bands = make([]int, ds.main.spp)
		for i := range bands {
			bands[i] = i
		}
	}
	all := make([]float64, ds.main.spp)
	vals := make([]float64, len(bands))
	// Process in stripes of block rows to bound memory.
	stripe := max(ds.main.blockH, 64)
	var xs []float64
	for sr := r0; sr < r1; sr += stripe {
		er := min(sr+stripe, r1)
		ras, err := ds.ReadWindow(ctx, Window{Col: c0, Row: sr, Width: c1 - c0, Height: er - sr}, FromOverview(0))
		if err != nil {
			return err
		}
		for row := sr; row < er; row++ {
			yc := float64(row) + 0.5
			xs = xs[:0]
			for _, ring := range rings {
				n := len(ring)
				for i := 0; i < n; i++ {
					a, b := ring[i], ring[(i+1)%n]
					if (a.Y > yc) != (b.Y > yc) {
						xs = append(xs, a.X+(yc-a.Y)*(b.X-a.X)/(b.Y-a.Y))
					}
				}
			}
			sort.Float64s(xs)
			for k := 0; k+1 < len(xs); k += 2 {
				// Pixels whose centre x+0.5 lies in [xs[k], xs[k+1]).
				from := max(c0, int(math.Ceil(xs[k]-0.5)))
				to := min(c1, int(math.Ceil(xs[k+1]-0.5)))
				for col := from; col < to; col++ {
					x, y := col-c0, row-sr
					for b := 0; b < ds.main.spp; b++ {
						all[b] = ras.At(x, y, b)
					}
					st := Valid
					if ras.Mask != nil && ras.Mask[y*ras.Width+x] == 0 || ds.NoDataAt(ras, x, y) {
						st = NoData
					}
					for i, b := range bands {
						vals[i] = all[b]
					}
					if err := fn(col, row, vals, st, ras, x, y); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// PolygonStats computes per-band statistics of the pixels whose centre lies
// inside the polygon (zonal statistics).
func (ds *Dataset) PolygonStats(ctx context.Context, poly Polygon, opt *PolygonOptions) ([]BandStats, error) {
	if opt == nil {
		opt = &PolygonOptions{}
	}
	bands := opt.Bands
	if bands == nil {
		bands = make([]int, ds.main.spp)
		for i := range bands {
			bands[i] = i
		}
	}
	stats := make([]BandStats, len(bands))
	for i, b := range bands {
		stats[i] = BandStats{Band: b, Min: math.Inf(1), Max: math.Inf(-1)}
		if opt.Histogram {
			stats[i].Histogram = map[float64]int{}
		}
	}
	o := *opt
	o.Bands = bands
	err := ds.polygonPixels(ctx, poly, &o, func(_, _ int, vals []float64, st Status, ras *Raster, x, y int) error {
		base := (y*ras.Width + x) * ras.Bands
		for i, v := range vals {
			s := &stats[i]
			// The window holds all bands; Int64 and Uint64 samples are
			// compared exactly. The alpha band is never compared with the
			// nodata value.
			bandNoData := bands[i] != ds.alpha && ds.noDataSample(ras.Data, ras.DataType, base+bands[i])
			if st != Valid || bandNoData || math.IsNaN(v) {
				s.NoDataCount++
				continue
			}
			s.Count++
			s.Sum += v
			s.Min = math.Min(s.Min, v)
			s.Max = math.Max(s.Max, v)
			if s.Histogram != nil {
				s.Histogram[v]++
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for i := range stats {
		s := &stats[i]
		if s.Count > 0 {
			s.Mean = s.Sum / float64(s.Count)
		} else {
			s.Min, s.Max, s.Mean = math.NaN(), math.NaN(), math.NaN()
		}
	}
	return stats, nil
}
