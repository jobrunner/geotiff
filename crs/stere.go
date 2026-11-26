package crs

import (
	"fmt"
	"math"
)

// polarStere implements the Polar Stereographic projection, variant A (EPSG
// method 9810, scale factor at the pole) and variant B (EPSG method 9829,
// standard parallel), EPSG GN7-2 section 3.5.2. The south polar aspect is
// computed as the mirrored north polar aspect.
type polarStere struct {
	e      float64
	akt    float64 // rho = akt * t, t = exp(-psi) (psi of the mirrored latitude)
	fe, fn float64
	south  bool
}

func newPolarStere(el Ellipsoid, latTS, k0, fe, fn float64, north bool) (*polarStere, error) {
	if !finite(latTS) || math.Abs(latTS) > 90 || !finite(fe) || !finite(fn) || !el.valid() {
		return nil, ErrInvalidParameter
	}
	e := el.E()
	p := &polarStere{e: e, fe: fe, fn: fn, south: !north}
	ts := math.Abs(latTS) * deg2rad
	if math.Abs(latTS) == 90 {
		// Variant A: rho = 2 a k0 t / sqrt((1+e)^(1+e) (1-e)^(1-e)).
		if !(k0 > 0) || !finite(k0) {
			return nil, ErrInvalidParameter
		}
		p.akt = 2 * el.A * k0 / math.Sqrt(math.Pow(1+e, 1+e)*math.Pow(1-e, 1-e))
	} else {
		// Variant B: rho = a mF t / tF.
		if north != (latTS > 0) {
			return nil, ErrInvalidParameter
		}
		p.akt = el.A * mfn(ts, e) / math.Exp(-isometric(ts, e))
	}
	return p, nil
}

func (p *polarStere) fwd(lam, phi float64) (x, y float64, ok bool) {
	if p.south {
		phi = -phi
	}
	if phi < 0 { // other hemisphere
		return 0, 0, false
	}
	rho := p.akt * math.Exp(-isometric(phi, p.e))
	sl, cl := math.Sincos(lam)
	if p.south {
		return p.fe + rho*sl, p.fn + rho*cl, true
	}
	return p.fe + rho*sl, p.fn - rho*cl, true
}

func (p *polarStere) inv(x, y float64) (lam, phi float64, ok bool) {
	x -= p.fe
	y -= p.fn
	if !p.south {
		y = -y
	}
	rho := math.Hypot(x, y)
	if rho == 0 {
		phi = halfPi
	} else {
		phi = latFromIsometric(-math.Log(rho/p.akt), p.e)
	}
	lam = math.Atan2(x, y)
	if p.south {
		phi = -phi
	}
	return lam, phi, true
}

// NewPolarStereographic returns a polar stereographic projection centred on
// the north (north == true) or south pole, with central meridian lon0.
//
// If |latTS| == 90 the projection is variant A (EPSG method 9810) with
// scale factor k0 at the pole. Otherwise it is variant B (EPSG method 9829)
// with true scale along the standard parallel latTS, which must lie in the
// projection's hemisphere, and k0 is ignored. Points of the opposite
// hemisphere return ErrOutOfDomain.
func NewPolarStereographic(d Datum, latTS, lon0, k0, fe, fn float64, north bool) Projection {
	p, err := newPolarStere(d.Ellipsoid, latTS, k0, fe, fn, north)
	hemi := "north"
	if !north {
		hemi = "south"
	}
	name := fmt.Sprintf("Polar Stereographic %s (latTS=%g lon0=%g k0=%g fe=%g fn=%g)", hemi, latTS, lon0, k0, fe, fn)
	return newProjected(name, d, lon0, engineOrNil(p, err), err)
}
