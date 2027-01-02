package crs

import (
	"errors"
	"math"
	"testing"
)

// FuzzCRS builds projections from arbitrary EPSG codes and from every
// constructor with arbitrary datum and projection parameters, as a
// user-defined CRS in a GeoTIFF file provides them, and converts arbitrary
// coordinates in both directions. Nothing may panic, errors must wrap the
// documented sentinel errors, and a conversion without error must give
// finite coordinates.
func FuzzCRS(f *testing.F) {
	// code, method, a, inverse flattening, Helmert (tx, ty, tz, rx, ry, rz,
	// s), use Helmert, lat0, lon0, lat1, lat2, k0, fe, fn, prime meridian,
	// lon, lat, x, y.
	type seed struct {
		code                       int32
		method                     uint8
		a, invF                    float64
		h                          [7]float64
		helmert                    bool
		lat0, lon0, lat1, lat2, k0 float64
		fe, fn, pm, lon, lat, x, y float64
	}
	dhdn := [7]float64{598.1, 73.7, 418.2, 0.202, 0.045, -2.455, 6.7}
	for _, s := range []seed{
		{code: 4326, lon: 10, lat: 50, x: 10, y: 50},
		{code: 3857, lon: 10, lat: 50, x: 1113194.9, y: 6446275.8},
		{code: 25832, lon: 9, lat: 48, x: 500000, y: 5316000},
		{code: 31467, a: 6377397.155, invF: 299.1528128, h: dhdn, helmert: true, lon: 9, lat: 48, x: 3500000, y: 5316000},
		{code: 32760, lon: 177, lat: -45, x: 500000, y: 5000000},
		{code: 3031, lon: 0, lat: -80, x: 0, y: 1000000},
		{code: 2056, lon: 7.4, lat: 46.9, x: 2600000, y: 1200000},
		{code: 28992, lon: 5.4, lat: 52.2, x: 155000, y: 463000},
		{method: 0, a: 6378137, invF: 298.257223563, lat0: 0, lon0: 9, k0: 0.9996, fe: 500000, lon: 9, lat: 48, x: 500000, y: 5316000},
		{method: 1, a: 6378137, invF: 298.257223563, lon0: 0, k0: 1, lon: 10, lat: 50, x: 1e6, y: 6e6},
		{method: 2, a: 6378137, invF: 298.257223563, lat0: 46.5, lon0: 3, lat1: 49, lat2: 44, fe: 700000, fn: 6600000, lon: 2, lat: 48, x: 650000, y: 6860000},
		{method: 3, a: 6378137, invF: 298.257223563, lat0: 52, lon0: 10, fe: 4321000, fn: 3210000, lon: 10, lat: 52, x: 4321000, y: 3210000},
		{method: 4, a: 6378137, invF: 298.257223563, lat0: 23, lon0: -96, lat1: 29.5, lat2: 45.5, lon: -96, lat: 40, x: 0, y: 1.9e6},
		{method: 5, a: 6378137, invF: 298.257223563, lat0: 70, lon0: -45, k0: 1, lon: -45, lat: 75, x: 0, y: -1.6e6},
		{method: 6, a: 6377397.155, invF: 299.1528128, lat0: 52.15616, lon0: 5.38764, k0: 0.9999079, fe: 155000, fn: 463000, lon: 5.4, lat: 52.2, x: 155000, y: 463000},
		{method: 7, a: 6377397.155, invF: 299.1528128, lat0: 46.95241, lon0: 7.43958, k0: 1, fe: 600000, fn: 200000, lon: 7.4, lat: 46.9, x: 600000, y: 200000},
		{method: 8, a: 6378137, lat0: 0, lon0: 0, lon: 10, lat: 50, x: 1e6, y: 5e6},
		{method: 9, a: 6378137, invF: 298.257223563, lat1: 30, lon0: 0, lon: 10, lat: 50, x: 1e6, y: 5e6},
		{method: 10, a: 6378249.2, invF: 293.4660213, h: [7]float64{-168, -60, 320}, helmert: true, pm: 2.33722917, lon: 2.3, lat: 48.8, x: 0, y: 48.8},
		{method: 11, a: 6378137, invF: 298.257223563, lat0: 45, lon0: 10, lon: 10, lat: 45, x: 0, y: 0},
	} {
		f.Add(s.code, s.method, s.a, s.invF, s.h[0], s.h[1], s.h[2], s.h[3], s.h[4], s.h[5], s.h[6], s.helmert,
			s.lat0, s.lon0, s.lat1, s.lat2, s.k0, s.fe, s.fn, s.pm, s.lon, s.lat, s.x, s.y)
	}
	f.Fuzz(func(t *testing.T, code int32, method uint8, a, invF, tx, ty, tz, rx, ry, rz, s float64, helmert bool,
		lat0, lon0, lat1, lat2, k0, fe, fn, pm, lon, lat, x, y float64) {
		d := Datum{Ellipsoid: Ellipsoid{A: a, InvF: invF}}
		if helmert {
			h := HelmertFromCoordinateFrame(tx, ty, tz, rx, ry, rz, s)
			d.ToWGS84 = &h
		}
		var p Projection
		switch method % 13 {
		case 0:
			p = NewTransverseMercator(d, lat0, lon0, k0, fe, fn)
		case 1:
			p = NewMercator(d, lon0, k0, fe, fn)
		case 2:
			p = NewLambertConformalConic2SP(d, lat0, lon0, lat1, lat2, fe, fn)
		case 3:
			p = NewLambertAzimuthalEqualArea(d, lat0, lon0, fe, fn)
		case 4:
			p = NewAlbersEqualArea(d, lat0, lon0, lat1, lat2, fe, fn)
		case 5:
			p = NewPolarStereographic(d, lat0, lon0, k0, fe, fn, lat0 >= 0)
		case 6:
			p = NewObliqueStereographic(d, lat0, lon0, k0, fe, fn)
		case 7:
			p = NewSwissObliqueMercator(d, lat0, lon0, k0, fe, fn)
		case 8:
			p = NewEquirectangular(d, lat0, lon0, fe, fn)
		case 9:
			p = NewMercator2SP(d, lat1, lon0, fe, fn)
		case 10:
			p = NewGeographic(d)
		case 11:
			p = NewLambertConformalConic1SP(d, lat0, lon0, k0, fe, fn)
		case 12:
			p = NewUTM(d, int(code), helmert)
		}
		if method%13 != 12 && code != 0 {
			var err error
			p, err = FromEPSG(int(code))
			if err != nil {
				if !errors.Is(err, ErrUnsupported) {
					t.Fatalf("FromEPSG(%d): %v, want ErrUnsupported", code, err)
				}
				return
			}
		}
		p = WithPrimeMeridian(p, pm)
		_ = p.String()
		p.IsGeographic()
		checkConversion(t, p, "FromWGS84", lon, lat, p.FromWGS84)
		checkConversion(t, p, "ToWGS84", x, y, p.ToWGS84)
		if u, v, err := p.FromWGS84(lon, lat); err == nil {
			checkConversion(t, p, "ToWGS84", u, v, p.ToWGS84)
		}
	})
}

// checkConversion calls conv and checks its result.
func checkConversion(t *testing.T, p Projection, name string, u, v float64, conv func(u, v float64) (float64, float64, error)) {
	t.Helper()
	x, y, err := conv(u, v)
	if err != nil {
		if !errors.Is(err, ErrOutOfDomain) && !errors.Is(err, ErrInvalidParameter) {
			t.Fatalf("%s(%v, %v) of %v: %v, want ErrOutOfDomain or ErrInvalidParameter", name, u, v, p, err)
		}
		return
	}
	if math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) {
		t.Fatalf("%s(%v, %v) of %v = (%v, %v) without error", name, u, v, p, x, y)
	}
}
