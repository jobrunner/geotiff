package crs

import (
	"fmt"
	"sort"
)

// FromEPSG returns the projection for an EPSG CRS code from the built-in
// table. Unsupported codes return an error wrapping ErrUnsupported.
//
// Supported codes:
//
//	4326 WGS 84, 4258 ETRS89, 4269 NAD83, 4283 GDA94 (geographic)
//	3857 and 900913 Pseudo-Mercator, 3395 World Mercator,
//	4087 World Equidistant Cylindrical
//	32601-32660, 32701-32760 WGS 84 / UTM
//	25828-25838 ETRS89 / UTM, 26901-26923 NAD83 / UTM
//	4647, 5649-5653 ETRS89 / UTM with zone-prefixed easting
//	3035 ETRS89 / LAEA Europe, 3034 ETRS89 / LCC Europe
//	3413, 3995, 3031, 3976 WGS 84 polar stereographic
//	2154 RGF93 / Lambert-93, 5070 NAD83 / Conus Albers
//	31466-31469, 5676-5679 DHDN / 3-degree Gauss-Kruger (Helmert EPSG:1777)
//	27700 OSGB36 / British National Grid (Helmert EPSG:1314)
//	28992 Amersfoort / RD New (Helmert EPSG:4833)
//	2056 CH1903+ / LV95 (Helmert EPSG:1676)
//
// Axis order is always easting/longitude first, even for codes whose EPSG
// definition says otherwise (4326, 5651-5653, ...).
func FromEPSG(code int) (Projection, error) {
	p, ok := fromEPSG(code)
	if !ok {
		return nil, fmt.Errorf("%w: EPSG:%d", ErrUnsupported, code)
	}
	return p, nil
}

// SupportedEPSG returns the sorted list of EPSG codes FromEPSG accepts.
func SupportedEPSG() []int {
	var codes []int
	add := func(from, to int) {
		for c := from; c <= to; c++ {
			codes = append(codes, c)
		}
	}
	codes = append(codes, 4326, 4258, 4269, 4283, 3857, 900913, 3395, 4087,
		3035, 3034, 3413, 3995, 3031, 3976, 2154, 5070, 27700, 28992, 2056, 4647)
	add(32601, 32660)
	add(32701, 32760)
	add(25828, 25838)
	add(26901, 26923)
	add(5649, 5653)
	add(31466, 31469)
	add(5676, 5679)
	sort.Ints(codes)
	return codes
}

func named(code int, desc string, p Projection) Projection {
	name := fmt.Sprintf("EPSG:%d (%s)", code, desc)
	switch v := p.(type) {
	case *projected:
		v.name = name
	case *geographic:
		v.name = name
	}
	return p
}

func utm(code int, desc string, d Datum, zone int, north bool, fe float64) Projection {
	fn := 0.0
	if !north {
		fn = 10000000
	}
	return named(code, desc, NewTransverseMercator(d, 0, float64(6*zone-183), 0.9996, fe, fn))
}

func fromEPSG(code int) (Projection, bool) {
	switch {
	case code >= 32601 && code <= 32660:
		z := code - 32600
		return utm(code, fmt.Sprintf("WGS 84 / UTM zone %dN", z), DatumWGS84, z, true, 500000), true
	case code >= 32701 && code <= 32760:
		z := code - 32700
		return utm(code, fmt.Sprintf("WGS 84 / UTM zone %dS", z), DatumWGS84, z, false, 500000), true
	case code >= 25828 && code <= 25838:
		z := code - 25800
		return utm(code, fmt.Sprintf("ETRS89 / UTM zone %dN", z), DatumETRS89, z, true, 500000), true
	case code >= 26901 && code <= 26923:
		z := code - 26900
		return utm(code, fmt.Sprintf("NAD83 / UTM zone %dN", z), DatumNAD83, z, true, 500000), true
	case code >= 5649 && code <= 5653:
		// 5649/5650: zones 31/33 (zE-N); 5651-5653: zones 31-33 (N-zE).
		z := map[int]int{5649: 31, 5650: 33, 5651: 31, 5652: 32, 5653: 33}[code]
		return utm(code, fmt.Sprintf("ETRS89 / UTM zone %dN with zone prefix", z), DatumETRS89, z, true, float64(z)*1e6+500000), true
	case code >= 31466 && code <= 31469, code >= 5676 && code <= 5679:
		z := code - 31464
		if code < 31466 {
			z = code - 5674
		}
		return named(code, fmt.Sprintf("DHDN / 3-degree Gauss-Kruger zone %d", z),
			NewTransverseMercator(DatumDHDN, 0, float64(3*z), 1, float64(z)*1e6+500000, 0)), true
	}
	switch code {
	case 4326:
		return named(code, "WGS 84", NewGeographic(DatumWGS84)), true
	case 4258:
		return named(code, "ETRS89", NewGeographic(DatumETRS89)), true
	case 4269:
		return named(code, "NAD83", NewGeographic(DatumNAD83)), true
	case 4283:
		return named(code, "GDA94", NewGeographic(DatumGDA94)), true
	case 3857, 900913:
		return named(code, "WGS 84 / Pseudo-Mercator", NewWebMercator()), true
	case 3395:
		return named(code, "WGS 84 / World Mercator", NewMercator(DatumWGS84, 0, 1, 0, 0)), true
	case 4087:
		return named(code, "WGS 84 / World Equidistant Cylindrical", NewEquirectangular(DatumWGS84, 0, 0, 0, 0)), true
	case 4647:
		return utm(code, "ETRS89 / UTM zone 32N (zE-N)", DatumETRS89, 32, true, 32500000), true
	case 3035:
		return named(code, "ETRS89 / LAEA Europe", NewLambertAzimuthalEqualArea(DatumETRS89, 52, 10, 4321000, 3210000)), true
	case 3034:
		return named(code, "ETRS89 / LCC Europe", NewLambertConformalConic2SP(DatumETRS89, 52, 10, 35, 65, 4000000, 2800000)), true
	case 3413:
		return named(code, "WGS 84 / NSIDC Sea Ice Polar Stereographic North", NewPolarStereographic(DatumWGS84, 70, -45, 1, 0, 0, true)), true
	case 3995:
		return named(code, "WGS 84 / Arctic Polar Stereographic", NewPolarStereographic(DatumWGS84, 71, 0, 1, 0, 0, true)), true
	case 3031:
		return named(code, "WGS 84 / Antarctic Polar Stereographic", NewPolarStereographic(DatumWGS84, -71, 0, 1, 0, 0, false)), true
	case 3976:
		return named(code, "WGS 84 / NSIDC Sea Ice Polar Stereographic South", NewPolarStereographic(DatumWGS84, -70, 0, 1, 0, 0, false)), true
	case 2154:
		return named(code, "RGF93 v1 / Lambert-93", NewLambertConformalConic2SP(DatumRGF93, 46.5, 3, 49, 44, 700000, 6600000)), true
	case 5070:
		return named(code, "NAD83 / Conus Albers", NewAlbersEqualArea(DatumNAD83, 23, -96, 29.5, 45.5, 0, 0)), true
	case 27700:
		return named(code, "OSGB36 / British National Grid", NewTransverseMercator(DatumOSGB36, 49, -2, 0.9996012717, 400000, -100000)), true
	case 28992:
		return named(code, "Amersfoort / RD New", NewObliqueStereographic(DatumAmersfoort,
			dms(52, 9, 22.178), dms(5, 23, 15.5), 0.9999079, 155000, 463000)), true
	case 2056:
		return named(code, "CH1903+ / LV95", NewSwissObliqueMercator(DatumCH1903Plus,
			dms(46, 57, 8.66), dms(7, 26, 22.5), 1, 2600000, 1200000)), true
	}
	return nil, false
}

// dms converts degrees, minutes and seconds to decimal degrees.
func dms(d, m, s float64) float64 { return d + m/60 + s/3600 }
