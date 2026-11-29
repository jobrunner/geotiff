package geotiff

import (
	"encoding/xml"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// GeoTransform is an affine transform from pixel/line to map coordinates,
// in GDAL's convention:
//
//	X = gt[0] + col*gt[1] + row*gt[2]
//	Y = gt[3] + col*gt[4] + row*gt[5]
//
// (col, row) = (0, 0) is the top-left corner of the top-left pixel.
type GeoTransform [6]float64

// Apply converts pixel coordinates to map coordinates.
func (gt GeoTransform) Apply(col, row float64) (x, y float64) {
	return gt[0] + col*gt[1] + row*gt[2], gt[3] + col*gt[4] + row*gt[5]
}

// Invert returns the inverse transform (map to pixel coordinates).
func (gt GeoTransform) Invert() (GeoTransform, bool) {
	if gt[2] == 0 && gt[4] == 0 && gt[1] != 0 && gt[5] != 0 {
		// Fast and exact path for north-up images.
		return GeoTransform{-gt[0] / gt[1], 1 / gt[1], 0, -gt[3] / gt[5], 0, 1 / gt[5]}, true
	}
	det := gt[1]*gt[5] - gt[2]*gt[4]
	if det == 0 || math.IsNaN(det) {
		return GeoTransform{}, false
	}
	inv := 1 / det
	return GeoTransform{
		(gt[2]*gt[3] - gt[0]*gt[5]) * inv,
		gt[5] * inv,
		-gt[2] * inv,
		(-gt[1]*gt[3] + gt[0]*gt[4]) * inv,
		-gt[4] * inv,
		gt[1] * inv,
	}, true
}

// GCP is a ground control point from a ModelTiepoint tag with several points.
type GCP struct {
	Col, Row, Z float64 // raster space (I, J, K)
	X, Y, MapZ  float64 // model space
}

// georef is the georeferencing derived from the GeoTIFF tags.
type georef struct {
	gt           GeoTransform
	ok           bool
	pixelIsPoint bool
	gcps         []GCP
}

func readGeoref(d *ifd, keys *GeoKeys, ignorePixelIsPoint bool) (georef, error) {
	var g georef
	if v, ok := keys.Short(GTRasterTypeGeoKey); ok && v == RasterPixelIsPoint {
		g.pixelIsPoint = true
	}
	scale, err := d.floats(TagModelPixelScale)
	if err != nil {
		return g, err
	}
	tie, err := d.floats(TagModelTiepoint)
	if err != nil {
		return g, err
	}
	mt, err := d.floats(TagModelTransformation)
	if err != nil {
		return g, err
	}
	switch {
	case len(mt) >= 16:
		g.gt = GeoTransform{mt[3], mt[0], mt[1], mt[7], mt[4], mt[5]}
		g.ok = true
	case len(tie) >= 6 && len(scale) >= 2:
		g.gt = GeoTransform{
			tie[3] - tie[0]*scale[0], scale[0], 0,
			tie[4] + tie[1]*scale[1], 0, -scale[1],
		}
		g.ok = true
	case len(tie) >= 6:
		for i := 0; i+5 < len(tie); i += 6 {
			g.gcps = append(g.gcps, GCP{Col: tie[i], Row: tie[i+1], Z: tie[i+2], X: tie[i+3], Y: tie[i+4], MapZ: tie[i+5]})
		}
	}
	if g.ok && g.pixelIsPoint && !ignorePixelIsPoint {
		// Pixel-is-point: the tiepoint refers to the pixel centre. Shift
		// the transform so that it addresses pixel corners, as GDAL does.
		g.gt[0] -= 0.5*g.gt[1] + 0.5*g.gt[2]
		g.gt[3] -= 0.5*g.gt[4] + 0.5*g.gt[5]
	}
	for _, v := range g.gt {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return georef{}, fmt.Errorf("%w: non-finite geotransform %v", ErrFormat, g.gt)
		}
	}
	return g, nil
}

// BandMetadata holds the per-band information GDAL stores in its
// GDAL_METADATA tag.
type BandMetadata struct {
	Scale, Offset float64 // value = raw*Scale + Offset; Scale defaults to 1
	HasScale      bool    // Scale or Offset were set explicitly
	Description   string
	Unit          string
	Items         map[string]string // remaining band items, keyed by name
}

// Metadata holds the dataset level GDAL_METADATA items, keyed by
// "domain:name" (domain empty for the default domain).
type Metadata struct {
	Items map[string]string
	Bands map[int]*BandMetadata // keyed by zero based band index
}

type gdalMetadataXML struct {
	Items []struct {
		Name   string `xml:"name,attr"`
		Sample *int   `xml:"sample,attr"`
		Role   string `xml:"role,attr"`
		Domain string `xml:"domain,attr"`
		Value  string `xml:",chardata"`
	} `xml:"Item"`
}

func parseGDALMetadata(s string) (Metadata, error) {
	m := Metadata{Items: map[string]string{}, Bands: map[int]*BandMetadata{}}
	if strings.TrimSpace(s) == "" {
		return m, nil
	}
	var x gdalMetadataXML
	if err := xml.Unmarshal([]byte(s), &x); err != nil {
		return m, fmt.Errorf("%w: GDAL_METADATA: %v", ErrFormat, err)
	}
	for _, it := range x.Items {
		if it.Sample == nil {
			key := it.Name
			if it.Domain != "" {
				key = it.Domain + ":" + it.Name
			}
			m.Items[key] = it.Value
			continue
		}
		b := m.Bands[*it.Sample]
		if b == nil {
			b = &BandMetadata{Scale: 1, Items: map[string]string{}}
			m.Bands[*it.Sample] = b
		}
		switch strings.ToLower(it.Role) {
		case "scale":
			if v, err := strconv.ParseFloat(strings.TrimSpace(it.Value), 64); err == nil {
				b.Scale, b.HasScale = v, true
			}
		case "offset":
			if v, err := strconv.ParseFloat(strings.TrimSpace(it.Value), 64); err == nil {
				b.Offset, b.HasScale = v, true
			}
		case "description":
			b.Description = it.Value
		case "unittype":
			b.Unit = it.Value
		default:
			key := it.Name
			if it.Domain != "" {
				key = it.Domain + ":" + it.Name
			}
			b.Items[key] = it.Value
		}
	}
	return m, nil
}

// parseNoData parses the GDAL_NODATA tag the way GDAL does. Besides the
// float64 value it returns the exact value as int64 and uint64 where the
// string denotes an integer in their range; Int64 and UInt64 rasters
// compare against these (see exactNoData).
func parseNoData(s string) (v float64, i *int64, u *uint64, ok bool) {
	s = strings.TrimSpace(strings.TrimRight(s, "\x00"))
	if s == "" {
		return 0, nil, nil, false
	}
	switch strings.ToLower(s) {
	case "nan", "-nan", "+nan":
		return math.NaN(), nil, nil, true
	case "inf", "+inf", "infinity":
		return math.Inf(1), nil, nil, true
	case "-inf", "-infinity":
		return math.Inf(-1), nil, nil, true
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, nil, nil, false
	}
	i, u = exactNoData(v)
	// Integer literals beyond 2^53 are not exact as float64.
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		i = &n
	}
	if n, err := strconv.ParseUint(s, 10, 64); err == nil {
		u = &n
	}
	return v, i, u, true
}

// exactNoData returns v as int64 and uint64 where v is an integer in their
// range, nil otherwise. Every float64 integer converts exactly.
func exactNoData(v float64) (*int64, *uint64) {
	var i *int64
	var u *uint64
	if v != math.Trunc(v) || math.IsInf(v, 0) {
		return nil, nil
	}
	if v >= math.MinInt64 && v < math.MaxInt64 {
		n := int64(v)
		i = &n
	}
	if v >= 0 && v < math.MaxUint64 {
		n := uint64(v)
		u = &n
	}
	return i, u
}
