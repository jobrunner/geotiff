package geotiff

import (
	"errors"
	"math"
	"testing"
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

// TestPrimeMeridianParis checks geographic NTF (Paris) files: native
// longitudes count from the Paris meridian, in degrees or in grads.
func TestPrimeMeridianParis(t *testing.T) {
	for _, c := range []struct {
		file string
		unit float64 // degrees per native unit
	}{
		{"ntf_paris_geographic_deg.tif", 1},    // user-defined, PrimeMeridianLongitudeGeoKey
		{"ntf_paris_geographic_grad.tif", 0.9}, // EPSG:4807, angular unit grad
	} {
		t.Run(c.file, func(t *testing.T) {
			ds := openTest(t, c.file)
			x, y, err := ds.FromLonLat(parisDeg, 0)
			if err != nil {
				t.Fatal(err)
			}
			if math.Abs(x) > 1e-9 || math.Abs(y) > 1e-9 {
				t.Fatalf("FromLonLat(Paris, 0) = (%.9f, %.9f), want (0, 0)", x, y)
			}
			// One native unit east of Paris at 45 degrees north.
			x, y, err = ds.FromLonLat(parisDeg+c.unit, 45)
			if err != nil {
				t.Fatal(err)
			}
			if math.Abs(x-1) > 1e-9 || math.Abs(y-45/c.unit) > 1e-9 {
				t.Fatalf("FromLonLat = (%.9f, %.9f), want (1, %.9f)", x, y, 45/c.unit)
			}
			lon, lat, err := ds.ToLonLat(x, y)
			if err != nil {
				t.Fatal(err)
			}
			if math.Abs(lon-(parisDeg+c.unit)) > 1e-9 || math.Abs(lat-45) > 1e-9 {
				t.Fatalf("ToLonLat round trip (%.9f, %.9f), want (%.9f, 45)", lon, lat, parisDeg+c.unit)
			}
		})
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
