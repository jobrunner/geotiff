package tile

import (
	"context"
	"fmt"
	"image/color"
	"math"
	"strconv"
	"strings"

	"github.com/jobrunner/geotiff"
)

// Classes colours categorical rasters: each value of the first band maps to
// a colour, values without an entry are transparent.
type Classes map[float64]color.NRGBA

// Color implements Colorizer.
func (c Classes) Color(v []float64) (color.NRGBA, bool) {
	cl, ok := c[v[0]]
	return cl, ok
}

// FromColorMap builds Classes from the palette (ColorMap tag) of a Palette
// image. Entries whose value is the dataset's nodata value are omitted.
func FromColorMap(ds *geotiff.Dataset) (Classes, error) {
	cm := ds.Image().ColorMap()
	if len(cm) == 0 || len(cm)%3 != 0 {
		return nil, fmt.Errorf("tile: dataset has no color map")
	}
	n := len(cm) / 3
	c := make(Classes, n)
	for i := 0; i < n; i++ {
		if ds.IsNoData(float64(i)) {
			continue
		}
		c[float64(i)] = color.NRGBA{uint8(cm[i] >> 8), uint8(cm[n+i] >> 8), uint8(cm[2*n+i] >> 8), 255}
	}
	return c, nil
}

// RGB renders bands 1-3 as red, green and blue and band 4, if present, as
// alpha. Values are clamped to 0..255.
type RGB struct{}

// Color implements Colorizer.
func (RGB) Color(v []float64) (color.NRGBA, bool) {
	if len(v) < 3 {
		return color.NRGBA{}, false
	}
	c := color.NRGBA{clamp8(v[0]), clamp8(v[1]), clamp8(v[2]), 255}
	if len(v) > 3 {
		c.A = clamp8(v[3])
	}
	return c, c.A != 0
}

// Ramp maps the first band linearly from Min..Max onto evenly spaced colour
// stops. NaN values are transparent.
type Ramp struct {
	Min, Max float64
	Stops    []color.NRGBA
}

// Viridis is a perceptually uniform default colour ramp.
var Viridis = []color.NRGBA{
	{68, 1, 84, 255}, {59, 82, 139, 255}, {33, 145, 140, 255}, {94, 201, 98, 255}, {253, 231, 37, 255},
}

// Color implements Colorizer.
func (r Ramp) Color(v []float64) (color.NRGBA, bool) {
	x := v[0]
	if math.IsNaN(x) || len(r.Stops) == 0 {
		return color.NRGBA{}, false
	}
	t := 0.0
	if r.Max > r.Min {
		t = math.Max(0, math.Min(1, (x-r.Min)/(r.Max-r.Min)))
	}
	if len(r.Stops) == 1 {
		return r.Stops[0], true
	}
	f := t * float64(len(r.Stops)-1)
	i := min(int(f), len(r.Stops)-2)
	u := f - float64(i)
	a, b := r.Stops[i], r.Stops[i+1]
	mix := func(p, q uint8) uint8 { return uint8(math.Round(float64(p) + u*(float64(q)-float64(p)))) }
	return color.NRGBA{mix(a.R, b.R), mix(a.G, b.G), mix(a.B, b.B), mix(a.A, b.A)}, true
}

// AutoRamp builds a Viridis ramp spanning the valid values of the first
// band of the coarsest overview (or the full image when there is none).
// Pixels that are masked, NaN, infinite or equal to the nodata value
// (compared exactly for Int64 and Uint64, see [geotiff.Dataset.NoDataAt])
// are skipped.
func AutoRamp(ctx context.Context, ds *geotiff.Dataset) (Ramp, error) {
	level := len(ds.Overviews())
	w, h := ds.Width(), ds.Height()
	if level > 0 {
		ov := ds.Overviews()[level-1]
		w, h = ov.Width(), ov.Height()
	}
	if int64(w)*int64(h) > 16<<20 {
		return Ramp{}, fmt.Errorf("tile: raster too large to derive a colour ramp without overviews")
	}
	r, err := ds.ReadWindow(ctx, geotiff.Window{Width: ds.Width(), Height: ds.Height()},
		geotiff.FromOverview(level), geotiff.OutputSize(w, h), geotiff.Bands(0))
	if err != nil {
		return Ramp{}, err
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	for i := 0; i < r.Width*r.Height; i++ {
		if r.Mask != nil && r.Mask[i] == 0 {
			continue
		}
		// NoDataAt compares Int64 and Uint64 samples exactly.
		x, y := i%r.Width, i/r.Width
		v := r.At(x, y, 0)
		if math.IsNaN(v) || math.IsInf(v, 0) || ds.NoDataAt(r, x, y) {
			continue
		}
		lo, hi = math.Min(lo, v), math.Max(hi, v)
	}
	if math.IsInf(lo, 1) {
		return Ramp{}, fmt.Errorf("tile: no valid values found")
	}
	return Ramp{Min: lo, Max: hi, Stops: Viridis}, nil
}

// ParseHexColor parses "#rgb", "#rrggbb" or "#rrggbbaa".
func ParseHexColor(s string) (color.NRGBA, error) {
	h := strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	if len(h) == 6 {
		h += "ff"
	}
	if len(h) != 8 {
		return color.NRGBA{}, fmt.Errorf("tile: invalid colour %q", s)
	}
	v, err := strconv.ParseUint(h, 16, 32)
	if err != nil {
		return color.NRGBA{}, fmt.Errorf("tile: invalid colour %q", s)
	}
	return color.NRGBA{uint8(v >> 24), uint8(v >> 16), uint8(v >> 8), uint8(v)}, nil
}

func clamp8(v float64) uint8 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}
