package crs

import (
	"encoding/csv"
	"errors"
	"math"
	"os"
	"strconv"
	"testing"
)

type refPoint struct {
	code       int
	lon, lat   float64 // WGS 84 input
	x, y       float64 // PROJ forward
	ilon, ilat float64 // PROJ inverse of x, y
}

func loadReference(t *testing.T) []refPoint {
	t.Helper()
	f, err := os.Open("testdata/reference.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	pts := make([]refPoint, 0, len(rows))
	for _, r := range rows[1:] {
		var v [7]float64
		for i := range v {
			v[i], err = strconv.ParseFloat(r[i], 64)
			if err != nil {
				t.Fatalf("bad row %v: %v", r, err)
			}
		}
		pts = append(pts, refPoint{int(v[0]), v[1], v[2], v[3], v[4], v[5], v[6]})
	}
	return pts
}

// metresPerDegree is used to express geographic differences in metres.
const metresPerDegree = 111320.0

// TestReferencePROJ compares forward results with PROJ 9.8 (see
// testdata/gen.sh) and checks the inverse round trip. A projected result
// may deviate by the tolerance "crs projected_m" of differentialFile, a
// geographic one, and every inverse result, by "crs geographic_deg"; a
// longitude difference counts with the cosine of the latitude.
func TestReferencePROJ(t *testing.T) {
	pts := loadReference(t)
	projM := differentialTolerance(t, "crs", "projected_m")
	geoDeg := differentialTolerance(t, "crs", "geographic_deg")
	seen := map[int]bool{}
	maxErr := map[int]float64{}
	maxInvErr := map[int]float64{}
	for _, p := range pts {
		seen[p.code] = true
		pr, err := FromEPSG(p.code)
		if err != nil {
			t.Fatalf("EPSG:%d: %v", p.code, err)
		}
		x, y, err := pr.FromWGS84(p.lon, p.lat)
		if err != nil {
			t.Errorf("EPSG:%d FromWGS84(%v, %v): %v", p.code, p.lon, p.lat, err)
			continue
		}
		var d float64
		tol := projM
		if pr.IsGeographic() {
			d = math.Hypot((x-p.x)*math.Cos(p.lat*deg2rad), y-p.y) * metresPerDegree
			tol = geoDeg * metresPerDegree
		} else {
			d = math.Hypot(x-p.x, y-p.y)
		}
		maxErr[p.code] = math.Max(maxErr[p.code], d)
		if d > tol {
			t.Errorf("EPSG:%d (%v, %v): got (%.4f, %.4f), PROJ (%.4f, %.4f), diff %.2g m",
				p.code, p.lon, p.lat, x, y, p.x, p.y, d)
		}
		// Inverse of PROJ's native coordinates, compared with PROJ's inverse.
		lon, lat, err := pr.ToWGS84(p.x, p.y)
		if err != nil {
			t.Errorf("EPSG:%d ToWGS84(%v, %v): %v", p.code, p.x, p.y, err)
			continue
		}
		dl := math.Hypot(wrapDeg(lon-p.ilon)*math.Cos(p.lat*deg2rad), lat-p.ilat) * metresPerDegree
		maxInvErr[p.code] = math.Max(maxInvErr[p.code], dl)
		if dl > geoDeg*metresPerDegree {
			t.Errorf("EPSG:%d inverse (%v, %v): got (%.10f, %.10f), PROJ (%v, %v), diff %.2g m",
				p.code, p.x, p.y, lon, lat, p.ilon, p.ilat, dl)
		}
	}
	for _, c := range SupportedEPSG() {
		if !seen[c] {
			t.Errorf("EPSG:%d has no reference data", c)
		}
	}
	if testing.Verbose() {
		for _, c := range SupportedEPSG() {
			t.Logf("EPSG:%d max diff vs PROJ: forward %.2g m, inverse %.2g m", c, maxErr[c], maxInvErr[c])
		}
	}
}

func wrapDeg(d float64) float64 { return math.Remainder(d, 360) }

// TestRoundTrip checks FromWGS84 followed by ToWGS84 on a dense grid inside
// each CRS's reference area (taken from the reference points).
func TestRoundTrip(t *testing.T) {
	pts := loadReference(t)
	roundTripDeg := differentialTolerance(t, "crs", "roundtrip_deg")
	type box struct{ w, s, e, n float64 }
	boxes := map[int]*box{}
	for _, p := range pts {
		b := boxes[p.code]
		if b == nil {
			b = &box{p.lon, p.lat, p.lon, p.lat}
			boxes[p.code] = b
		}
		b.w, b.e = math.Min(b.w, p.lon), math.Max(b.e, p.lon)
		b.s, b.n = math.Min(b.s, p.lat), math.Max(b.n, p.lat)
	}
	for code, b := range boxes {
		pr, _ := FromEPSG(code)
		for i := 0; i <= 10; i++ {
			for j := 0; j <= 10; j++ {
				lon := b.w + (b.e-b.w)*float64(i)/10
				lat := b.s + (b.n-b.s)*float64(j)/10
				x, y, err := pr.FromWGS84(lon, lat)
				if err != nil {
					t.Errorf("EPSG:%d FromWGS84(%v, %v): %v", code, lon, lat, err)
					continue
				}
				lon2, lat2, err := pr.ToWGS84(x, y)
				if err != nil {
					t.Errorf("EPSG:%d ToWGS84: %v", code, err)
					continue
				}
				// With a Helmert datum shift the round trip is not exact,
				// exactly as in PROJ: the 2D pipeline discards the
				// ellipsoidal height in both directions (and the rotation
				// inverse uses the transposed small-angle matrix). The
				// resulting error is below 2 cm, the tolerance "crs
				// roundtrip_deg" of differentialFile. Without a shift the
				// round trip is exact up to floating point rounding, which
				// stays below 1e-9 deg; that bound compares the package with
				// itself, not with a reference, and is not a tolerance of
				// differentialFile.
				tol := math.Min(1e-9, roundTripDeg)
				if s := datumOf(pr); s != nil && s.active {
					tol = roundTripDeg
				}
				if math.Abs(wrapDeg(lon2-lon)) > tol || math.Abs(lat2-lat) > tol {
					t.Errorf("EPSG:%d round trip (%v, %v) -> (%v, %v) -> (%.12f, %.12f)",
						code, lon, lat, x, y, lon2, lat2)
				}
			}
		}
	}
}

func datumOf(p Projection) *datumShift {
	switch v := p.(type) {
	case *projected:
		return &v.shift
	case *geographic:
		return &v.shift
	}
	return nil
}

// TestEPSGGuidanceNote7_2 checks the worked examples published in IOGP
// Publication 373-7-2, "Geomatics Guidance Note number 7, part 2:
// Coordinate Conversions and Transformations including Formulas". The
// published results are rounded to the centimetre (or millimetre).
func TestEPSGGuidanceNote7_2(t *testing.T) {
	const usFt = 1200.0 / 3937.0
	wgs := Datum{Ellipsoid: WGS84}
	tests := []struct {
		name     string
		p        Projection
		lon, lat float64
		x, y     float64
		unit     float64 // metres per output unit
		tol      float64 // in output units
	}{
		{
			// GN7-2 §3.5.3.1 Transverse Mercator: OSGB36 / British National Grid.
			name: "TM 9807 British National Grid",
			p:    NewTransverseMercator(Datum{Ellipsoid: Airy1830}, 49, -2, 0.9996012717, 400000, -100000),
			lon:  dms(0, 30, 0), lat: dms(50, 30, 0),
			x: 577274.98, y: 69740.49, unit: 1, tol: 0.015,
		},
		{
			// GN7-2 §3.2.1.2 LCC 2SP: NAD27 / Texas South Central (US survey feet).
			name: "LCC 9802 Texas South Central",
			p: NewLambertConformalConic2SP(Datum{Ellipsoid: Clarke1866},
				dms(27, 50, 0), -99, dms(28, 23, 0), dms(30, 17, 0), 2000000*usFt, 0),
			lon: -96, lat: 28.5,
			x: 2963503.91, y: 254759.80, unit: usFt, tol: 0.015,
		},
		{
			// GN7-2 §3.2.1.1 LCC 1SP: JAD69 / Jamaica National Grid.
			name: "LCC 9801 Jamaica National Grid",
			p:    NewLambertConformalConic1SP(Datum{Ellipsoid: Clarke1866}, 18, -77, 1, 250000, 150000),
			lon:  -dms(76, 56, 37.26), lat: dms(17, 55, 55.80),
			x: 255966.58, y: 142493.51, unit: 1, tol: 0.015,
		},
		{
			// GN7-2 §3.3.4 Lambert Azimuthal Equal Area: ETRS89 / LAEA Europe.
			name: "LAEA 9820 Europe",
			p:    NewLambertAzimuthalEqualArea(Datum{Ellipsoid: GRS80}, 52, 10, 4321000, 3210000),
			lon:  5, lat: 50,
			x: 3962799.45, y: 2999718.85, unit: 1, tol: 0.015,
		},
		{
			// GN7-2 §3.5.2.1 Polar Stereographic variant A: WGS 84 / UPS North.
			name: "Polar stereographic 9810 UPS North",
			p:    NewPolarStereographic(wgs, 90, 0, 0.994, 2000000, 2000000, true),
			lon:  44, lat: 73,
			x: 3320416.75, y: 632668.43, unit: 1, tol: 0.015,
		},
		{
			// GN7-2 §3.5.2.2 Polar Stereographic variant B: WGS 84 /
			// Australian Antarctic Polar Stereographic.
			name: "Polar stereographic 9829 Australian Antarctic",
			p:    NewPolarStereographic(wgs, -71, 70, 1, 6000000, 6000000, false),
			lon:  120, lat: -75,
			x: 7255380.79, y: 7053389.56, unit: 1, tol: 0.015,
		},
		{
			// GN7-2 §3.5.1 Oblique Stereographic: Amersfoort / RD New.
			name: "Oblique stereographic 9809 RD New",
			p: NewObliqueStereographic(Datum{Ellipsoid: Bessel1841},
				dms(52, 9, 22.178), dms(5, 23, 15.5), 0.9999079, 155000, 463000),
			lon: 6, lat: 53,
			x: 196105.283, y: 557057.739, unit: 1, tol: 0.0015,
		},
		{
			// GN7-2 §3.4.1.1 Mercator variant A: Batavia / NEIEZ.
			name: "Mercator 9804 NEIEZ",
			p:    NewMercator(Datum{Ellipsoid: Bessel1841}, 110, 0.997, 3900000, 900000),
			lon:  120, lat: -3,
			x: 5009726.58, y: 569150.82, unit: 1, tol: 0.015,
		},
		{
			// GN7-2 §3.4.1.2 Mercator variant B: Pulkovo 1942 / Caspian Sea Mercator.
			name: "Mercator 9805 Caspian Sea",
			p:    NewMercator2SP(Datum{Ellipsoid: Krassowsky1940}, 42, 51, 0, 0),
			lon:  53, lat: 53,
			x: 165704.29, y: 5171848.07, unit: 1, tol: 0.015,
		},
		{
			// Albers: GN7-2 gives no numeric example; this is the ellipsoidal
			// example of Snyder (1987), "Map Projections - A Working Manual",
			// USGS PP 1395, p. 292 (Clarke 1866, conterminous US parameters).
			name: "Albers 9822 Snyder",
			p:    NewAlbersEqualArea(Datum{Ellipsoid: Clarke1866}, 23, -96, 29.5, 45.5, 0, 0),
			lon:  -75, lat: 35,
			x: 1885472.7, y: 1535925.0, unit: 1, tol: 0.15,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			x, y, err := tc.p.FromWGS84(tc.lon, tc.lat)
			if err != nil {
				t.Fatal(err)
			}
			x, y = x/tc.unit, y/tc.unit
			if math.Abs(x-tc.x) > tc.tol || math.Abs(y-tc.y) > tc.tol {
				t.Errorf("forward: got (%.4f, %.4f), want (%.3f, %.3f)", x, y, tc.x, tc.y)
			}
			lon, lat, err := tc.p.ToWGS84(tc.x*tc.unit, tc.y*tc.unit)
			if err != nil {
				t.Fatal(err)
			}
			// Inverse of the rounded published values: within the
			// published rounding, converted to degrees.
			tolDeg := 1.5 * tc.tol * tc.unit / metresPerDegree
			if math.Abs(lon-tc.lon)*math.Cos(tc.lat*deg2rad) > tolDeg || math.Abs(lat-tc.lat) > tolDeg {
				t.Errorf("inverse: got (%.9f, %.9f), want (%.9f, %.9f)", lon, lat, tc.lon, tc.lat)
			}
		})
	}
}

func TestOutOfDomain(t *testing.T) {
	mustEPSG := func(c int) Projection {
		p, err := FromEPSG(c)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	tests := []struct {
		name     string
		p        Projection
		lon, lat float64
	}{
		{"TM beyond 90 deg from CM", mustEPSG(32632), 9 + 120, 10},
		{"TM at 90 deg on the equator", mustEPSG(32632), 99, 0},
		{"Mercator north pole", mustEPSG(3395), 0, 90},
		{"Web Mercator south pole", mustEPSG(3857), 10, -90},
		{"Polar north, southern hemisphere", mustEPSG(3413), 0, -10},
		{"Polar south, northern hemisphere", mustEPSG(3031), 0, 10},
		{"LCC opposite pole", mustEPSG(3034), 10, -90},
		{"LAEA antipode", mustEPSG(3035), -170, -52},
		{"latitude > 90", mustEPSG(4326), 0, 91},
		{"NaN", mustEPSG(32632), math.NaN(), 0},
		{"Inf", mustEPSG(3035), 0, math.Inf(1)},
	}
	for _, tc := range tests {
		x, y, err := tc.p.FromWGS84(tc.lon, tc.lat)
		if !errors.Is(err, ErrOutOfDomain) {
			t.Errorf("%s: got (%v, %v, %v), want ErrOutOfDomain", tc.name, x, y, err)
		}
	}
	inv := []struct {
		name string
		p    Projection
		x, y float64
	}{
		{"LAEA beyond the antipode circle", mustEPSG(3035), 4321000 + 2e7, 3210000},
		{"NaN", mustEPSG(25832), math.NaN(), 0},
		{"geographic lat > 90", mustEPSG(4326), 0, 95},
	}
	for _, tc := range inv {
		lon, lat, err := tc.p.ToWGS84(tc.x, tc.y)
		if !errors.Is(err, ErrOutOfDomain) {
			t.Errorf("%s: got (%v, %v, %v), want ErrOutOfDomain", tc.name, lon, lat, err)
		}
	}
}

func TestLongitudeWrapping(t *testing.T) {
	p, _ := FromEPSG(32601) // zone 1, CM -177
	x1, y1, err1 := p.FromWGS84(-179, 10)
	x2, y2, err2 := p.FromWGS84(181, 10)
	if err1 != nil || err2 != nil || math.Abs(x1-x2) > 1e-6 || math.Abs(y1-y2) > 1e-6 {
		t.Errorf("lon 181 should equal lon -179: (%v,%v,%v) vs (%v,%v,%v)", x1, y1, err1, x2, y2, err2)
	}
	// Across the antimeridian from zone 60 (CM 177).
	p60, _ := FromEPSG(32660)
	if _, _, err := p60.FromWGS84(-179, 10); err != nil {
		t.Errorf("zone 60 at lon -179: %v", err)
	}
	// Geographic CRSs pass longitudes through unchanged.
	g, _ := FromEPSG(4326)
	if x, _, _ := g.FromWGS84(200, 0); x != 200 {
		t.Errorf("geographic lon 200 changed to %v", x)
	}
	// ... also with a datum shift, keeping the caller's longitude range.
	dh := NewGeographic(DatumDHDN)
	x, _, err := dh.FromWGS84(370, 50)
	if err != nil || math.Abs(x-370) > 0.01 {
		t.Errorf("DHDN geographic lon 370 -> %v (%v)", x, err)
	}
}

func TestUnsupported(t *testing.T) {
	_, err := FromEPSG(9999)
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("got %v, want ErrUnsupported", err)
	}
	if err.Error() != "crs: unsupported CRS: EPSG:9999" {
		t.Errorf("unexpected message %q", err)
	}
}

func TestInvalidParameters(t *testing.T) {
	ps := []Projection{
		NewTransverseMercator(DatumWGS84, 0, 0, 0, 0, 0),
		NewUTM(DatumWGS84, 61, true),
		NewLambertConformalConic2SP(DatumWGS84, 0, 0, 30, -30, 0, 0),
		NewPolarStereographic(DatumWGS84, -70, 0, 1, 0, 0, true),
		NewMercator(Datum{Ellipsoid: Ellipsoid{A: -1}}, 0, 1, 0, 0),
		NewAlbersEqualArea(DatumWGS84, 0, 0, 30, -30, 0, 0),
	}
	for _, p := range ps {
		if _, _, err := p.FromWGS84(0, 0); !errors.Is(err, ErrInvalidParameter) {
			t.Errorf("%s: got %v, want ErrInvalidParameter", p, err)
		}
		if _, _, err := p.ToWGS84(0, 0); !errors.Is(err, ErrInvalidParameter) {
			t.Errorf("%s: inverse got %v, want ErrInvalidParameter", p, err)
		}
	}
}

func TestIsGeographic(t *testing.T) {
	for _, c := range SupportedEPSG() {
		p, err := FromEPSG(c)
		if err != nil {
			t.Fatal(err)
		}
		want := c == 4326 || c == 4258 || c == 4269 || c == 4283
		if p.IsGeographic() != want {
			t.Errorf("EPSG:%d IsGeographic = %v", c, p.IsGeographic())
		}
		if p.String() == "" {
			t.Errorf("EPSG:%d has empty String()", c)
		}
	}
}

// TestHelmertAgainstPROJ checks the datum shift alone: DHDN geographic
// coordinates computed by PROJ ("cs2cs +proj=longlat +datum=WGS84 +to
// +proj=longlat +ellps=bessel +towgs84=598.1,73.7,418.2,0.202,0.045,-2.455,6.7").
func TestHelmertAgainstPROJ(t *testing.T) {
	g := NewGeographic(DatumDHDN)
	lon, lat, err := g.FromWGS84(10, 50)
	if err != nil {
		t.Fatal(err)
	}
	// PROJ 9.8.1: 10.0011862650 50.0011428654 (computed with -f %.10f).
	if math.Abs(lon-10.0011862650) > 1e-9 || math.Abs(lat-50.0011428654) > 1e-9 {
		t.Errorf("got (%.10f, %.10f)", lon, lat)
	}
}

func TestPolarSouthVariantA(t *testing.T) {
	// UPS South (EPSG:5042-like parameters), round trip only.
	p := NewPolarStereographic(DatumWGS84, -90, 0, 0.994, 2000000, 2000000, false)
	x, y, err := p.FromWGS84(44, -73)
	if err != nil {
		t.Fatal(err)
	}
	lon, lat, err := p.ToWGS84(x, y)
	if err != nil || math.Abs(lon-44) > 1e-9 || math.Abs(lat+73) > 1e-9 {
		t.Errorf("round trip (%v, %v) %v", lon, lat, err)
	}
	// Pole maps to the false origin and back.
	x, y, _ = p.FromWGS84(0, -90)
	if math.Abs(x-2000000) > 1e-6 || math.Abs(y-2000000) > 1e-6 {
		t.Errorf("pole -> (%v, %v)", x, y)
	}
	if _, lat, _ := p.ToWGS84(2000000, 2000000); lat != -90 {
		t.Errorf("origin -> lat %v", lat)
	}
}

func TestLAEAPolar(t *testing.T) {
	// North polar LAEA (e.g. EPSG:3574-like), compared with PROJ:
	// echo "30 70" | cs2cs +proj=longlat +datum=WGS84 +to +proj=laea +lat_0=90 +lon_0=-40 +datum=WGS84
	p := NewLambertAzimuthalEqualArea(DatumWGS84, 90, -40, 0, 0)
	x, y, err := p.FromWGS84(30, 70)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(x-2087687.7388) > 1e-3 || math.Abs(y+759856.1954) > 1e-3 {
		t.Errorf("got (%.4f, %.4f)", x, y)
	}
	lon, lat, _ := p.ToWGS84(x, y)
	if math.Abs(lon-30) > 1e-9 || math.Abs(lat-70) > 1e-9 {
		t.Errorf("round trip (%v, %v)", lon, lat)
	}
}

func BenchmarkFromWGS84UTM(b *testing.B) {
	p, _ := FromEPSG(32632)
	b.ReportAllocs()
	for b.Loop() {
		_, _, _ = p.FromWGS84(9.5, 48.7)
	}
}

func BenchmarkFromWGS84LAEA(b *testing.B) {
	p, _ := FromEPSG(3035)
	b.ReportAllocs()
	for b.Loop() {
		_, _, _ = p.FromWGS84(9.5, 48.7)
	}
}

func BenchmarkFromWGS84GaussKruger(b *testing.B) {
	p, _ := FromEPSG(31467)
	b.ReportAllocs()
	for b.Loop() {
		_, _, _ = p.FromWGS84(9.5, 48.7)
	}
}

func BenchmarkToWGS84UTM(b *testing.B) {
	p, _ := FromEPSG(32632)
	b.ReportAllocs()
	for b.Loop() {
		_, _, _ = p.ToWGS84(536000, 5394000)
	}
}

func TestZeroAllocs(t *testing.T) {
	for _, c := range []int{32632, 3035, 31467, 28992, 2056, 3413, 2154, 5070, 4326} {
		p, _ := FromEPSG(c)
		n := testing.AllocsPerRun(100, func() {
			x, y, _ := p.FromWGS84(9.5, 48.7)
			_, _, _ = p.ToWGS84(x, y)
		})
		if n != 0 {
			t.Errorf("EPSG:%d: %v allocs per round trip", c, n)
		}
	}
	// Domain errors must not allocate either.
	p, _ := FromEPSG(3413)
	if n := testing.AllocsPerRun(100, func() { _, _, _ = p.FromWGS84(0, -45) }); n != 0 {
		t.Errorf("error path allocates %v", n)
	}
}

// TestParametricAgainstPROJ covers parameter combinations not exercised by
// the EPSG table (southern cones, eqc with latTS). Expected values from
// PROJ 9.8.1 cs2cs with the equivalent PROJ strings given in the comments.
func TestParametricAgainstPROJ(t *testing.T) {
	grs := Datum{Ellipsoid: GRS80}
	tests := []struct {
		name     string
		p        Projection
		lon, lat float64
		x, y     float64
	}{
		// +proj=lcc +lat_0=0 +lon_0=134 +lat_1=-18 +lat_2=-36 +ellps=GRS80
		{"LCC southern cone", NewLambertConformalConic2SP(grs, 0, 134, -18, -36, 0, 0), 145, -30, 1048328.3264, -3435221.1566},
		// +proj=aea +lat_0=0 +lon_0=132 +lat_1=-18 +lat_2=-36 +ellps=GRS80
		{"Albers southern cone", NewAlbersEqualArea(grs, 0, 132, -18, -36, 0, 0), 145, -30, 1238156.1833, -3326370.4403},
		// +proj=eqc +lat_ts=30 +lon_0=10 +x_0=100 +y_0=200 +datum=WGS84
		{"Equidistant cylindrical latTS", NewEquirectangular(DatumWGS84, 30, 10, 100, 200), 8.5, 47.3, -144629.4204, 5240799.1390},
	}
	for _, tc := range tests {
		x, y, err := tc.p.FromWGS84(tc.lon, tc.lat)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if math.Abs(x-tc.x) > 1e-3 || math.Abs(y-tc.y) > 1e-3 {
			t.Errorf("%s: got (%.4f, %.4f), want (%.4f, %.4f)", tc.name, x, y, tc.x, tc.y)
		}
		lon, lat, err := tc.p.ToWGS84(x, y)
		if err != nil || math.Abs(lon-tc.lon) > 1e-9 || math.Abs(lat-tc.lat) > 1e-9 {
			t.Errorf("%s: round trip (%v, %v, %v)", tc.name, lon, lat, err)
		}
	}
}
