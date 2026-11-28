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
