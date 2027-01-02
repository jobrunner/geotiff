package geotiff

import (
	"errors"
	"math"
	"testing"

	"github.com/jobrunner/geotiff/crs"
)

const parisDeg = 2.33722917 // EPSG:8903 Paris prime meridian, 2.5969213 grad

// keysOf builds a GeoKeyDirectory from SHORT and DOUBLE values.
func keysOf(shorts map[uint16]int, doubles map[uint16]float64) *GeoKeys {
	k := &GeoKeys{Version: 1, Revision: 1, keys: map[uint16]GeoKey{}}
	for id, v := range shorts {
		k.keys[id] = GeoKey{ID: id, Short: []uint16{uint16(v)}}
	}
	for id, v := range doubles {
		k.keys[id] = GeoKey{ID: id, Doubles: []float64{v}}
	}
	return k
}

// TestPrimeMeridianParis checks a user-defined geographic CRS on the Paris
// meridian without datum shift: native longitudes count from Paris.
func TestPrimeMeridianParis(t *testing.T) {
	ds := openTest(t, "ntf_paris_geographic_deg.tif")
	x, y, err := ds.FromLonLat(parisDeg, 0)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(x) > 1e-9 || math.Abs(y) > 1e-9 {
		t.Fatalf("FromLonLat(Paris, 0) = (%.9f, %.9f), want (0, 0)", x, y)
	}
	x, y, err = ds.FromLonLat(parisDeg+1, 45)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(x-1) > 1e-9 || math.Abs(y-45) > 1e-9 {
		t.Fatalf("FromLonLat = (%.9f, %.9f), want (1, 45)", x, y)
	}
	lon, lat, err := ds.ToLonLat(x, y)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(lon-(parisDeg+1)) > 1e-9 || math.Abs(lat-45) > 1e-9 {
		t.Fatalf("ToLonLat round trip (%.9f, %.9f), want (%.9f, 45)", lon, lat, parisDeg+1)
	}
}

// TestPrimeMeridianGrad checks EPSG:4807 NTF (Paris): native coordinates in
// grads from the Paris meridian, NTF datum shift. Reference:
//
//	echo "7.5 5.5" | gdaltransform -t_srs EPSG:4326 -output_xy \
//	  testdata/gdal/ntf_paris_geographic_grad.tif
//
// (GDAL 3.13.2, PROJ 9.8.1, EPSG:8094 = Paris rotation + EPSG:1193 Helmert),
// the centre of pixel (7, 5) at (0.15, 54.39) grad.
func TestPrimeMeridianGrad(t *testing.T) {
	const nx, ny, lon, lat = 0.15, 54.39, 2.4715096900078, 48.9509309467174
	// About 1 mm, as in TestProjectionProbe. Measured residual: 3.3e-9
	// degrees in longitude (0.25 mm), below 1e-12 in latitude.
	const tol = 1e-8
	ds := openTest(t, "ntf_paris_geographic_grad.tif")
	gotLon, gotLat, err := ds.ToLonLat(nx, ny)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(gotLon-lon) > tol || math.Abs(gotLat-lat) > tol {
		t.Fatalf("ToLonLat = (%.12f, %.12f), gdaltransform (%v, %v)", gotLon, gotLat, lon, lat)
	}
	x, y, err := ds.FromLonLat(lon, lat)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(x-nx) > tol/0.9 || math.Abs(y-ny) > tol/0.9 {
		t.Fatalf("FromLonLat = (%.12f, %.12f), want (%v, %v) grad", x, y, nx, ny)
	}
}

// TestAngularUnitFromCRSCode checks a geographic GeoKey set with only
// GeodeticCRSGeoKey=4807: the unit (grad), prime meridian (Paris) and
// datum (NTF) all follow from the EPSG code.
func TestAngularUnitFromCRSCode(t *testing.T) {
	p, err := projectionFromKeys(keysOf(map[uint16]int{
		GTModelTypeGeoKey: ModelTypeGeographic,
		GeodeticCRSGeoKey: 4807,
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	want := crs.WithPrimeMeridian(crs.NewGeographic(crs.DatumNTF), parisDeg)
	wlon, wlat, err := want.ToWGS84(0.9, 45) // degrees from Paris
	if err != nil {
		t.Fatal(err)
	}
	lon, lat, err := p.ToWGS84(1, 50) // grads from Paris
	if err != nil || math.Abs(lon-wlon) > 1e-12 || math.Abs(lat-wlat) > 1e-12 {
		t.Fatalf("ToWGS84(1, 50 grad) = (%v, %v, %v), want (%v, %v)", lon, lat, err, wlon, wlat)
	}
	// The inverse Helmert is approximate (about 5e-9 grad here).
	x, y, err := p.FromWGS84(wlon, wlat)
	if err != nil || math.Abs(x-1) > 1e-7 || math.Abs(y-50) > 1e-7 {
		t.Fatalf("FromWGS84 = (%v, %v, %v), want (1, 50) grad", x, y, err)
	}
}

// TestPrimeMeridianProjected checks a user-defined Lambert Conformal Conic
// on NTF (Paris): the EPSG:27572 parameters (central meridian 0 relative to
// Paris, latitude of origin 52 grad) without the EPSG code. Reference:
//
//	echo "7.5 5.5" | gdaltransform -t_srs EPSG:4326 -output_xy \
//	  testdata/gdal/ntf_lambert2_userdefined.tif
//
// (GDAL 3.13.2, PROJ 9.8.1), the centre of pixel (7, 5) at (600225, 2429835).
func TestPrimeMeridianProjected(t *testing.T) {
	const lon, lat, wantX, wantY = 2.33957055262088, 48.8668384852873, 600225.0, 2429835.0
	ds := openTest(t, "ntf_lambert2_userdefined.tif")
	x, y, err := ds.FromLonLat(lon, lat)
	if err != nil {
		t.Fatal(err)
	}
	if d := math.Hypot(x-wantX, y-wantY); d > 1e-3 {
		t.Fatalf("FromLonLat = (%.4f, %.4f), gdaltransform (%v, %v), %.3g m apart", x, y, wantX, wantY, d)
	}
	gotLon, gotLat, err := ds.ToLonLat(wantX, wantY)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(gotLon-lon) > 1e-8 || math.Abs(gotLat-lat) > 1e-8 {
		t.Fatalf("ToLonLat = (%.10f, %.10f), gdaltransform (%v, %v)", gotLon, gotLat, lon, lat)
	}
}

// TestAngularUnitUnknown checks that an unknown angular unit without
// GeogAngularUnitSizeGeoKey is reported instead of read as degrees.
func TestAngularUnitUnknown(t *testing.T) {
	k := keysOf(map[uint16]int{
		GTModelTypeGeoKey:      ModelTypeGeographic,
		GeodeticCRSGeoKey:      UserDefined,
		GeogAngularUnitsGeoKey: 9999,
	}, nil)
	if _, err := projectionFromKeys(k); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("projectionFromKeys error %v, want ErrUnsupported", err)
	}
}

func TestAngularUnitDegrees(t *testing.T) {
	for _, c := range []struct {
		name   string
		shorts map[uint16]int
		size   float64 // GeogAngularUnitSizeGeoKey, 0 = absent
		want   float64
		err    bool
	}{
		{"absent", nil, 0, 1, false},
		{"degree", map[uint16]int{GeogAngularUnitsGeoKey: 9102}, 0, 1, false},
		{"grad", map[uint16]int{GeogAngularUnitsGeoKey: 9105}, 0, 0.9, false},
		{"gon", map[uint16]int{GeogAngularUnitsGeoKey: 9106}, 0, 0.9, false},
		{"radian", map[uint16]int{GeogAngularUnitsGeoKey: 9101}, 0, 180 / math.Pi, false},
		{"arc-second", map[uint16]int{GeogAngularUnitsGeoKey: 9104}, 0, 1.0 / 3600, false},
		{"user-defined size", map[uint16]int{GeogAngularUnitsGeoKey: UserDefined}, math.Pi / 200, 0.9, false},
		{"size only", nil, math.Pi / 180, 1, false},
		{"unknown", map[uint16]int{GeogAngularUnitsGeoKey: 9999}, 0, 0, true},
		{"user-defined without size", map[uint16]int{GeogAngularUnitsGeoKey: UserDefined}, 0, 0, true},
		{"packed DMS", map[uint16]int{GeogAngularUnitsGeoKey: 9110}, 0, 0, true},
		{"from EPSG:4807", map[uint16]int{GeodeticCRSGeoKey: 4807}, 0, 0.9, false},
		{"from EPSG:4901", map[uint16]int{GeodeticCRSGeoKey: 4901}, 0, 0.9, false},
		{"EPSG:4275 is in degrees", map[uint16]int{GeodeticCRSGeoKey: 4275}, 0, 1, false},
		{"unit key wins over EPSG:4807", map[uint16]int{GeodeticCRSGeoKey: 4807, GeogAngularUnitsGeoKey: 9102}, 0, 1, false},
		{"size wins over EPSG:4807", map[uint16]int{GeodeticCRSGeoKey: 4807}, math.Pi / 180, 1, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var d map[uint16]float64
			if c.size != 0 {
				d = map[uint16]float64{GeogAngularUnitSizeGeoKey: c.size}
			}
			got, err := angularUnitDegrees(keysOf(c.shorts, d))
			if c.err {
				if !errors.Is(err, ErrUnsupported) {
					t.Fatalf("error %v, want ErrUnsupported", err)
				}
				return
			}
			if err != nil || math.Abs(got-c.want) > 1e-15 {
				t.Fatalf("got %v, %v, want %v", got, err, c.want)
			}
		})
	}
}

func TestPrimeMeridianDegrees(t *testing.T) {
	for _, c := range []struct {
		name    string
		shorts  map[uint16]int
		doubles map[uint16]float64
		unit    float64 // degrees per angular unit: 1 or 0.9 (grad)
		want    float64
		err     error
	}{
		{"absent", nil, nil, 1, 0, nil},
		{"Greenwich", map[uint16]int{PrimeMeridianGeoKey: 8901}, nil, 1, 0, nil},
		{"Paris", map[uint16]int{PrimeMeridianGeoKey: 8903}, nil, 0.9, parisDeg, nil},
		{"Ferro", map[uint16]int{PrimeMeridianGeoKey: 8909}, nil, 1, -(17 + 40.0/60), nil},
		{"longitude in degrees", map[uint16]int{PrimeMeridianGeoKey: UserDefined},
			map[uint16]float64{PrimeMeridianLongitudeGeoKey: parisDeg}, 1, parisDeg, nil},
		{"longitude in grads", nil, map[uint16]float64{PrimeMeridianLongitudeGeoKey: 2.5969213}, 0.9, parisDeg, nil},
		{"code wins over longitude", map[uint16]int{PrimeMeridianGeoKey: 8901},
			map[uint16]float64{PrimeMeridianLongitudeGeoKey: 5}, 1, 0, nil},
		{"from EPSG:4807", map[uint16]int{GeodeticCRSGeoKey: 4807}, nil, 0.9, parisDeg, nil},
		{"from EPSG:4801", map[uint16]int{GeodeticCRSGeoKey: 4801}, nil, 1, 7 + 26.0/60 + 22.5/3600, nil},
		{"EPSG:4326", map[uint16]int{GeodeticCRSGeoKey: 4326}, nil, 1, 0, nil},
		{"longitude not finite", nil, map[uint16]float64{PrimeMeridianLongitudeGeoKey: math.Inf(1)}, 1, 0, ErrFormat},
		{"longitude with unknown unit", map[uint16]int{GeogAngularUnitsGeoKey: 9999},
			map[uint16]float64{PrimeMeridianLongitudeGeoKey: 1}, 1, 0, ErrUnsupported},
		{"unknown code", map[uint16]int{PrimeMeridianGeoKey: 8999}, nil, 1, 0, ErrUnsupported},
		{"user-defined without longitude", map[uint16]int{PrimeMeridianGeoKey: UserDefined}, nil, 1, 0, ErrUnsupported},
	} {
		t.Run(c.name, func(t *testing.T) {
			shorts := map[uint16]int{}
			for id, v := range c.shorts {
				shorts[id] = v
			}
			if c.unit == 0.9 {
				shorts[GeogAngularUnitsGeoKey] = 9105
			}
			got, err := primeMeridianDegrees(keysOf(shorts, c.doubles))
			if c.err != nil {
				if !errors.Is(err, c.err) {
					t.Fatalf("error %v, want %v", err, c.err)
				}
				return
			}
			if err != nil || math.Abs(got-c.want) > 1e-12 {
				t.Fatalf("got %v, %v, want %v", got, err, c.want)
			}
		})
	}
}

// TestScaledResult checks that scaling to a tiny native unit that makes a
// coordinate overflow fails with crs.ErrOutOfDomain, also when only one of
// the two coordinates overflows.
func TestScaledResult(t *testing.T) {
	for _, c := range []struct {
		x, y float64
		ok   bool
	}{
		{1, 2, true},
		{math.Inf(1), 2, false},
		{1, math.NaN(), false},
		{math.Inf(-1), math.NaN(), false},
	} {
		if _, _, err := scaledResult(c.x, c.y); (err == nil) != c.ok || (err != nil && !errors.Is(err, crs.ErrOutOfDomain)) {
			t.Errorf("scaledResult(%v, %v) error %v", c.x, c.y, err)
		}
	}
	tiny := 1e-310
	merc := crs.NewMercator(crs.DatumWGS84, 0, 1, 0, 0)
	if _, _, err := (unitScaled{merc, tiny}).FromWGS84(10, 50); !errors.Is(err, crs.ErrOutOfDomain) {
		t.Errorf("unitScaled with unit %v: error %v, want crs.ErrOutOfDomain", tiny, err)
	}
	// Only y overflows: x is 0 on the central meridian.
	if _, _, err := (unitScaled{merc, tiny}).FromWGS84(0, 50); !errors.Is(err, crs.ErrOutOfDomain) {
		t.Errorf("unitScaled with unit %v at x = 0: error %v, want crs.ErrOutOfDomain", tiny, err)
	}
	if _, _, err := (angleScaled{crs.NewGeographic(crs.DatumWGS84), tiny}).FromWGS84(0, 50); !errors.Is(err, crs.ErrOutOfDomain) {
		t.Errorf("angleScaled with unit %v: error %v, want crs.ErrOutOfDomain", tiny, err)
	}
	if x, y, err := (unitScaled{merc, 0.3048}).FromWGS84(10, 50); err != nil || !(x > 0 && y > 0) {
		t.Errorf("unitScaled with international foot: (%v, %v, %v)", x, y, err)
	}
}
