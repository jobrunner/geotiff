package crs

import (
	"fmt"
	"math"
)

// lcc implements the Lambert Conic Conformal projection, one standard
// parallel (EPSG method 9801) and two standard parallels (EPSG method 9802),
// following EPSG GN7-2 section 3.2.1. The function t of GN7-2 is evaluated
// as exp(-psi) with psi the isometric latitude, which is numerically more
// robust.
type lcc struct {
	e, n, aF, rF, fe, fn float64 // aF = a*F*k0
}

// mfn returns m = cos(phi)/sqrt(1 - e^2 sin^2(phi)).
func mfn(phi, e float64) float64 {
	s, c := math.Sincos(phi)
	return c / math.Sqrt(1-e*e*s*s)
}

func newLcc(el Ellipsoid, lat0, lat1, lat2, k0, fe, fn float64) (*lcc, error) {
	for _, v := range []float64{lat0, lat1, lat2} {
		if !finite(v) || math.Abs(v) >= 90 {
			return nil, ErrInvalidParameter
		}
	}
	if !(k0 > 0) || !finite(k0) || !finite(fe) || !finite(fn) || !el.valid() {
		return nil, ErrInvalidParameter
	}
	e := el.E()
	phi1, phi2 := lat1*deg2rad, lat2*deg2rad
	m1 := mfn(phi1, e)
	psi1 := isometric(phi1, e)
	var n float64
	if math.Abs(lat1-lat2) < 1e-10 {
		n = math.Sin(phi1)
	} else {
		m2 := mfn(phi2, e)
		psi2 := isometric(phi2, e)
		// n = (ln m1 - ln m2) / (ln t1 - ln t2) with ln t = -psi.
		n = (math.Log(m1) - math.Log(m2)) / (psi2 - psi1)
	}
	if math.Abs(n) < 1e-10 || !finite(n) {
		return nil, ErrInvalidParameter
	}
	// F = m1 / (n t1^n), t1^n = exp(-n psi1).
	F := m1 / (n * math.Exp(-n*psi1))
	l := &lcc{e: e, n: n, aF: el.A * F * k0, fe: fe, fn: fn}
	l.rF = l.aF * math.Exp(-n*isometric(lat0*deg2rad, e))
	return l, nil
}

func (l *lcc) fwd(lam, phi float64) (x, y float64, ok bool) {
	// r = a F k0 t^n; infinite at the pole opposite to the cone apex.
	psi := isometric(phi, l.e)
	r := l.aF * math.Exp(-l.n*psi)
	if !finite(r) {
		return 0, 0, false
	}
	st, ct := math.Sincos(l.n * lam)
	return l.fe + r*st, l.fn + l.rF - r*ct, true
}

func (l *lcc) inv(x, y float64) (lam, phi float64, ok bool) {
	x -= l.fe
	y = l.rF - (y - l.fn)
	if l.n < 0 {
		x, y = -x, -y
	}
	r := math.Hypot(x, y)
	if r == 0 {
		return 0, math.Copysign(halfPi, l.n), true
	}
	theta := math.Atan2(x, y)
	psi := -math.Log(r/math.Abs(l.aF)) / l.n
	return theta / l.n, latFromIsometric(psi, l.e), true
}

// NewLambertConformalConic2SP returns the Lambert Conic Conformal projection
// with two standard parallels lat1 and lat2 (EPSG method 9802). lat0/lon0
// is the false origin. Angles in degrees.
func NewLambertConformalConic2SP(d Datum, lat0, lon0, lat1, lat2, fe, fn float64) Projection {
	l, err := newLcc(d.Ellipsoid, lat0, lat1, lat2, 1, fe, fn)
	name := fmt.Sprintf("Lambert Conformal Conic 2SP (lat0=%g lon0=%g lat1=%g lat2=%g fe=%g fn=%g)", lat0, lon0, lat1, lat2, fe, fn)
	return newProjected(name, d, lon0, engineOrNil(l, err), err)
}

// NewLambertConformalConic1SP returns the Lambert Conic Conformal projection
// with one standard parallel lat0 and scale factor k0 on it (EPSG method
// 9801). Angles in degrees.
func NewLambertConformalConic1SP(d Datum, lat0, lon0, k0, fe, fn float64) Projection {
	l, err := newLcc(d.Ellipsoid, lat0, lat0, lat0, k0, fe, fn)
	name := fmt.Sprintf("Lambert Conformal Conic 1SP (lat0=%g lon0=%g k0=%g fe=%g fn=%g)", lat0, lon0, k0, fe, fn)
	return newProjected(name, d, lon0, engineOrNil(l, err), err)
}
