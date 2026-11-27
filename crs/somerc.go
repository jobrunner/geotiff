// Copyright 2026 Jo Brunner
// SPDX-License-Identifier: Apache-2.0
//
// Derived from PROJ (https://proj.org), src/projections/somerc.cpp,
// translated to Go. Used under the MIT license, see LICENSES/PROJ.txt.

package crs

import (
	"fmt"
	"math"
)

// somerc implements the Swiss Oblique Mercator projection (Rosenmund 1903)
// as used by the Swiss grids LV03/LV95. EPSG encodes these CRSs with the
// Hotine Oblique Mercator variant B method (9815) with azimuth and
// rectified grid angle 90 degrees; PROJ maps them to its "somerc"
// implementation, which this code follows (oblique conformal sphere
// followed by a transverse spherical Mercator).
type somerc struct {
	e, hlfE, c, k, kR, sinp0, cosp0, rOneEs float64
	fe, fn                                  float64
}

func newSomerc(el Ellipsoid, lat0, k0, fe, fn float64) (*somerc, error) {
	if !finite(lat0) || math.Abs(lat0) >= 90 || !(k0 > 0) || !finite(k0) || !finite(fe) || !finite(fn) || !el.valid() {
		return nil, ErrInvalidParameter
	}
	e := el.E()
	es := e * e
	phi0 := lat0 * deg2rad
	s := &somerc{e: e, hlfE: 0.5 * e, rOneEs: 1 / (1 - es), fe: fe, fn: fn}
	cp := math.Cos(phi0)
	cp *= cp
	s.c = math.Sqrt(1 + es*cp*cp*s.rOneEs)
	sp := math.Sin(phi0)
	s.sinp0 = sp / s.c
	phip0 := math.Asin(s.sinp0)
	s.cosp0 = math.Cos(phip0)
	sp *= e
	s.k = math.Log(math.Tan(math.Pi/4+0.5*phip0)) -
		s.c*(math.Log(math.Tan(math.Pi/4+0.5*phi0))-s.hlfE*math.Log((1+sp)/(1-sp)))
	s.kR = k0 * math.Sqrt(1-es) / (1 - sp*sp) * el.A
	return s, nil
}

func (s *somerc) fwd(lam, phi float64) (x, y float64, ok bool) {
	if math.Abs(phi) >= halfPi || math.Abs(lam*s.c) >= halfPi {
		return 0, 0, false
	}
	sp := s.e * math.Sin(phi)
	phip := 2*math.Atan(math.Exp(s.c*(math.Log(math.Tan(math.Pi/4+0.5*phi))-s.hlfE*math.Log((1+sp)/(1-sp)))+s.k)) - halfPi
	lamp := s.c * lam
	cp := math.Cos(phip)
	phipp := math.Asin(clamp1(s.cosp0*math.Sin(phip) - s.sinp0*cp*math.Cos(lamp)))
	lampp := math.Asin(clamp1(cp * math.Sin(lamp) / math.Cos(phipp)))
	return s.fe + s.kR*lampp, s.fn + s.kR*math.Log(math.Tan(math.Pi/4+0.5*phipp)), true
}

func (s *somerc) inv(x, y float64) (lam, phi float64, ok bool) {
	phipp := 2 * (math.Atan(math.Exp((y-s.fn)/s.kR)) - math.Pi/4)
	lampp := (x - s.fe) / s.kR
	cp := math.Cos(phipp)
	phip := math.Asin(clamp1(s.cosp0*math.Sin(phipp) + s.sinp0*cp*math.Cos(lampp)))
	lamp := math.Asin(clamp1(cp * math.Sin(lampp) / math.Cos(phip)))
	con := (s.k - math.Log(math.Tan(math.Pi/4+0.5*phip))) / s.c
	phi = phip
	for i := 0; i < 30; i++ {
		esp := s.e * math.Sin(phi)
		delp := (con + math.Log(math.Tan(math.Pi/4+0.5*phi)) - s.hlfE*math.Log((1+esp)/(1-esp))) *
			(1 - esp*esp) * math.Cos(phi) * s.rOneEs
		phi -= delp
		if math.Abs(delp) < 1e-15 {
			break
		}
	}
	return lamp / s.c, phi, true
}

func clamp1(v float64) float64 {
	return math.Max(-1, math.Min(1, v))
}

// NewSwissObliqueMercator returns the Swiss Oblique Mercator projection
// (EPSG method 9815 as used for the Swiss LV03/LV95 grids, PROJ "somerc")
// centred at lat0/lon0 (degrees) with scale factor k0. It is intended for
// the limited area of a national grid; points more than 90 degrees away
// from the centre return ErrOutOfDomain.
func NewSwissObliqueMercator(d Datum, lat0, lon0, k0, fe, fn float64) Projection {
	s, err := newSomerc(d.Ellipsoid, lat0, k0, fe, fn)
	name := fmt.Sprintf("Swiss Oblique Mercator (lat0=%g lon0=%g k0=%g fe=%g fn=%g)", lat0, lon0, k0, fe, fn)
	return newProjected(name, d, lon0, engineOrNil(s, err), err)
}
