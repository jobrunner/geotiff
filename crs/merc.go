package crs

import (
	"fmt"
	"math"
)

// merc implements the ellipsoidal Mercator projection (EPSG methods 9804
// variant A and 9805 variant B) and, with e == 0, the spherical form used by
// Web Mercator (EPSG method 1024).
type merc struct {
	e, ak0, fe, fn float64
}

// maxMercLat is the largest latitude accepted by Mercator (about 89.99999
// degrees, 1 m from the pole); the projection diverges at the poles.
const maxMercLat = halfPi - 1.5e-7

func (m *merc) fwd(lam, phi float64) (x, y float64, ok bool) {
	if math.Abs(phi) > maxMercLat {
		return 0, 0, false
	}
	return m.fe + m.ak0*lam, m.fn + m.ak0*isometric(phi, m.e), true
}

func (m *merc) inv(x, y float64) (lam, phi float64, ok bool) {
	lam = (x - m.fe) / m.ak0
	phi = latFromIsometric((y-m.fn)/m.ak0, m.e)
	return lam, phi, true
}

func newMerc(el Ellipsoid, k0, fe, fn float64) (*merc, error) {
	if !(k0 > 0) || !finite(k0) || !finite(fe) || !finite(fn) || !el.valid() {
		return nil, ErrInvalidParameter
	}
	return &merc{e: el.E(), ak0: el.A * k0, fe: fe, fn: fn}, nil
}

// NewMercator returns the ellipsoidal Mercator projection variant A (EPSG
// method 9804, "1SP") with scale factor k0 at the equator. Latitudes beyond
// about +-89.99999 degrees return ErrOutOfDomain.
func NewMercator(d Datum, lon0, k0, fe, fn float64) Projection {
	m, err := newMerc(d.Ellipsoid, k0, fe, fn)
	name := fmt.Sprintf("Mercator (lon0=%g k0=%g fe=%g fn=%g)", lon0, k0, fe, fn)
	return newProjected(name, d, lon0, engineOrNil(m, err), err)
}

// NewMercator2SP returns the ellipsoidal Mercator projection variant B (EPSG
// method 9805, "2SP") with true scale along the parallels +-latTS.
func NewMercator2SP(d Datum, latTS, lon0, fe, fn float64) Projection {
	var err error
	k0 := 0.0
	if !(math.Abs(latTS) < 90) {
		err = ErrInvalidParameter
	} else {
		s, c := math.Sincos(latTS * deg2rad)
		k0 = c / math.Sqrt(1-d.Ellipsoid.E2()*s*s)
	}
	var m *merc
	if err == nil {
		m, err = newMerc(d.Ellipsoid, k0, fe, fn)
	}
	name := fmt.Sprintf("Mercator 2SP (latTS=%g lon0=%g fe=%g fn=%g)", latTS, lon0, fe, fn)
	return newProjected(name, d, lon0, engineOrNil(m, err), err)
}

// NewWebMercator returns the Popular Visualisation Pseudo Mercator
// projection of EPSG:3857: spherical Mercator formulas applied to WGS 84
// lon/lat using the WGS 84 semi-major axis, without any datum shift.
// Latitudes beyond about +-89.99999 degrees return ErrOutOfDomain (the
// usual tile limit of +-85.0511 degrees is not enforced).
func NewWebMercator() Projection {
	return newProjected("WGS 84 / Pseudo-Mercator", DatumWGS84, 0,
		&merc{e: 0, ak0: WGS84.A}, nil)
}
