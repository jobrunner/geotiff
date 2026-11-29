// Package tile renders XYZ map tiles (the "slippy map" scheme used by
// Leaflet, OpenLayers and MapLibre) in Web Mercator from GeoTIFF datasets in
// any CRS supported by package crs.
//
// For every tile the renderer picks the overview whose resolution best
// matches the zoom level, reads only the window of that overview that the
// tile covers, and resamples it with nearest neighbour into the tile. The
// mapping from tile pixels to raster pixels is computed exactly on a coarse
// grid and interpolated in between (like GDAL's approximate transformer),
// with an exact per-pixel fallback near the edge of a projection's domain.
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
	// MinSize (2*gridStep); Render returns an error for a smaller positive
	// Size because the interpolation grid needs two nodes per axis.
	Size int
	// MaxWindow bounds the number of source pixels read per tile (default
	// 4096*4096); coarser overviews are used when a tile would need more.
	MaxWindow int
}

// gridStep is the spacing of exactly transformed points in tile pixels.
const gridStep = 16

// MinSize is the smallest tile size accepted by Render.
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
	if _, err := ds.Projection(); err != nil {
		return nil, false, fmt.Errorf("tile: dataset cannot be projected: %w", err)
	}
	minX, minY, maxX, _ := Bounds(z, x, y)
	res := (maxX - minX) / float64(size)

	// Raster pixel coordinates (full resolution) of the grid nodes.
	n := size/gridStep + 1
	gc := make([]float64, n*n)
	gr := make([]float64, n*n)
	cMin, rMin, cMax, rMax := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for j := 0; j < n; j++ {
		for i := 0; i < n; i++ {
			c, rr := r.toPixel(minX+float64(i*gridStep)*res, minY+float64(size-j*gridStep)*res)
			gc[j*n+i], gr[j*n+i] = c, rr
			if !math.IsNaN(c) {
				cMin, cMax = math.Min(cMin, c), math.Max(cMax, c)
				rMin, rMax = math.Min(rMin, rr), math.Max(rMax, rr)
			}
		}
	}
	W, H := float64(ds.Width()), float64(ds.Height())
	if math.IsInf(cMin, 1) || cMax < 0 || rMax < 0 || cMin > W || rMin > H {
		return nil, true, nil
	}

	// Source pixels per tile pixel decide the overview level.
	scale := math.Inf(1)
	for j := 0; j < n; j++ {
		for i := 0; i+1 < n; i++ {
			a, b := j*n+i, j*n+i+1
			if d := math.Hypot(gc[b]-gc[a], gr[b]-gr[a]) / gridStep; d > 0 && !math.IsNaN(d) {
				scale = math.Min(scale, d)
			}
		}
	}
	if math.IsInf(scale, 1) {
		scale = 1
	}

	// Window of the chosen overview covered by the tile. Coordinates are
	// scaled into the overview's pixel grid, as GDAL's warper does.
	level := r.overview(scale, cMax-cMin, rMax-rMin)
	ow, oh := ds.OverviewSize(level)
	fx, fy := float64(ow)/W, float64(oh)/H
	c0 := max(0, int(math.Floor(cMin*fx))-1)
	r0 := max(0, int(math.Floor(rMin*fy))-1)
	c1 := min(ow, int(math.Ceil(cMax*fx))+1)
	r1 := min(oh, int(math.Ceil(rMax*fy))+1)
	if c0 >= c1 || r0 >= r1 {
		return nil, true, nil
	}
	win := geotiff.Window{Col: c0, Row: r0, Width: c1 - c0, Height: r1 - r0}
	src, err := ds.ReadOverviewWindow(ctx, level, win)
	if err != nil {
		return nil, false, err
	}

	img = image.NewNRGBA(image.Rect(0, 0, size, size))
	vals := make([]float64, src.Bands)
	painted := false
	alpha := ds.AlphaBand()
	for py := 0; py < size; py++ {
		gj := min((py*2+1)/(2*gridStep), n-2)
		ty := (float64(py)+0.5)/gridStep - float64(gj)
		for px := 0; px < size; px++ {
			gi := min((px*2+1)/(2*gridStep), n-2)
			tx := (float64(px)+0.5)/gridStep - float64(gi)
			a, b, c, d := gj*n+gi, gj*n+gi+1, (gj+1)*n+gi, (gj+1)*n+gi+1
			var col, row float64
			if math.IsNaN(gc[a]) || math.IsNaN(gc[b]) || math.IsNaN(gc[c]) || math.IsNaN(gc[d]) {
				col, row = r.toPixel(minX+(float64(px)+0.5)*res, minY+(float64(size-py)-0.5)*res)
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
			wx := int(math.Floor(col*fx)) - win.Col
			wy := int(math.Floor(row*fy)) - win.Row
			if wx < 0 || wy < 0 || wx >= win.Width || wy >= win.Height {
				continue
			}
			if src.Mask != nil && src.Mask[wy*win.Width+wx] == 0 {
				continue
			}
			// Same rule as point queries: the alpha band does not take part
			// in the nodata comparison (alpha == 0 is already in src.Mask).
			allNoData := true
			for k := range vals {
				vals[k] = src.At(wx, wy, k)
				if k != alpha && !ds.IsNoData(vals[k]) {
					allNoData = false
				}
			}
			if allNoData { // false when the dataset has no nodata value
				continue
			}
			if cl, ok := r.Colors.Color(vals); ok {
				img.SetNRGBA(px, py, cl)
				painted = true
			}
		}
	}
	return img, !painted, nil
}

// toPixel maps a Web Mercator coordinate to fractional full resolution
// raster pixel coordinates, or NaN where the CRS cannot represent it.
func (r *Renderer) toPixel(mx, my float64) (float64, float64) {
	lon, lat := mercatorToLonLat(mx, my)
	c, rr, ok := r.lonLatToPixel(lon, lat)
	if alt, wrap := r.DS.AlternateLongitude(lon); wrap && !r.inRaster(c, rr, ok) {
		// Rasters in 0..360 longitudes, as in Dataset.SampleLonLat.
		if c2, r2, ok2 := r.lonLatToPixel(alt, lat); r.inRaster(c2, r2, ok2) {
			return c2, r2
		}
	}
	if !ok {
		return math.NaN(), math.NaN()
	}
	return c, rr
}

func (r *Renderer) lonLatToPixel(lon, lat float64) (c, rr float64, ok bool) {
	x, y, err := r.DS.FromLonLat(lon, lat)
	if err != nil {
		return 0, 0, false
	}
	c, rr, err = r.DS.ToPixel(x, y)
	if err != nil || math.IsNaN(c) || math.IsNaN(rr) {
		return 0, 0, false
	}
	return c, rr, true
}

func (r *Renderer) inRaster(c, rr float64, ok bool) bool {
	return ok && c >= 0 && rr >= 0 && c < float64(r.DS.Width()) && rr < float64(r.DS.Height())
}

// overview chooses the coarsest overview that is still at least as fine
// as scale source pixels per tile pixel (GDAL's choice for warping), but
// never one that would need more than MaxWindow pixels for the tile's
// extent of spanW x spanH full resolution pixels.
func (r *Renderer) overview(scale, spanW, spanH float64) int {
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
		if spanW*fx*spanH*fy <= float64(maxPix) {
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
