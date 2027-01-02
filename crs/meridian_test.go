package crs

import (
	"errors"
	"math"
	"strings"
	"testing"
)

const parisDeg = 2.33722917 // EPSG:8903, 2.5969213 grad

var datumNTF = DatumNTF

// TestDatumNTF compares the NTF datum with PROJ 9.8:
//
//	echo "2.35 48.85" | cs2cs -f %.12f +proj=longlat +datum=WGS84 \
//	  +to +proj=longlat +ellps=clrk80ign +towgs84=-168,-60,320,0,0,0,0
func TestDatumNTF(t *testing.T) {
	for _, code := range []int{6275, 6807} {
		d, ok := DatumByEPSG(code)
		if !ok || d.Ellipsoid != Clarke1880IGN || d.ToWGS84 == nil || *d.ToWGS84 != (Helmert{Tx: -168, Ty: -60, Tz: 320}) {
			t.Fatalf("DatumByEPSG(%d) = %+v, %v", code, d, ok)
		}
	}
	g := NewGeographic(DatumNTF)
	for _, c := range [][4]float64{
		{2.35, 48.85, 2.350722957397, 48.850069235991},
		{-1.5, 43.5, -1.499204036852, 43.500020962945},
	} {
		x, y, err := g.FromWGS84(c[0], c[1])
		if err != nil || math.Abs(x-c[2]) > 1e-8 || math.Abs(y-c[3]) > 1e-8 {
			t.Fatalf("FromWGS84(%v, %v) = (%.12f, %.12f, %v), PROJ (%v, %v)", c[0], c[1], x, y, err, c[2], c[3])
		}
	}
}

func TestWithPrimeMeridianGeographic(t *testing.T) {
	g := NewGeographic(DatumWGS84)
	if WithPrimeMeridian(g, 0) != g {
		t.Fatal("prime meridian 0 must return the projection unchanged")
	}
	p := WithPrimeMeridian(g, parisDeg)
	if !p.IsGeographic() {
		t.Fatal("not geographic")
	}
	if !strings.Contains(p.String(), "prime meridian 2.33722917") {
		t.Errorf("String() = %q, want the prime meridian", p.String())
	}
	x, y, err := p.FromWGS84(parisDeg, 0)
	if err != nil || math.Abs(x) > 1e-12 || y != 0 {
		t.Fatalf("FromWGS84(Paris, 0) = (%v, %v, %v), want (0, 0)", x, y, err)
	}
	lon, lat, err := p.ToWGS84(-1, 45)
	if err != nil || math.Abs(lon-(parisDeg-1)) > 1e-12 || lat != 45 {
		t.Fatalf("ToWGS84(-1, 45) = (%v, %v, %v), want (%v, 45)", lon, lat, err, parisDeg-1)
	}
	// The original is not modified.
	if x, _, _ := g.FromWGS84(parisDeg, 0); x != parisDeg {
		t.Fatalf("original projection changed: x = %v", x)
	}
}

// TestWithPrimeMeridianGeographicShift checks that the datum shift works on
// Greenwich longitudes and the meridian is applied afterwards.
func TestWithPrimeMeridianGeographicShift(t *testing.T) {
	g := NewGeographic(datumNTF)
	p := WithPrimeMeridian(g, parisDeg)
	for _, pt := range [][2]float64{{2.5, 48.9}, {-4, 43}, {9, 51}} {
		gx, gy, err := g.FromWGS84(pt[0], pt[1])
		if err != nil {
			t.Fatal(err)
		}
		x, y, err := p.FromWGS84(pt[0], pt[1])
		if err != nil || math.Abs(x-(gx-parisDeg)) > 1e-12 || y != gy {
			t.Fatalf("FromWGS84(%v) = (%v, %v, %v), want (%v, %v)", pt, x, y, err, gx-parisDeg, gy)
		}
		// The inverse matches the unshifted CRS (the Helmert inverse is
		// itself approximate).
		wlon, wlat, _ := g.ToWGS84(gx, gy)
		lon, lat, err := p.ToWGS84(x, y)
		if err != nil || math.Abs(lon-wlon) > 1e-12 || math.Abs(lat-wlat) > 1e-12 {
			t.Fatalf("ToWGS84(%v, %v) = (%v, %v, %v), want (%v, %v)", x, y, lon, lat, err, wlon, wlat)
		}
	}
}

// TestWithPrimeMeridianProjected compares NTF (Paris) / Lambert zone II
// (EPSG:27572 built from its parameters, central meridian 0 relative to
// Paris) with PROJ. Reference produced with PROJ 9.8:
//
//	echo "600225 2429835" | cs2cs -f %.12f +proj=lcc +lat_1=46.8 +lat_0=46.8 \
//	  +lon_0=0 +k_0=0.99987742 +x_0=600000 +y_0=2200000 +ellps=clrk80ign \
//	  +pm=paris +towgs84=-168,-60,320,0,0,0,0 +units=m \
//	  +to +proj=longlat +datum=WGS84
func TestWithPrimeMeridianProjected(t *testing.T) {
	const lon, lat, wantX, wantY = 2.339570552621, 48.866838485287, 600225.0, 2429835.0
	base := NewLambertConformalConic1SP(datumNTF, 46.8, 0, 0.99987742, 600000, 2200000)
	p := WithPrimeMeridian(base, parisDeg)
	if p.IsGeographic() || !strings.Contains(p.String(), "prime meridian") {
		t.Fatalf("unexpected projection %q", p.String())
	}
	x, y, err := p.FromWGS84(lon, lat)
	if err != nil || math.Hypot(x-wantX, y-wantY) > 1e-3 {
		t.Fatalf("FromWGS84 = (%.4f, %.4f, %v), PROJ (%v, %v)", x, y, err, wantX, wantY)
	}
	gotLon, gotLat, err := p.ToWGS84(wantX, wantY)
	if err != nil || math.Abs(gotLon-lon) > 1e-8 || math.Abs(gotLat-lat) > 1e-8 {
		t.Fatalf("ToWGS84 = (%.10f, %.10f, %v), PROJ (%v, %v)", gotLon, gotLat, err, lon, lat)
	}
	// Same as building the projection on the Greenwich central meridian.
	direct := NewLambertConformalConic1SP(datumNTF, 46.8, parisDeg, 0.99987742, 600000, 2200000)
	dx, dy, _ := direct.FromWGS84(lon, lat)
	if x != dx || y != dy {
		t.Fatalf("(%v, %v) differs from lon0 = Paris (%v, %v)", x, y, dx, dy)
	}
	// The original is not modified.
	if bx, _, _ := base.FromWGS84(lon, lat); bx == x {
		t.Fatal("original projection changed")
	}
}

func TestWithPrimeMeridianInvalid(t *testing.T) {
	p := WithPrimeMeridian(NewGeographic(DatumWGS84), math.NaN())
	if _, _, err := p.FromWGS84(1, 2); !errors.Is(err, ErrInvalidParameter) {
		t.Fatalf("FromWGS84 error %v, want ErrInvalidParameter", err)
	}
	if _, _, err := p.ToWGS84(1, 2); !errors.Is(err, ErrInvalidParameter) {
		t.Fatalf("ToWGS84 error %v, want ErrInvalidParameter", err)
	}
}

// foreign is a Projection not created by this package: identity on WGS 84.
type foreign struct{ geographic bool }

func (f foreign) FromWGS84(lon, lat float64) (float64, float64, error) { return lon, lat, nil }
func (f foreign) ToWGS84(x, y float64) (float64, float64, error)       { return x, y, nil }
func (f foreign) IsGeographic() bool                                   { return f.geographic }
func (f foreign) String() string                                       { return "foreign" }

func TestWithPrimeMeridianForeign(t *testing.T) {
	for _, geo := range []bool{true, false} {
		p := WithPrimeMeridian(foreign{geo}, parisDeg)
		if p.IsGeographic() != geo || !strings.HasPrefix(p.String(), "foreign, prime meridian") {
			t.Fatalf("unexpected projection %q", p.String())
		}
		x, y, err := p.FromWGS84(3, 45)
		if err != nil || math.Abs(x-(3-parisDeg)) > 1e-12 || y != 45 {
			t.Fatalf("geographic=%v FromWGS84 = (%v, %v, %v)", geo, x, y, err)
		}
		lon, lat, err := p.ToWGS84(x, y)
		if err != nil || math.Abs(lon-3) > 1e-12 || lat != 45 {
			t.Fatalf("geographic=%v ToWGS84 = (%v, %v, %v)", geo, lon, lat, err)
		}
	}
}

// TestWithPrimeMeridianOutOfRange checks that a prime meridian more than
// 360 degrees from Greenwich, given at once or added up, makes every
// conversion fail with ErrInvalidParameter.
func TestWithPrimeMeridianOutOfRange(t *testing.T) {
	tm := func() Projection { return NewTransverseMercator(DatumWGS84, 0, 9, 0.9996, 500000, 0) }
	cases := []struct {
		name  string
		p     Projection
		valid bool
	}{
		{"geographic 360", WithPrimeMeridian(NewGeographic(DatumWGS84), 360), true},
		{"geographic -360", WithPrimeMeridian(NewGeographic(DatumWGS84), -360), true},
		{"geographic 360.5", WithPrimeMeridian(NewGeographic(DatumWGS84), 360.5), false},
		{"geographic -1.7e308", WithPrimeMeridian(NewGeographic(DatumWGS84), -1.7e308), false},
		{"geographic 200 + 200", WithPrimeMeridian(WithPrimeMeridian(NewGeographic(DatumWGS84), 200), 200), false},
		{"geographic 200 - 200", WithPrimeMeridian(WithPrimeMeridian(NewGeographic(DatumWGS84), 200), -200), true},
		{"projected 361", WithPrimeMeridian(tm(), 361), false},
		{"projected 360", WithPrimeMeridian(tm(), 360), true},
		{"foreign -361", WithPrimeMeridian(foreign{true}, -361), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, _, errFrom := c.p.FromWGS84(9, 10)
			_, _, errTo := c.p.ToWGS84(1, 2)
			for _, err := range []error{errFrom, errTo} {
				if c.valid && errors.Is(err, ErrInvalidParameter) {
					t.Fatalf("error %v for a valid prime meridian", err)
				}
				if !c.valid && !errors.Is(err, ErrInvalidParameter) {
					t.Fatalf("error %v, want ErrInvalidParameter", err)
				}
			}
		})
	}
}

// fixed is a foreign Projection that returns the same coordinates for
// every input.
type fixed struct {
	geographic bool
	u, v       float64
}

func (f fixed) FromWGS84(float64, float64) (float64, float64, error) { return f.u, f.v, nil }
func (f fixed) ToWGS84(float64, float64) (float64, float64, error)   { return f.u, f.v, nil }
func (f fixed) IsGeographic() bool                                   { return f.geographic }
func (f fixed) String() string                                       { return "fixed" }

// TestNonFiniteResult checks that a conversion whose result has a
// coordinate that is not finite fails with ErrOutOfDomain, also when only
// one of the two is not finite.
func TestNonFiniteResult(t *testing.T) {
	for _, c := range []struct {
		u, v float64
		ok   bool
	}{
		{1, 2, true},
		{math.Inf(1), 2, false},
		{1, math.NaN(), false},
		{math.NaN(), math.Inf(-1), false},
	} {
		if _, _, err := finiteResult(c.u, c.v); (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrOutOfDomain)) {
			t.Errorf("finiteResult(%v, %v) error %v", c.u, c.v, err)
		}
		// The foreign projection reports no error of its own: the prime
		// meridian wrapper has to catch the result.
		for _, geo := range []bool{true, false} {
			p := WithPrimeMeridian(fixed{geo, c.u, c.v}, parisDeg)
			conv := p.ToWGS84
			if geo {
				conv = p.FromWGS84
			}
			if _, _, err := conv(3, 45); (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrOutOfDomain)) {
				t.Errorf("geographic=%v (%v, %v): error %v", geo, c.u, c.v, err)
			}
		}
	}
	// A datum shift on a nearly degenerate ellipsoid gives NaN.
	d := Datum{Ellipsoid: NewEllipsoidAB(8.372028163011765e+09, 16.188235294117646), ToWGS84: &Helmert{Tx: -168, Ty: -60, Tz: 320}}
	if _, _, err := NewGeographic(d).ToWGS84(7.66, 89.99999999994); !errors.Is(err, ErrOutOfDomain) {
		t.Errorf("degenerate ellipsoid: error %v, want ErrOutOfDomain", err)
	}
}

// TestGeographicShiftRoundTrip checks that ToWGS84 of a geographic CRS with
// a datum shift inverts FromWGS84 up to the approximation of the Helmert
// inverse, with and without a prime meridian.
func TestGeographicShiftRoundTrip(t *testing.T) {
	for _, pm := range []float64{0, parisDeg} {
		p := WithPrimeMeridian(NewGeographic(datumNTF), pm)
		for _, pt := range [][2]float64{{2.5, 48.9}, {-4, 43}, {9, 51}} {
			x, y, err := p.FromWGS84(pt[0], pt[1])
			if err != nil {
				t.Fatal(err)
			}
			lon, lat, err := p.ToWGS84(x, y)
			if err != nil || math.Abs(lon-pt[0]) > 1e-6 || math.Abs(lat-pt[1]) > 1e-6 {
				t.Fatalf("pm %v: ToWGS84(FromWGS84(%v)) = (%v, %v, %v)", pm, pt, lon, lat, err)
			}
		}
	}
}
