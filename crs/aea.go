package crs

import (
	"fmt"
	"math"
)

// aea implements the Albers Equal Area conic projection (EPSG method 9822,
// EPSG GN7-2 section 3.2.6). The inverse solves q -> latitude exactly by
// Newton iteration.
type aea struct {
	e, a, n, c, rho0, qp, fe, fn float64
}

func newAea(el Ellipsoid, lat0, lat1, lat2, fe, fn float64) (*aea, error) {
	for _, v := range []float64{lat0, lat1, lat2} {
		if !finite(v) || math.Abs(v) > 90 {
			return nil, ErrInvalidParameter
		}
	}
	if !finite(fe) || !finite(fn) || !el.valid() {
		return nil, ErrInvalidParameter
	}
	e := el.E()
	phi1, phi2 := lat1*deg2rad, lat2*deg2rad
	m1 := mfn(phi1, e)
	q1 := qsfn(math.Sin(phi1), e)
	var n float64
	if math.Abs(lat1-lat2) < 1e-10 {
		n = math.Sin(phi1)
	} else {
		m2 := mfn(phi2, e)
		q2 := qsfn(math.Sin(phi2), e)
		n = (m1*m1 - m2*m2) / (q2 - q1)
	}
	if math.Abs(n) < 1e-10 || !finite(n) {
		return nil, ErrInvalidParameter
	}
	p := &aea{e: e, a: el.A, n: n, qp: qsfn(1, e), fe: fe, fn: fn}
	p.c = m1*m1 + n*q1
	var ok bool
	p.rho0, ok = p.rho(qsfn(math.Sin(lat0*deg2rad), e))
	if !ok {
		return nil, ErrInvalidParameter
	}
	return p, nil
}

func (p *aea) rho(q float64) (float64, bool) {
	v := p.c - p.n*q
	if v < 0 {
		if v > -1e-12 {
			v = 0
		} else {
			return 0, false
		}
	}
	return p.a * math.Sqrt(v) / p.n, true
}

func (p *aea) fwd(lam, phi float64) (x, y float64, ok bool) {
	r, ok := p.rho(qsfn(math.Sin(phi), p.e))
	if !ok {
		return 0, 0, false
	}
	st, ct := math.Sincos(p.n * lam)
	return p.fe + r*st, p.fn + p.rho0 - r*ct, true
}

func (p *aea) inv(x, y float64) (lam, phi float64, ok bool) {
	x -= p.fe
	y = p.rho0 - (y - p.fn)
	if p.n < 0 {
		x, y = -x, -y
	}
	r := math.Hypot(x, y)
	theta := math.Atan2(x, y)
	rn := r * p.n / p.a
	q := (p.c - rn*rn) / p.n
	phi, ok = latFromQ(q, p.qp, p.e)
	return theta / p.n, phi, ok
}

// NewAlbersEqualArea returns the Albers Equal Area conic projection (EPSG
// method 9822) with false origin lat0/lon0 and standard parallels lat1 and
// lat2 (degrees).
func NewAlbersEqualArea(d Datum, lat0, lon0, lat1, lat2, fe, fn float64) Projection {
	p, err := newAea(d.Ellipsoid, lat0, lat1, lat2, fe, fn)
	name := fmt.Sprintf("Albers Equal Area (lat0=%g lon0=%g lat1=%g lat2=%g fe=%g fn=%g)", lat0, lon0, lat1, lat2, fe, fn)
	return newProjected(name, d, lon0, engineOrNil(p, err), err)
}
