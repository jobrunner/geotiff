package crs

import (
	"fmt"
	"math"
)

// eqc implements the Equidistant Cylindrical projection, ellipsoidal form
// (EPSG method 1028, as evaluated by PROJ's "eqc" since PROJ 9):
//
//	x = FE + nu1 * cos(latTS) * lam
//	y = FN + M(phi)
//
// with nu1 the prime vertical radius of curvature at latTS and M the
// meridian arc length from the equator. On a sphere this reduces to the
// Plate Carrée formulas.
type eqc struct {
	ax     float64
	arc    *tmerc  // k0 = 1 TM evaluated on the central meridian gives M(phi)
	mp     float64 // meridian arc to the pole
	fe, fn float64
}

func (q *eqc) fwd(lam, phi float64) (x, y float64, ok bool) {
	_, m, _ := q.arc.project(0, phi)
	return q.fe + q.ax*lam, q.fn + m, true
}

func (q *eqc) inv(x, y float64) (lam, phi float64, ok bool) {
	m := y - q.fn
	if math.Abs(m) > q.mp*(1+1e-12) {
		return 0, 0, false
	}
	_, phi, ok = q.arc.inv(0, m)
	return (x - q.fe) / q.ax, phi, ok
}

// NewEquirectangular returns the ellipsoidal Equidistant Cylindrical
// projection (EPSG method 1028, PROJ eqc, e.g. EPSG:4087) with true scale
// along latTS, central meridian lon0 (degrees) and latitude of origin 0.
func NewEquirectangular(d Datum, latTS, lon0, fe, fn float64) Projection {
	var e engine
	var err error
	if !finite(latTS) || math.Abs(latTS) >= 90 || !finite(fe) || !finite(fn) {
		err = ErrInvalidParameter
	} else {
		var arc *tmerc
		arc, err = newTmerc(d.Ellipsoid, 0, 1, 0, 0)
		if err == nil {
			s, c := math.Sincos(latTS * deg2rad)
			nu1 := d.Ellipsoid.A / math.Sqrt(1-d.Ellipsoid.E2()*s*s)
			_, mp, _ := arc.project(0, halfPi)
			e = &eqc{ax: nu1 * c, arc: arc, mp: mp, fe: fe, fn: fn}
		}
	}
	name := fmt.Sprintf("Equidistant Cylindrical (latTS=%g lon0=%g fe=%g fn=%g)", latTS, lon0, fe, fn)
	return newProjected(name, d, lon0, e, err)
}
