// Package tile renders XYZ map tiles (the "slippy map" scheme used by
// Leaflet, OpenLayers and MapLibre) in Web Mercator from GeoTIFF datasets in
// any CRS supported by package crs.
//
// For every tile the renderer picks the overview whose resolution best
// matches the zoom level, reads only the window of that overview that the
// tile covers, and resamples it with nearest neighbour into the tile. The
// mapping from tile pixels to raster pixels is computed exactly on a coarse
// grid and interpolated in between (like GDAL's approximate transformer),
// with an exact per-pixel fallback near the edge of a projection's domain
// and, for rasters in 0..360 longitudes, in grid cells whose nodes use
// longitudes shifted by 360 degrees differently.
package tile

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"sync"

	"github.com/jobrunner/geotiff"
	"github.com/jobrunner/geotiff/crs"
)

// earthRadius is the radius of the Web Mercator sphere (EPSG:3857).
const earthRadius = 6378137.0

// MaxZoom is the highest zoom level accepted by Render.
const MaxZoom = 24

// Bounds returns the extent of tile (z, x, y) in Web Mercator metres.
func Bounds(z, x, y int) (minX, minY, maxX, maxY float64) {
	size := 2 * math.Pi * earthRadius / float64(int64(1)<<z)
	origin := math.Pi * earthRadius
	minX = -origin + float64(x)*size
	maxY = origin - float64(y)*size
	return minX, maxY - size, minX + size, maxY
}

// LonLatBounds returns the extent of tile (z, x, y) in WGS 84 degrees.
func LonLatBounds(z, x, y int) (west, south, east, north float64) {
	minX, minY, maxX, maxY := Bounds(z, x, y)
	west, south = mercatorToLonLat(minX, minY)
	east, north = mercatorToLonLat(maxX, maxY)
	return
}

func mercatorToLonLat(x, y float64) (lon, lat float64) {
	return x / earthRadius * 180 / math.Pi, math.Atan(math.Sinh(y/earthRadius)) * 180 / math.Pi
}

// Valid reports whether (z, x, y) addresses an existing tile.
func Valid(z, x, y int) bool {
	if z < 0 || z > MaxZoom {
		return false
	}
	n := 1 << z
	return x >= 0 && y >= 0 && x < n && y < n
}

// Colorizer turns the band values of a valid pixel into a colour. ok=false
// renders the pixel transparent.
type Colorizer interface {
	Color(values []float64) (c color.NRGBA, ok bool)
}

// Renderer renders tiles of one dataset. It is safe for concurrent use.
type Renderer struct {
	DS     *geotiff.Dataset
	Colors Colorizer
	// Size is the tile size in pixels (default 256). The minimum is
	// MinSize (32); Render returns an error for a smaller positive
	// Size because the interpolation grid needs two nodes per axis.
	Size int
	// MaxWindow bounds the number of source pixels read per tile (default
	// 4096*4096); coarser overviews are used when a tile would need more.
	MaxWindow int
}

// gridStep is the spacing of exactly transformed points in tile pixels.
const gridStep = 16

// MinSize is the smallest tile size accepted by Render: 32 pixels, twice the
// spacing of the interpolation grid.
const MinSize = 2 * gridStep

// Render renders tile (z, x, y). empty reports a fully transparent tile, for
// example outside the raster, which callers can answer with a cached
// transparent image. A dataset that cannot be projected (no or unsupported
// CRS) is an error, never an empty tile.
func (r *Renderer) Render(ctx context.Context, z, x, y int) (img *image.NRGBA, empty bool, err error) {
	if !Valid(z, x, y) {
		return nil, false, fmt.Errorf("tile: invalid tile %d/%d/%d", z, x, y)
	}
	if r.Colors == nil {
		return nil, false, fmt.Errorf("tile: renderer has no Colorizer")
	}
	size := r.Size
	if size <= 0 {
		size = 256
	}
	if size < MinSize {
		return nil, false, fmt.Errorf("tile: size %d is below the minimum of %d", size, MinSize)
	}
	ds := r.DS
	proj, err := ds.Projection()
	if err != nil {
		return nil, false, fmt.Errorf("tile: dataset cannot be projected: %w", err)
	}
	minX, minY, maxX, _ := Bounds(z, x, y)
	res := (maxX - minX) / float64(size)
	west, _, east, _ := LonLatBounds(z, x, y)
	m := newMapper(ds, proj, west, east)
	W, H := m.w, m.h

	// Raster pixel coordinates (full resolution) of the grid nodes and the
	// longitude branch each node used.
	n := size/gridStep + 1
	gc := make([]float64, n*n)
	gr := make([]float64, n*n)
	gb := make([]int, n*n)
	nodeLonLat := func(i, j int) (float64, float64) {
		return mercatorToLonLat(minX+float64(i*gridStep)*res, minY+float64(size-j*gridStep)*res)
	}
	var ext [branches]extent
	for b := range ext {
		ext[b] = emptyExtent()
	}
	for j := 0; j < n; j++ {
		for i := 0; i < n; i++ {
			lon, lat := nodeLonLat(i, j)
			c, rr, b := m.pixel(lon, lat)
			gc[j*n+i], gr[j*n+i], gb[j*n+i] = c, rr, b
			if !math.IsNaN(c) {
				ext[b].add(c, rr)
			}
		}
	}
	// Cells whose nodes use different branches are mapped per pixel, and
	// each of their pixels can take either branch: both windows include
	// the cell's corners in both branches.
	for j := 0; j+1 < n; j++ {
		for i := 0; i+1 < n; i++ {
			if !splitCell(gc, gb, j*n+i, j*n+i+1, (j+1)*n+i, (j+1)*n+i+1) {
				continue
			}
			for _, k := range [4][2]int{{i, j}, {i + 1, j}, {i, j + 1}, {i + 1, j + 1}} {
				lon, lat := nodeLonLat(k[0], k[1])
				for b := range ext {
					if c, rr, ok := m.at(lon, lat, b); ok {
						ext[b].add(c, rr)
					}
				}
			}
		}
	}
	area := 0.0
	for b := range ext {
		if !ext[b].overlaps(W, H) {
			ext[b] = emptyExtent()
			continue
		}
		area += (ext[b].cMax - ext[b].cMin) * (ext[b].rMax - ext[b].rMin)
	}
	if !ext[primary].overlaps(W, H) && !ext[shifted].overlaps(W, H) {
		return nil, true, nil
	}

	// Source pixels per tile pixel decide the overview level.
	scale := math.Inf(1)
	for j := 0; j < n; j++ {
		for i := 0; i+1 < n; i++ {
			a, b := j*n+i, j*n+i+1
			if gb[a] != gb[b] {
				continue
			}
			if d := math.Hypot(gc[b]-gc[a], gr[b]-gr[a]) / gridStep; d > 0 && !math.IsNaN(d) {
				scale = math.Min(scale, d)
			}
		}
	}
	if math.IsInf(scale, 1) {
		scale = 1
	}

	// Windows of the chosen overview covered by the tile, one per
	// longitude branch. Coordinates are scaled into the overview's pixel
	// grid, as GDAL's warper does.
	level := r.overview(scale, area)
	ow, oh := ds.OverviewSize(level)
	fx, fy := float64(ow)/W, float64(oh)/H
	var wins [branches]geotiff.Window
	var srcs [branches]*geotiff.Raster
	for b, e := range ext {
		if !e.overlaps(W, H) {
			continue
		}
		c0 := max(0, int(math.Floor(e.cMin*fx))-1)
		r0 := max(0, int(math.Floor(e.rMin*fy))-1)
		c1 := min(ow, int(math.Ceil(e.cMax*fx))+1)
		r1 := min(oh, int(math.Ceil(e.rMax*fy))+1)
		if c0 >= c1 || r0 >= r1 {
			continue
		}
		wins[b] = geotiff.Window{Col: c0, Row: r0, Width: c1 - c0, Height: r1 - r0}
		src, err := ds.ReadOverviewWindow(ctx, level, wins[b])
		if err != nil {
			return nil, false, err
		}
		srcs[b] = src
	}
	if srcs[primary] == nil && srcs[shifted] == nil {
		return nil, true, nil
	}

	img = image.NewNRGBA(image.Rect(0, 0, size, size))
	var vals []float64
	painted := false
	for py := 0; py < size; py++ {
		gj := min((py*2+1)/(2*gridStep), n-2)
		ty := (float64(py)+0.5)/gridStep - float64(gj)
		for px := 0; px < size; px++ {
			gi := min((px*2+1)/(2*gridStep), n-2)
			tx := (float64(px)+0.5)/gridStep - float64(gi)
			a, b, c, d := gj*n+gi, gj*n+gi+1, (gj+1)*n+gi, (gj+1)*n+gi+1
			var col, row float64
			br := gb[a]
			if math.IsNaN(gc[a]) || math.IsNaN(gc[b]) || math.IsNaN(gc[c]) || math.IsNaN(gc[d]) ||
				splitCell(gc, gb, a, b, c, d) {
				col, row, br = m.pixel(mercatorToLonLat(minX+(float64(px)+0.5)*res, minY+(float64(size-py)-0.5)*res))
				if math.IsNaN(col) {
					continue
				}
			} else {
				col = (1-ty)*((1-tx)*gc[a]+tx*gc[b]) + ty*((1-tx)*gc[c]+tx*gc[d])
				row = (1-ty)*((1-tx)*gr[a]+tx*gr[b]) + ty*((1-tx)*gr[c]+tx*gr[d])
			}
			if col < 0 || row < 0 || col >= W || row >= H {
				continue
			}
			src, win := srcs[br], wins[br]
			if src == nil {
				continue
			}
			wx := int(math.Floor(col*fx)) - win.Col
			wy := int(math.Floor(row*fy)) - win.Row
			if wx < 0 || wy < 0 || wx >= win.Width || wy >= win.Height {
				continue
			}
			if src.Mask != nil && src.Mask[wy*win.Width+wx] == 0 {
				continue
			}
			// Same rule as point queries (alpha == 0 is already in
			// src.Mask), exact for Int64 and Uint64 samples.
			if ds.NoDataAt(src, wx, wy) {
				continue
			}
			if vals == nil {
				vals = make([]float64, src.Bands)
			}
			for k := range vals {
				vals[k] = src.At(wx, wy, k)
			}
			if cl, ok := r.Colors.Color(vals); ok {
				img.SetNRGBA(px, py, cl)
				painted = true
			}
		}
	}
	return img, !painted, nil
}

// Longitude branches of a tile point: the longitude itself, or the
// longitude shifted by 360 degrees for rasters in 0..360 longitudes (see
// [geotiff.Dataset.AlternateLongitude]).
const (
	primary  = 0
	shifted  = 1
	branches = 2
	perPoint = -1 // mapper.fixed: choose the branch for every point
)

// splitCell reports whether the grid nodes a, b, c, d of one cell that are
// not NaN use different longitude branches.
func splitCell(gc []float64, gb []int, a, b, c, d int) bool {
	first := -1
	for _, k := range [4]int{a, b, c, d} {
		if math.IsNaN(gc[k]) {
			continue
		}
		if first < 0 {
			first = gb[k]
		} else if gb[k] != first {
			return true
		}
	}
	return false
}

// extent is a bounding box in full resolution raster pixels.
type extent struct{ cMin, rMin, cMax, rMax float64 }

func emptyExtent() extent {
	return extent{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
}

func (e *extent) add(c, r float64) {
	e.cMin, e.cMax = math.Min(e.cMin, c), math.Max(e.cMax, c)
	e.rMin, e.rMax = math.Min(e.rMin, r), math.Max(e.rMax, r)
}

// overlaps reports whether e is not empty and touches the raster of w x h
// pixels.
func (e extent) overlaps(w, h float64) bool {
	return !math.IsInf(e.cMin, 1) && e.cMax >= 0 && e.rMax >= 0 && e.cMin <= w && e.rMin <= h
}

// mapper maps WGS 84 locations of one tile to raster pixels. The dataset's
// projection, longitude wrap and extent are looked up once per tile.
type mapper struct {
	ds   *geotiff.Dataset
	proj crs.Projection
	w, h float64
	// fixed is the branch used for every point of the tile, or perPoint
	// when the tile covers raster pixels in both branches.
	fixed int
}

// newMapper returns the mapper for a tile spanning west..east degrees. For
// a dataset in 0..360 longitudes it fixes the branch for the whole tile
// when only one branch overlaps the raster's longitude extent, so that
// neighbouring grid nodes never use different branches.
func newMapper(ds *geotiff.Dataset, proj crs.Projection, west, east float64) *mapper {
	m := &mapper{ds: ds, proj: proj, w: float64(ds.Width()), h: float64(ds.Height()), fixed: primary}
	if _, wrap := ds.AlternateLongitude(0); !wrap {
		return m
	}
	bb, err := ds.Bounds()
	if err != nil {
		return m
	}
	overlap := func(a, b float64) bool { return min(b, bb.MaxX)-max(a, bb.MinX) > 0 }
	p := overlap(west, east)
	// Shifted: longitudes <= 0 move east by 360, longitudes > 0 west.
	s := overlap(west+360, min(east, 0)+360) || overlap(max(west, 0)-360, east-360)
	switch {
	case p && !s:
		m.fixed = primary
	case s && !p:
		m.fixed = shifted
	default:
		m.fixed = perPoint
	}
	return m
}

// at maps (lon, lat) to fractional full resolution raster pixel
// coordinates using branch b. ok is false where the CRS cannot represent
// the location.
func (m *mapper) at(lon, lat float64, b int) (c, r float64, ok bool) {
	if b == shifted {
		if lon > 0 {
			lon -= 360
		} else {
			lon += 360
		}
	}
	x, y, err := m.proj.FromWGS84(lon, lat)
	if err != nil {
		return 0, 0, false
	}
	c, r, err = m.ds.ToPixel(x, y)
	if err != nil || math.IsNaN(c) || math.IsNaN(r) {
		return 0, 0, false
	}
	return c, r, true
}

// inRaster reports whether pixel coordinates (c, r) lie inside the raster.
func (m *mapper) inRaster(c, r float64) bool {
	return c >= 0 && r >= 0 && c < m.w && r < m.h
}

// pixel maps (lon, lat) to fractional full resolution raster pixel
// coordinates and returns the branch used. Without a fixed branch it takes
// the shifted longitude when only that one lies inside the raster, as
// Dataset.SampleLonLat does. The coordinates are NaN where the CRS cannot
// represent the location.
func (m *mapper) pixel(lon, lat float64) (c, r float64, b int) {
	if m.fixed != perPoint {
		c, r, ok := m.at(lon, lat, m.fixed)
		if !ok {
			return math.NaN(), math.NaN(), m.fixed
		}
		return c, r, m.fixed
	}
	c, r, ok := m.at(lon, lat, primary)
	if ok && m.inRaster(c, r) {
		return c, r, primary
	}
	if c2, r2, ok2 := m.at(lon, lat, shifted); ok2 && m.inRaster(c2, r2) {
		return c2, r2, shifted
	}
	if !ok {
		return math.NaN(), math.NaN(), primary
	}
	return c, r, primary
}

// overview chooses the coarsest overview that is still at least as fine
// as scale source pixels per tile pixel (GDAL's choice for warping), but
// never one that would need more than MaxWindow pixels for the tile's
// windows of area full resolution pixels in total.
func (r *Renderer) overview(scale, area float64) int {
	maxPix := r.MaxWindow
	if maxPix <= 0 {
		maxPix = 4096 * 4096
	}
	ds := r.DS
	level := 0
	n := len(ds.Overviews())
	for i := 1; i <= n; i++ {
		ow, _ := ds.OverviewSize(i)
		if float64(ds.Width())/float64(ow) <= scale*1.0001 {
			level = i
		}
	}
	for level < n {
		ow, oh := ds.OverviewSize(level)
		fx, fy := float64(ow)/float64(ds.Width()), float64(oh)/float64(ds.Height())
		if area*fx*fy <= float64(maxPix) {
			break
		}
		level++
	}
	return level
}

var (
	pngEncoder = &png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: &bufferPool{}}
	emptyOnce  sync.Once
	emptyPNG   []byte
)

type bufferPool struct{ p sync.Pool }

func (b *bufferPool) Get() *png.EncoderBuffer {
	if v := b.p.Get(); v != nil {
		return v.(*png.EncoderBuffer)
	}
	return nil
}
func (b *bufferPool) Put(e *png.EncoderBuffer) { b.p.Put(e) }

// EncodePNG encodes a tile as PNG with fast compression.
func EncodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := pngEncoder.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// EmptyPNG returns a fully transparent 256x256 PNG.
func EmptyPNG() []byte {
	emptyOnce.Do(func() {
		emptyPNG, _ = EncodePNG(image.NewNRGBA(image.Rect(0, 0, 256, 256)))
	})
	return emptyPNG
}
