package crs

import "math"

// Helmert holds the 7 parameters of a Helmert similarity transformation from
// a local datum to WGS 84, in the position vector convention (EPSG method
// 9606, PROJ +towgs84, OGC WKT1 TOWGS84). Parameters published in the
// coordinate frame convention (EPSG method 9607) are converted by negating
// the three rotations, see [HelmertFromCoordinateFrame].
//
// The transformation applied to geocentric coordinates is the small-angle
// approximation also used by PROJ:
//
//	| X' |   | Tx |             |  1   -Rz   Ry | | X |
//	| Y' | = | Ty | + (1 + S) * |  Rz   1   -Rx | | Y |
//	| Z' |   | Tz |             | -Ry   Rx   1  | | Z |
//
// with rotations converted from arc-seconds to radians and S from ppm.
type Helmert struct {
	Tx, Ty, Tz float64 // translations in metres
	Rx, Ry, Rz float64 // rotations in arc-seconds (position vector convention)
	S          float64 // scale difference in parts per million
}

// HelmertFromCoordinateFrame converts coordinate frame rotation parameters
// (EPSG method 9607) into the position vector convention used by [Helmert].
func HelmertFromCoordinateFrame(tx, ty, tz, rx, ry, rz, s float64) Helmert {
	return Helmert{Tx: tx, Ty: ty, Tz: tz, Rx: -rx, Ry: -ry, Rz: -rz, S: s}
}

// isZero reports whether all parameters are zero.
func (h Helmert) isZero() bool {
	return h == Helmert{}
}

// Datum is a geodetic datum: a reference ellipsoid plus an optional
// transformation to WGS 84. A nil ToWGS84 means the datum is treated as
// coincident with WGS 84 (only the ellipsoid matters for the projection
// maths); no shift is applied.
type Datum struct {
	Ellipsoid Ellipsoid
	ToWGS84   *Helmert
}

// Predefined datums.
//
// The Helmert parameters are the EPSG transformations that PROJ itself uses
// for the corresponding +towgs84 (or the best EPSG Helmert alternative to
// a grid based PROJ transformation). Their accuracy is that of the EPSG
// transformation (stated in metres below); for sub-metre work a grid based
// transformation would be required, which this package does not provide.
var (
	// DatumWGS84 is the World Geodetic System 1984 (EPSG:6326).
	DatumWGS84 = Datum{Ellipsoid: WGS84}
	// DatumETRS89 is the European Terrestrial Reference System 1989
	// (EPSG:6258), treated as identical to WGS 84 (EPSG:1149, 1 m).
	DatumETRS89 = Datum{Ellipsoid: GRS80}
	// DatumNAD83 is the North American Datum 1983 (EPSG:6269), treated as
	// identical to WGS 84 (EPSG:1188, 4 m).
	DatumNAD83 = Datum{Ellipsoid: GRS80}
	// DatumGDA94 is the Geocentric Datum of Australia 1994 (EPSG:6283),
	// treated as identical to WGS 84 (EPSG:1150, 3 m).
	DatumGDA94 = Datum{Ellipsoid: GRS80}
	// DatumRGF93 is the Reseau Geodesique Francais 1993 (EPSG:6171),
	// treated as identical to WGS 84 (EPSG:1671, 1 m).
	DatumRGF93 = Datum{Ellipsoid: GRS80}
	// DatumDHDN is the Deutsches Hauptdreiecksnetz (EPSG:6314) with
	// EPSG:1777 "DHDN to WGS 84 (2)" (3 m, former West Germany), the
	// parameters PROJ emits as +towgs84 for DHDN based CRSs.
	DatumDHDN = Datum{Ellipsoid: Bessel1841, ToWGS84: &Helmert{
		Tx: 598.1, Ty: 73.7, Tz: 418.2, Rx: 0.202, Ry: 0.045, Rz: -2.455, S: 6.7}}
	// DatumOSGB36 is the Ordnance Survey of Great Britain 1936 datum
	// (EPSG:6277) with EPSG:1314 "OSGB36 to WGS 84 (6)" (2 m). PROJ prefers
	// the OSTN15 grid when available.
	DatumOSGB36 = Datum{Ellipsoid: Airy1830, ToWGS84: &Helmert{
		Tx: 446.448, Ty: -125.157, Tz: 542.06, Rx: 0.15, Ry: 0.247, Rz: 0.842, S: -20.489}}
	// DatumAmersfoort is the Dutch Amersfoort datum (EPSG:6289) with
	// EPSG:4833 "Amersfoort to WGS 84 (4)" (1 m), converted from coordinate
	// frame to position vector rotations. PROJ prefers RDNAPTRANS grids
	// when available.
	DatumAmersfoort = Datum{Ellipsoid: Bessel1841, ToWGS84: &Helmert{
		Tx: 565.4171, Ty: 50.3319, Tz: 465.5524,
		Rx: -0.398957388243134, Ry: 0.343987817378283, Rz: -1.87740163998045, S: 4.0725}}
	// DatumCH1903Plus is the Swiss CH1903+ datum (EPSG:6150) with
	// EPSG:1676 "CH1903+ to ETRS89 (1)" used as WGS 84 (1 m).
	DatumCH1903Plus = Datum{Ellipsoid: Bessel1841, ToWGS84: &Helmert{
		Tx: 674.374, Ty: 15.056, Tz: 405.346}}
	// DatumNTF is the Nouvelle Triangulation Francaise (EPSG:6275, and
	// EPSG:6807 for NTF (Paris), which differs only in the prime meridian)
	// with EPSG:1193 "NTF to WGS 84 (1)" (2 m). PROJ applies the same
	// Helmert for NTF (Paris), as part of EPSG:8094; it prefers the
	// ntf_r93 grid when available.
	DatumNTF = Datum{Ellipsoid: Clarke1880IGN, ToWGS84: &Helmert{
		Tx: -168, Ty: -60, Tz: 320}}
)

// DatumByEPSG returns a predefined datum for an EPSG geodetic datum code (as
// found in the GeoTIFF GeogGeodeticDatumGeoKey). ok is false for unknown
// codes.
func DatumByEPSG(code int) (d Datum, ok bool) {
	switch code {
	case 6326:
		return DatumWGS84, true
	case 6258:
		return DatumETRS89, true
	case 6269:
		return DatumNAD83, true
	case 6283:
		return DatumGDA94, true
	case 6171:
		return DatumRGF93, true
	case 6314:
		return DatumDHDN, true
	case 6277:
		return DatumOSGB36, true
	case 6289:
		return DatumAmersfoort, true
	case 6150:
		return DatumCH1903Plus, true
	case 6275, 6807:
		// The prime meridian of 6807 (Paris) is not part of Datum; it
		// comes from the CRS, see WithPrimeMeridian.
		return DatumNTF, true
	}
	return Datum{}, false
}

// arcsecToRad converts arc-seconds to radians.
const arcsecToRad = math.Pi / (180 * 3600)

// geoEllipsoid caches the ellipsoid constants needed for geodetic <->
// geocentric conversions.
type geoEllipsoid struct {
	a, b, es, e2s float64 // semi-axes, e^2, second eccentricity squared
}

func newGeoEllipsoid(e Ellipsoid) geoEllipsoid {
	es := e.E2()
	return geoEllipsoid{a: e.A, b: e.B(), es: es, e2s: es / (1 - es)}
}

// toCart converts geodetic lon/lat (radians, height 0) to geocentric XYZ.
func (g *geoEllipsoid) toCart(lam, phi float64) (x, y, z float64) {
	sp, cp := math.Sincos(phi)
	sl, cl := math.Sincos(lam)
	n := g.a / math.Sqrt(1-g.es*sp*sp)
	return n * cp * cl, n * cp * sl, n * (1 - g.es) * sp
}

// fromCart converts geocentric XYZ to geodetic lon/lat (radians), using
// Bowring's closed form as PROJ's "cart" does. The height is discarded.
func (g *geoEllipsoid) fromCart(x, y, z float64) (lam, phi float64) {
	p := math.Hypot(x, y)
	theta := math.Atan2(z*g.a, p*g.b)
	s, c := math.Sincos(theta)
	phi = math.Atan2(z+g.e2s*g.b*s*s*s, p-g.es*g.a*c*c*c)
	lam = math.Atan2(y, x)
	return lam, phi
}

// datumShift transforms geodetic coordinates between a local datum and WGS
// 84. The zero value is the identity.
type datumShift struct {
	active     bool
	local      geoEllipsoid
	wgs        geoEllipsoid
	tx, ty, tz float64
	r          [3][3]float64 // position vector rotation matrix (small angle)
	scale      float64
}

func newDatumShift(d Datum) datumShift {
	if d.ToWGS84 == nil || d.ToWGS84.isZero() {
		return datumShift{}
	}
	h := *d.ToWGS84
	rx, ry, rz := h.Rx*arcsecToRad, h.Ry*arcsecToRad, h.Rz*arcsecToRad
	return datumShift{
		active: true,
		local:  newGeoEllipsoid(d.Ellipsoid),
		wgs:    newGeoEllipsoid(WGS84),
		tx:     h.Tx, ty: h.Ty, tz: h.Tz,
		r: [3][3]float64{
			{1, -rz, ry},
			{rz, 1, -rx},
			{-ry, rx, 1},
		},
		scale: 1 + h.S*1e-6,
	}
}

// toWGS84 shifts local geodetic lon/lat (radians) to WGS 84.
func (s *datumShift) toWGS84(lam, phi float64) (float64, float64) {
	if !s.active {
		return lam, phi
	}
	x, y, z := s.local.toCart(lam, phi)
	r := &s.r
	x, y, z = s.scale*(r[0][0]*x+r[0][1]*y+r[0][2]*z)+s.tx,
		s.scale*(r[1][0]*x+r[1][1]*y+r[1][2]*z)+s.ty,
		s.scale*(r[2][0]*x+r[2][1]*y+r[2][2]*z)+s.tz
	lam2, phi2 := s.wgs.fromCart(x, y, z)
	return keepTurn(lam, lam2), phi2
}

// fromWGS84 shifts WGS 84 geodetic lon/lat (radians) to the local datum.
// Like PROJ, the inverse uses the transposed rotation matrix.
func (s *datumShift) fromWGS84(lam, phi float64) (float64, float64) {
	if !s.active {
		return lam, phi
	}
	x, y, z := s.wgs.toCart(lam, phi)
	x, y, z = (x-s.tx)/s.scale, (y-s.ty)/s.scale, (z-s.tz)/s.scale
	r := &s.r
	x, y, z = r[0][0]*x+r[1][0]*y+r[2][0]*z,
		r[0][1]*x+r[1][1]*y+r[2][1]*z,
		r[0][2]*x+r[1][2]*y+r[2][2]*z
	lam2, phi2 := s.local.fromCart(x, y, z)
	return keepTurn(lam, lam2), phi2
}

// keepTurn returns shifted (a longitude in (-pi, pi]) moved by a multiple
// of 2*pi so that it is as close as possible to orig. This preserves the
// longitude range the caller used (e.g. 0..360).
func keepTurn(orig, shifted float64) float64 {
	return orig + wrapPi(shifted-orig)
}
