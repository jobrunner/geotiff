// Copyright 2026 Jo Brunner
// SPDX-License-Identifier: Apache-2.0
//
// Derived from PROJ (https://proj.org), src/gauss.cpp and src/projections/sterea.cpp, translated to Go.
// Copyright (c) 2003 Gerald I. Evenden, and PROJ contributors.
// Used under the MIT license, see LICENSES/PROJ.txt.

package crs

import (
	"fmt"
	"math"
)

// sterea implements the Oblique Stereographic projection (EPSG method 9809,
// "double stereographic"): a conformal mapping of the ellipsoid onto the
// Gauss conformal sphere followed by a spherical stereographic projection.
// The formulation follows PROJ's sterea/gauss implementation, which is
// equivalent to EPSG GN7-2 section 3.5.1.
type sterea struct {
	e, c, k, ratexp     float64 // Gauss sphere constants
	phic0, sinc0, cosc0 float64
	r2k0a               float64 // 2 * R * k0 * a (R relative to a)
	fe, fn              float64
}

func srat(esinp, ratexp float64) float64 {
	return math.Pow((1-esinp)/(1+esinp), ratexp)
}

func newSterea(el Ellipsoid, lat0, k0, fe, fn float64) (*sterea, error) {
	if !finite(lat0) || math.Abs(lat0) >= 90 || !(k0 > 0) || !finite(k0) || !finite(fe) || !finite(fn) || !el.valid() {
		return nil, ErrInvalidParameter
	}
	e := el.E()
	es := e * e
	phi0 := lat0 * deg2rad
	sphi, cphi := math.Sincos(phi0)
	cphi *= cphi
	rc := math.Sqrt(1-es) / (1 - es*sphi*sphi)
	s := &sterea{e: e, fe: fe, fn: fn}
	s.c = math.Sqrt(1 + es*cphi*cphi/(1-es))
	s.phic0 = math.Asin(sphi / s.c)
	s.ratexp = 0.5 * s.c * e
	s.k = math.Tan(0.5*s.phic0+math.Pi/4) /
		(math.Pow(math.Tan(0.5*phi0+math.Pi/4), s.c) * srat(e*sphi, s.ratexp))
	s.sinc0, s.cosc0 = math.Sincos(s.phic0)
	s.r2k0a = 2 * rc * k0 * el.A
	return s, nil
}

func (s *sterea) fwd(lam, phi float64) (x, y float64, ok bool) {
	// Ellipsoid -> Gauss sphere.
	var chi float64
	if math.Abs(phi) >= halfPi {
		chi = phi
	} else {
		chi = 2*math.Atan(s.k*math.Pow(math.Tan(0.5*phi+math.Pi/4), s.c)*srat(s.e*math.Sin(phi), s.ratexp)) - halfPi
	}
	lam *= s.c
	sinc, cosc := math.Sincos(chi)
	sl, cl := math.Sincos(lam)
	den := 1 + s.sinc0*sinc + s.cosc0*cosc*cl
	if den <= 1e-12 { // antipode of the origin on the sphere
		return 0, 0, false
	}
	k := s.r2k0a / den
	return s.fe + k*cosc*sl, s.fn + k*(s.cosc0*sinc-s.sinc0*cosc*cl), true
}

func (s *sterea) inv(x, y float64) (lam, phi float64, ok bool) {
	x = (x - s.fe) / s.r2k0a
	y = (y - s.fn) / s.r2k0a
	var chi float64
	if rho := math.Hypot(x, y); rho != 0 {
		c := 2 * math.Atan(rho)
		sc, cc := math.Sincos(c)
		chi = math.Asin(math.Max(-1, math.Min(1, cc*s.sinc0+y*sc*s.cosc0/rho)))
		lam = math.Atan2(x*sc, rho*s.cosc0*cc-y*s.sinc0*sc)
	} else {
		chi = s.phic0
	}
	// Gauss sphere -> ellipsoid.
	lam /= s.c
	if math.Abs(chi) >= halfPi {
		return lam, chi, true
	}
	num := math.Pow(math.Tan(0.5*chi+math.Pi/4)/s.k, 1/s.c)
	phi = chi
	for i := 0; i < 30; i++ {
		next := 2*math.Atan(num*srat(s.e*math.Sin(phi), -0.5*s.e)) - halfPi
		if math.Abs(next-phi) < 1e-15 {
			phi = next
			break
		}
		phi = next
	}
	return lam, phi, true
}

// NewObliqueStereographic returns the Oblique Stereographic projection (EPSG
// method 9809, e.g. Amersfoort / RD New) centred at lat0/lon0 (degrees)
// with scale factor k0 at the centre.
func NewObliqueStereographic(d Datum, lat0, lon0, k0, fe, fn float64) Projection {
	s, err := newSterea(d.Ellipsoid, lat0, k0, fe, fn)
	name := fmt.Sprintf("Oblique Stereographic (lat0=%g lon0=%g k0=%g fe=%g fn=%g)", lat0, lon0, k0, fe, fn)
	return newProjected(name, d, lon0, engineOrNil(s, err), err)
}
