package crs

import (
	"fmt"
	"math"
)

// laea implements the ellipsoidal Lambert Azimuthal Equal Area projection
// (EPSG method 9820, EPSG GN7-2 section 3.3.4), including the polar
// aspects. The inverse solves the authalic latitude exactly by Newton
// iteration instead of the truncated series.
type laea struct {
	e, a, qp, rq float64
	sinb0, cosb0 float64
	d            float64
	fe, fn       float64
	mode         int // 0 oblique/equatorial, 1 north polar, -1 south polar
}

func newLaea(el Ellipsoid, lat0, fe, fn float64) (*laea, error) {
	if !finite(lat0) || math.Abs(lat0) > 90 || !finite(fe) || !finite(fn) || !el.valid() {
		return nil, ErrInvalidParameter
	}
	e := el.E()
	l := &laea{e: e, a: el.A, fe: fe, fn: fn}
	l.qp = qsfn(1, e)
	l.rq = el.A * math.Sqrt(l.qp/2)
	switch {
	case lat0 == 90:
		l.mode = 1
		return l, nil
	case lat0 == -90:
		l.mode = -1
		return l, nil
	}
	phi0 := lat0 * deg2rad
	s0, c0 := math.Sincos(phi0)
	q0 := qsfn(s0, e)
	l.sinb0 = q0 / l.qp
	l.cosb0 = math.Sqrt(1 - l.sinb0*l.sinb0)
	l.d = el.A * (c0 / math.Sqrt(1-e*e*s0*s0)) / (l.rq * l.cosb0)
	return l, nil
}

func (l *laea) fwd(lam, phi float64) (x, y float64, ok bool) {
	sl, cl := math.Sincos(lam)
	q := qsfn(math.Sin(phi), l.e)
	switch l.mode {
	case 1:
		rho := l.a * math.Sqrt(math.Max(0, l.qp-q))
		return l.fe + rho*sl, l.fn - rho*cl, true
	case -1:
		rho := l.a * math.Sqrt(math.Max(0, l.qp+q))
		return l.fe + rho*sl, l.fn + rho*cl, true
	}
	sinb := q / l.qp
	cosb := math.Sqrt(math.Max(0, 1-sinb*sinb))
	den := 1 + l.sinb0*sinb + l.cosb0*cosb*cl
	if den <= 1e-14 { // antipode of the origin
		return 0, 0, false
	}
	b := l.rq * math.Sqrt(2/den)
	return l.fe + b*l.d*cosb*sl, l.fn + (b/l.d)*(l.cosb0*sinb-l.sinb0*cosb*cl), true
}

func (l *laea) inv(x, y float64) (lam, phi float64, ok bool) {
	x -= l.fe
	y -= l.fn
	var q float64
	switch l.mode {
	case 1, -1:
		rho2 := (x*x + y*y) / (l.a * l.a)
		if l.mode == 1 {
			q = l.qp - rho2
			lam = math.Atan2(x, -y)
		} else {
			q = rho2 - l.qp
			lam = math.Atan2(x, y)
		}
	default:
		xd, yd := x/l.d, y*l.d
		rho := math.Hypot(xd, yd)
		if rho == 0 {
			q = l.sinb0 * l.qp
			lam = 0
			break
		}
		h := rho / (2 * l.rq)
		if h > 1 {
			return 0, 0, false
		}
		c := 2 * math.Asin(h)
		sc, cc := math.Sincos(c)
		sinb := cc*l.sinb0 + yd*sc*l.cosb0/rho
		q = l.qp * sinb
		lam = math.Atan2(xd*sc, rho*l.cosb0*cc-yd*l.sinb0*sc)
	}
	phi, ok = latFromQ(q, l.qp, l.e)
	return lam, phi, ok
}

// NewLambertAzimuthalEqualArea returns the ellipsoidal Lambert Azimuthal
// Equal Area projection (EPSG method 9820) centred at lat0/lon0 (degrees).
// The antipode of the centre returns ErrOutOfDomain.
func NewLambertAzimuthalEqualArea(d Datum, lat0, lon0, fe, fn float64) Projection {
	l, err := newLaea(d.Ellipsoid, lat0, fe, fn)
	name := fmt.Sprintf("Lambert Azimuthal Equal Area (lat0=%g lon0=%g fe=%g fn=%g)", lat0, lon0, fe, fn)
	return newProjected(name, d, lon0, engineOrNil(l, err), err)
}
