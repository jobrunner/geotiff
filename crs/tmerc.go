package crs

import (
	"fmt"
	"math"
	"math/cmplx"
)

// tmerc implements the ellipsoidal Transverse Mercator projection (EPSG
// method 9807) with the Krüger series to order n^6 in the formulation of
// Karney (2011), "Transverse Mercator with an accuracy of a few
// nanometers", J. Geodesy 85(8). This is equivalent to PROJ's default
// ("exact"/etmerc, Poder/Engsager) algorithm: within a few thousand
// kilometres of the central meridian the series error is far below 1 mm.
type tmerc struct {
	e            float64
	k0A          float64 // k0 * rectifying radius A
	alp, bet     [6]float64
	fe, fn, y0   float64 // false easting/northing; y0 = k0*A*xi(lat0)
	maxLamOffset float64
}

func newTmerc(el Ellipsoid, lat0, k0, fe, fn float64) (*tmerc, error) {
	if !(k0 > 0) || !finite(lat0) || math.Abs(lat0) > 90 || !finite(fe) || !finite(fn) || !el.valid() {
		return nil, ErrInvalidParameter
	}
	f := el.F()
	n := f / (2 - f)
	n2 := n * n
	t := &tmerc{e: el.E(), fe: fe, fn: fn, maxLamOffset: halfPi}
	A := el.A / (1 + n) * (1 + n2*(1./4+n2*(1./64+n2/256)))
	t.k0A = k0 * A
	// Krüger coefficients alpha_j (forward) and beta_j (inverse), Karney
	// (2011) eq. 35 and 36, truncated after n^6.
	n3, n4, n5, n6 := n2*n, n2*n2, n2*n2*n, n2*n2*n2
	t.alp = [6]float64{
		n/2 - 2*n2/3 + 5*n3/16 + 41*n4/180 - 127*n5/288 + 7891*n6/37800,
		13*n2/48 - 3*n3/5 + 557*n4/1440 + 281*n5/630 - 1983433*n6/1935360,
		61*n3/240 - 103*n4/140 + 15061*n5/26880 + 167603*n6/181440,
		49561*n4/161280 - 179*n5/168 + 6601661*n6/7257600,
		34729*n5/80640 - 3418889*n6/1995840,
		212378941 * n6 / 319334400,
	}
	t.bet = [6]float64{
		n/2 - 2*n2/3 + 37*n3/96 - n4/360 - 81*n5/512 + 96199*n6/604800,
		n2/48 + n3/15 - 437*n4/1440 + 46*n5/105 - 1118711*n6/3870720,
		17*n3/480 - 37*n4/840 - 209*n5/4480 + 5569*n6/90720,
		4397*n4/161280 - 11*n5/504 - 830251*n6/7257600,
		4583*n5/161280 - 108847*n6/3991680,
		20648693 * n6 / 638668800,
	}
	// Northing of the latitude of origin on the central meridian.
	if lat0 != 0 {
		_, t.y0, _ = t.project(0, lat0*deg2rad)
	}
	return t, nil
}

// clenshawSin evaluates sum_{j=1..6} c[j-1] * sin(2*j*z) for complex z.
func clenshawSin(c *[6]float64, z complex128) complex128 {
	z2 := 2 * z
	s, co := cmplx.Sin(z2), cmplx.Cos(z2)
	m := 2 * co
	var b1, b2 complex128
	for k := 5; k >= 0; k-- {
		b1, b2 = complex(c[k], 0)+m*b1-b2, b1
	}
	return s * b1
}

// project returns the unshifted (no false origin) TM coordinates.
func (t *tmerc) project(lam, phi float64) (x, y float64, ok bool) {
	if math.Abs(lam) > t.maxLamOffset {
		return 0, 0, false
	}
	sl, cl := math.Sincos(lam)
	var taup float64
	if math.Abs(phi) >= halfPi {
		taup = math.Copysign(math.Inf(1), phi)
	} else {
		taup = taupf(math.Tan(phi), t.e)
	}
	var xip, etap float64
	if math.IsInf(taup, 0) {
		xip, etap = math.Copysign(halfPi, taup), 0
	} else {
		xip = math.Atan2(taup, cl)
		etap = math.Asinh(sl / math.Hypot(taup, cl))
		// eta' grows without bound towards (lam, phi) = (+-90, 0), where
		// the projection is singular. Beyond |eta'| = 3 (about 84 degrees
		// from the central meridian on the equator, point scale > 100) the
		// result is useless and the series loses accuracy: reject it.
		if !(math.Abs(etap) <= 3) {
			return 0, 0, false
		}
	}
	z := complex(xip, etap)
	z += clenshawSin(&t.alp, z)
	return t.k0A * imag(z), t.k0A * real(z), true
}

func (t *tmerc) fwd(lam, phi float64) (x, y float64, ok bool) {
	x, y, ok = t.project(lam, phi)
	return x + t.fe, y - t.y0 + t.fn, ok
}

func (t *tmerc) inv(x, y float64) (lam, phi float64, ok bool) {
	xi := (y - t.fn + t.y0) / t.k0A
	eta := (x - t.fe) / t.k0A
	if math.Abs(xi) > math.Pi || math.Abs(eta) > 3.5 {
		return 0, 0, false
	}
	z := complex(xi, eta)
	z -= clenshawSin(&t.bet, z)
	xip, etap := real(z), imag(z)
	sxip, cxip := math.Sincos(xip)
	shetap := math.Sinh(etap)
	r := math.Hypot(shetap, cxip)
	if r == 0 {
		return 0, math.Copysign(halfPi, sxip), true
	}
	taup := sxip / r
	lam = math.Atan2(shetap, cxip)
	phi = math.Atan(tauf(taup, t.e))
	return lam, phi, true
}

// NewTransverseMercator returns a Transverse Mercator projection (EPSG
// method 9807) on datum d. Angles are in degrees, false easting/northing in
// metres. Points more than 90 degrees of longitude away from the central
// meridian lon0, and points close to the singularities at 90 degrees from
// it on the equator (where the point scale exceeds 100), return
// ErrOutOfDomain. Accuracy is better than 1 mm within a few thousand
// kilometres of the central meridian and degrades slowly beyond.
func NewTransverseMercator(d Datum, lat0, lon0, k0, falseEasting, falseNorthing float64) Projection {
	t, err := newTmerc(d.Ellipsoid, lat0, k0, falseEasting, falseNorthing)
	name := fmt.Sprintf("Transverse Mercator (lat0=%g lon0=%g k0=%g fe=%g fn=%g)", lat0, lon0, k0, falseEasting, falseNorthing)
	return newProjected(name, d, lon0, engineOrNil(t, err), err)
}

// NewUTM returns the Universal Transverse Mercator projection for zone
// 1..60 on datum d, northern or southern hemisphere.
func NewUTM(d Datum, zone int, north bool) Projection {
	if zone < 1 || zone > 60 {
		return newProjected("UTM (invalid zone)", d, 0, nil, ErrInvalidParameter)
	}
	fn := 0.0
	hemi := "N"
	if !north {
		fn = 10000000
		hemi = "S"
	}
	t, err := newTmerc(d.Ellipsoid, 0, 0.9996, 500000, fn)
	return newProjected(fmt.Sprintf("UTM zone %d%s", zone, hemi), d, float64(6*zone-183), engineOrNil(t, err), err)
}

// engineOrNil avoids storing a typed nil pointer in the engine interface.
func engineOrNil[T engine](e T, err error) engine {
	if err != nil {
		return nil
	}
	return e
}
