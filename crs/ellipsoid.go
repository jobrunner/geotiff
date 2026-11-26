package crs

import "math"

// Ellipsoid is a reference ellipsoid of revolution given by its semi-major
// axis A in metres and its inverse flattening InvF. InvF == 0 denotes a
// sphere of radius A.
type Ellipsoid struct {
	A    float64 // semi-major axis in metres
	InvF float64 // inverse flattening 1/f; 0 for a sphere
}

// Common ellipsoids. Values as in the EPSG registry; ellipsoids that EPSG
// defines by semi-minor axis are converted to inverse flattening.
var (
	WGS84             = Ellipsoid{A: 6378137, InvF: 298.257223563}   // EPSG:7030
	GRS80             = Ellipsoid{A: 6378137, InvF: 298.257222101}   // EPSG:7019
	Bessel1841        = Ellipsoid{A: 6377397.155, InvF: 299.1528128} // EPSG:7004
	Clarke1866        = ellipsoidAB(6378206.4, 6356583.8)            // EPSG:7008
	International1924 = Ellipsoid{A: 6378388, InvF: 297}             // EPSG:7022 (Hayford)
	Airy1830          = Ellipsoid{A: 6377563.396, InvF: 299.3249646} // EPSG:7001
	Krassowsky1940    = Ellipsoid{A: 6378245, InvF: 298.3}           // EPSG:7024
	GRS67             = Ellipsoid{A: 6378160, InvF: 298.247167427}   // EPSG:7036
	Clarke1880IGN     = ellipsoidAB(6378249.2, 6356515)              // EPSG:7011
	WGS72             = Ellipsoid{A: 6378135, InvF: 298.26}          // EPSG:7043
)

// ellipsoidAB builds an Ellipsoid from semi-major and semi-minor axis.
func ellipsoidAB(a, b float64) Ellipsoid {
	if a == b {
		return Ellipsoid{A: a}
	}
	return Ellipsoid{A: a, InvF: a / (a - b)}
}

// NewEllipsoidAB returns the ellipsoid with semi-major axis a and semi-minor
// axis b (both in metres).
func NewEllipsoidAB(a, b float64) Ellipsoid { return ellipsoidAB(a, b) }

// F returns the flattening (0 for a sphere).
func (e Ellipsoid) F() float64 {
	if e.InvF == 0 {
		return 0
	}
	return 1 / e.InvF
}

// B returns the semi-minor axis in metres.
func (e Ellipsoid) B() float64 { return e.A * (1 - e.F()) }

// E2 returns the first eccentricity squared.
func (e Ellipsoid) E2() float64 {
	f := e.F()
	return f * (2 - f)
}

// E returns the first eccentricity.
func (e Ellipsoid) E() float64 { return math.Sqrt(e.E2()) }

// IsSphere reports whether the ellipsoid is a sphere.
func (e Ellipsoid) IsSphere() bool { return e.InvF == 0 }

// valid reports whether the ellipsoid parameters are usable.
func (e Ellipsoid) valid() bool {
	return e.A > 0 && !math.IsInf(e.A, 0) && (e.InvF == 0 || e.InvF > 1) && !math.IsNaN(e.InvF)
}

// EllipsoidByEPSG returns the ellipsoid for an EPSG ellipsoid code (as found
// in the GeoTIFF GeogEllipsoidGeoKey). ok is false for unknown codes.
func EllipsoidByEPSG(code int) (e Ellipsoid, ok bool) {
	switch code {
	case 7030:
		return WGS84, true
	case 7019:
		return GRS80, true
	case 7004:
		return Bessel1841, true
	case 7008:
		return Clarke1866, true
	case 7022:
		return International1924, true
	case 7001:
		return Airy1830, true
	case 7024:
		return Krassowsky1940, true
	case 7036:
		return GRS67, true
	case 7011:
		return Clarke1880IGN, true
	case 7043:
		return WGS72, true
	}
	return Ellipsoid{}, false
}
