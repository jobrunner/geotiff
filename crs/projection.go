package crs

import (
	"errors"
	"math"
)

var (
	// ErrUnsupported is returned (wrapped, with the code) by FromEPSG for
	// CRS codes that are not in the built-in table.
	ErrUnsupported = errors.New("crs: unsupported CRS")
	// ErrOutOfDomain is returned when a coordinate is not finite or lies
	// outside the domain of the projection or its inverse.
	ErrOutOfDomain = errors.New("crs: coordinate outside projection domain")
	// ErrInvalidParameter is returned by constructors (as the error of
	// every transformation) when the projection parameters are unusable.
	ErrInvalidParameter = errors.New("crs: invalid projection parameter")
)

// Projection converts between WGS 84 geographic coordinates and the native
// coordinates of a CRS.
//
// lon/lat are WGS 84 degrees. x/y are the native coordinates in GeoTIFF
// axis order: (easting, northing) in metres for projected CRSs and
// (longitude, latitude) in degrees for geographic CRSs, see
// [Projection.IsGeographic]. Implementations are safe for concurrent use
// and do not allocate.
type Projection interface {
	// FromWGS84 converts WGS 84 lon/lat (degrees) to native x/y.
	FromWGS84(lon, lat float64) (x, y float64, err error)
	// ToWGS84 converts native x/y to WGS 84 lon/lat (degrees).
	ToWGS84(x, y float64) (lon, lat float64, err error)
	// IsGeographic reports whether native coordinates are geographic
	// longitude/latitude in degrees (true) or projected metres (false).
	IsGeographic() bool
	// String describes the CRS.
	String() string
}

const (
	deg2rad = math.Pi / 180
	rad2deg = 180 / math.Pi
	halfPi  = math.Pi / 2
	twoPi   = 2 * math.Pi
)

// wrapPi reduces an angle in radians to [-pi, pi].
func wrapPi(x float64) float64 {
	if x < -math.Pi || x > math.Pi {
		x = math.Remainder(x, twoPi)
	}
	return x
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// engine is the core of a projection, working in radians on the projection's
// own ellipsoid. lam is the longitude relative to the central meridian,
// already reduced to [-pi, pi]. fwd returns final coordinates in metres
// including false easting/northing. ok == false signals a domain error.
type engine interface {
	fwd(lam, phi float64) (x, y float64, ok bool)
	inv(x, y float64) (lam, phi float64, ok bool)
}

// projected implements Projection for every map projection: input
// validation, datum shift, central meridian and range checks around an
// engine.
type projected struct {
	name  string
	lon0  float64 // central meridian, radians
	shift datumShift
	eng   engine
	err   error // non-nil if construction failed
}

func newProjected(name string, d Datum, lon0deg float64, eng engine, err error) *projected {
	if err == nil && !d.Ellipsoid.valid() {
		err = ErrInvalidParameter
	}
	if err == nil && !finite(lon0deg) {
		err = ErrInvalidParameter
	}
	return &projected{name: name, lon0: lon0deg * deg2rad, shift: newDatumShift(d), eng: eng, err: err}
}

func (p *projected) String() string     { return p.name }
func (p *projected) IsGeographic() bool { return false }

func (p *projected) FromWGS84(lon, lat float64) (x, y float64, err error) {
	if p.err != nil {
		return 0, 0, p.err
	}
	if !finite(lon) || !(lat >= -90 && lat <= 90) {
		return 0, 0, ErrOutOfDomain
	}
	lam, phi := lon*deg2rad, lat*deg2rad
	lam, phi = p.shift.fromWGS84(lam, phi)
	x, y, ok := p.eng.fwd(wrapPi(lam-p.lon0), phi)
	if !ok || !finite(x) || !finite(y) {
		return 0, 0, ErrOutOfDomain
	}
	return x, y, nil
}

func (p *projected) ToWGS84(x, y float64) (lon, lat float64, err error) {
	if p.err != nil {
		return 0, 0, p.err
	}
	if !finite(x) || !finite(y) {
		return 0, 0, ErrOutOfDomain
	}
	lam, phi, ok := p.eng.inv(x, y)
	if !ok || !finite(lam) || !finite(phi) {
		return 0, 0, ErrOutOfDomain
	}
	lam = wrapPi(lam + p.lon0)
	lam, phi = p.shift.toWGS84(lam, phi)
	if !finite(lam) || !finite(phi) {
		return 0, 0, ErrOutOfDomain
	}
	return wrapPi(lam) * rad2deg, phi * rad2deg, nil
}

// geographic implements Projection for geographic CRSs.
type geographic struct {
	name  string
	shift datumShift
	pm    float64 // prime meridian, degrees east of Greenwich
	err   error
}

// NewGeographic returns a geographic CRS on datum d. Native coordinates are
// longitude/latitude in degrees; only the datum shift is applied, the
// longitude is not wrapped.
func NewGeographic(d Datum) Projection {
	return newGeographic("Geographic", d)
}

func newGeographic(name string, d Datum) *geographic {
	g := &geographic{name: name, shift: newDatumShift(d)}
	if !d.Ellipsoid.valid() {
		g.err = ErrInvalidParameter
	}
	return g
}

func (g *geographic) String() string     { return g.name }
func (g *geographic) IsGeographic() bool { return true }

func (g *geographic) FromWGS84(lon, lat float64) (x, y float64, err error) {
	if g.err != nil {
		return 0, 0, g.err
	}
	if !finite(lon) || !(lat >= -90 && lat <= 90) {
		return 0, 0, ErrOutOfDomain
	}
	if !g.shift.active {
		return finiteResult(lon-g.pm, lat)
	}
	lam, phi := g.shift.fromWGS84(lon*deg2rad, lat*deg2rad)
	return finiteResult(lam*rad2deg-g.pm, phi*rad2deg)
}

func (g *geographic) ToWGS84(x, y float64) (lon, lat float64, err error) {
	if g.err != nil {
		return 0, 0, g.err
	}
	if !finite(x) || !(y >= -90 && y <= 90) {
		return 0, 0, ErrOutOfDomain
	}
	x += g.pm
	if !g.shift.active {
		return finiteResult(x, y)
	}
	lam, phi := g.shift.toWGS84(x*deg2rad, y*deg2rad)
	return finiteResult(lam*rad2deg, phi*rad2deg)
}

// finiteResult returns the coordinates a conversion produced, or
// ErrOutOfDomain when one of them is not finite (for example after a datum
// shift on a degenerate ellipsoid).
func finiteResult(lon, lat float64) (float64, float64, error) {
	if !finite(lon) || !finite(lat) {
		return 0, 0, ErrOutOfDomain
	}
	return lon, lat, nil
}
