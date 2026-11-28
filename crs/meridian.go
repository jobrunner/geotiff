package crs

import "fmt"

// WithPrimeMeridian returns p with native longitudes counted from a prime
// meridian pmDeg degrees east of Greenwich (negative values lie west).
//
// For a geographic CRS the native longitude becomes the Greenwich longitude
// minus pmDeg. For a projected CRS the central meridian (or origin
// longitude) p was built with is taken as relative to the prime meridian,
// so the projection is centred on Greenwich longitude lon0+pmDeg. The datum
// shift is still computed on Greenwich longitudes.
//
// A pmDeg of 0 returns p unchanged. Projections not created by this package
// are wrapped: the longitude is shifted before FromWGS84 and after ToWGS84,
// which is exact only if p applies no datum shift of its own.
func WithPrimeMeridian(p Projection, pmDeg float64) Projection {
	if pmDeg == 0 || p == nil {
		return p
	}
	if !finite(pmDeg) {
		return &meridianShifted{Projection: p, pm: pmDeg, err: ErrInvalidParameter}
	}
	switch v := p.(type) {
	case *projected:
		c := *v
		c.lon0 += pmDeg * deg2rad
		c.name = meridianName(v.name, pmDeg)
		return &c
	case *geographic:
		c := *v
		c.pm += pmDeg
		c.name = meridianName(v.name, pmDeg)
		return &c
	}
	return &meridianShifted{Projection: p, pm: pmDeg}
}

func meridianName(name string, pmDeg float64) string {
	return fmt.Sprintf("%s, prime meridian %.10g° from Greenwich", name, pmDeg)
}

// meridianShifted shifts the longitude of a foreign Projection.
type meridianShifted struct {
	Projection
	pm  float64 // prime meridian, degrees east of Greenwich
	err error
}

func (m *meridianShifted) String() string { return meridianName(m.Projection.String(), m.pm) }

func (m *meridianShifted) FromWGS84(lon, lat float64) (x, y float64, err error) {
	if m.err != nil {
		return 0, 0, m.err
	}
	if m.IsGeographic() {
		x, y, err = m.Projection.FromWGS84(lon, lat)
		return x - m.pm, y, err
	}
	return m.Projection.FromWGS84(lon-m.pm, lat)
}

func (m *meridianShifted) ToWGS84(x, y float64) (lon, lat float64, err error) {
	if m.err != nil {
		return 0, 0, m.err
	}
	if m.IsGeographic() {
		return m.Projection.ToWGS84(x+m.pm, y)
	}
	lon, lat, err = m.Projection.ToWGS84(x, y)
	return lon + m.pm, lat, err
}
