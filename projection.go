package geotiff

import (
	"context"
	"fmt"
	"math"

	"github.com/jobrunner/geotiff/crs"
)

type projection = crs.Projection

// EPSG returns the EPSG code of the dataset's coordinate reference system,
// or 0 if the file has none or a user-defined one.
func (ds *Dataset) EPSG() int {
	k := ds.keys
	if v, ok := k.Short(ProjectedCRSGeoKey); ok && v != UserDefined && v != 0 {
		return v
	}
	model, _ := k.Short(GTModelTypeGeoKey)
	if model == ModelTypeProjected {
		return 0
	}
	if v, ok := k.Short(GeodeticCRSGeoKey); ok && v != UserDefined && v != 0 {
		return v
	}
	return 0
}

// Projection returns the transformation between WGS 84 longitude/latitude
// and the dataset's CRS. EPSG codes known to package crs are supported, as
// are user-defined projections of the common methods (Transverse Mercator,
// Mercator, Lambert Conformal Conic, Lambert Azimuthal Equal Area, Albers,
// stereographic and equirectangular).
//
// Prime meridian and angular unit come from the GeoKeys: native longitudes
// of a CRS on the Paris meridian count from Paris, and geographic native
// coordinates of a CRS in grads (such as EPSG:4807) are in grads.
func (ds *Dataset) Projection() (crs.Projection, error) {
	ds.projOnce.Do(func() { ds.proj, ds.projErr = projectionFromKeys(ds.keys) })
	return ds.proj, ds.projErr
}

// FromLonLat converts WGS 84 longitude/latitude to the dataset's CRS.
func (ds *Dataset) FromLonLat(lon, lat float64) (x, y float64, err error) {
	p, err := ds.Projection()
	if err != nil {
		return 0, 0, err
	}
	return p.FromWGS84(lon, lat)
}

// ToLonLat converts coordinates of the dataset's CRS to WGS 84.
func (ds *Dataset) ToLonLat(x, y float64) (lon, lat float64, err error) {
	p, err := ds.Projection()
	if err != nil {
		return 0, 0, err
	}
	return p.ToWGS84(x, y)
}

// SampleLonLat is Sample for a WGS 84 longitude/latitude. Locations the
// projection cannot represent are reported as Outside.
func (ds *Dataset) SampleLonLat(ctx context.Context, lon, lat float64) (PixelValue, error) {
	x, y, err := ds.FromLonLat(lon, lat)
	if err != nil {
		if _, perr := ds.Projection(); perr != nil {
			return PixelValue{}, perr
		}
		return PixelValue{Col: -1, Row: -1}, nil // out of the projection's domain
	}
	s, err := ds.Sample(ctx, x, y)
	if err == nil && s.Status == Outside {
		if alt, ok := ds.AlternateLongitude(lon); ok {
			if x2, y2, err2 := ds.FromLonLat(alt, lat); err2 == nil {
				if s2, err2 := ds.Sample(ctx, x2, y2); err2 == nil && s2.Status != Outside {
					return s2, nil
				}
			}
		}
	}
	return s, err
}

// AlternateLongitude returns lon shifted by 360 degrees (lon-360 for
// positive lon, lon+360 otherwise) for datasets with a geographic CRS whose
// extent exceeds -180..180 (rasters in 0..360 longitudes). ok is false for
// every other dataset. Callers that look up a location outside the raster
// retry with the returned longitude, as SampleLonLat does.
func (ds *Dataset) AlternateLongitude(lon float64) (alt float64, ok bool) {
	if !ds.geographicWrap() {
		return 0, false
	}
	if lon > 0 {
		return lon - 360, true
	}
	return lon + 360, true
}

func (ds *Dataset) geographicWrap() bool {
	p, err := ds.Projection()
	if err != nil || !p.IsGeographic() {
		return false
	}
	b, err := ds.Bounds()
	return err == nil && (b.MaxX > 180 || b.MinX < -180)
}

func projectionFromKeys(k *GeoKeys) (crs.Projection, error) {
	if k == nil {
		return nil, fmt.Errorf("%w: no GeoKeyDirectory", ErrNoGeoreference)
	}
	model, _ := k.Short(GTModelTypeGeoKey)
	if code, ok := k.Short(ProjectedCRSGeoKey); ok && code != UserDefined && code != 0 {
		p, err := crs.FromEPSG(code)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnsupported, err)
		}
		return p, nil
	}
	datum, err := datumFromKeys(k)
	if err != nil {
		return nil, err
	}
	if model == ModelTypeGeographic {
		if code, ok := k.Short(GeodeticCRSGeoKey); ok && code != UserDefined && code != 0 {
			if p, err := crs.FromEPSG(code); err == nil {
				return p, nil
			}
		}
	} else if model != ModelTypeProjected {
		return nil, fmt.Errorf("%w: model type %d", ErrUnsupported, model)
	}
	unit, err := angularUnitDegrees(k)
	if err != nil {
		return nil, err
	}
	pm, err := primeMeridianDegrees(k)
	if err != nil {
		return nil, err
	}
	if model == ModelTypeProjected {
		return userProjection(k, datum, unit, pm)
	}
	p := crs.WithPrimeMeridian(crs.NewGeographic(datum), pm)
	if unit != 1 {
		return angleScaled{p, unit}, nil
	}
	return p, nil
}

// angularUnitDegrees returns the size of the geographic angular unit in
// degrees: GeogAngularUnitsGeoKey, else GeogAngularUnitSizeGeoKey (radians),
// else the unit of the EPSG geographic CRS (grads for the Paris-based CRSs
// such as 4807), else degrees. An unknown unit code without a
// size is an error wrapping ErrUnsupported.
func angularUnitDegrees(k *GeoKeys) (float64, error) {
	code, hasCode := k.Short(GeogAngularUnitsGeoKey)
	switch code {
	case 9101: // radian
		return 180 / math.Pi, nil
	case 9102, 9122: // degree, degree (supplier to define representation)
		return 1, nil
	case 9103: // arc-minute
		return 1.0 / 60, nil
	case 9104: // arc-second
		return 1.0 / 3600, nil
	case 9105, 9106: // grad, gon
		return 0.9, nil
	}
	if size, ok := k.Double(GeogAngularUnitSizeGeoKey); ok && size > 0 && !math.IsInf(size, 0) {
		return size * 180 / math.Pi, nil
	}
	if !hasCode {
		// Writers may store only the CRS code; EPSG defines the unit.
		if gcs, ok := k.Short(GeodeticCRSGeoKey); ok && gradGeographicCRS[gcs] {
			return 0.9, nil
		}
		return 1, nil
	}
	return 0, fmt.Errorf("%w: angular unit %d", ErrUnsupported, code)
}

// gradGeographicCRS lists the EPSG geographic CRSs whose coordinates are in
// grads.
var gradGeographicCRS = map[int]bool{
	4807: true, 4810: true, 4811: true, 4816: true, 4819: true, 4821: true, 4901: true, 4902: true,
}

// primeMeridians holds the EPSG prime meridians in degrees east of
// Greenwich.
var primeMeridians = map[int]float64{
	8901: 0,                           // Greenwich
	8902: -(9 + 7.0/60 + 54.862/3600), // Lisbon
	8903: 2.33722917,                  // Paris (2.5969213 grad)
	8904: -(74 + 4.0/60 + 51.3/3600),  // Bogota
	8905: -(3 + 41.0/60 + 14.55/3600), // Madrid
	8906: 12 + 27.0/60 + 8.4/3600,     // Rome
	8907: 7 + 26.0/60 + 22.5/3600,     // Bern
	8908: 106 + 48.0/60 + 27.79/3600,  // Jakarta
	8909: -(17 + 40.0/60),             // Ferro
	8910: 4 + 22.0/60 + 4.71/3600,     // Brussels
	8911: 18 + 3.0/60 + 29.8/3600,     // Stockholm
	8912: 23 + 42.0/60 + 58.815/3600,  // Athens
	8913: 10 + 43.0/60 + 22.5/3600,    // Oslo
	8914: 2 + 20.0/60 + 13.95/3600,    // Paris RGS
}

// geographicPrimeMeridian maps EPSG geographic CRSs on a prime meridian
// other than Greenwich to that meridian. Writers such as GDAL store only the
// CRS code for these, without PrimeMeridianGeoKey.
var geographicPrimeMeridian = map[int]int{
	4801: 8907, 4802: 8904, 4803: 8902, 4804: 8908, 4805: 8909, 4806: 8906,
	4807: 8903, 4808: 8908, 4809: 8910, 4810: 8903, 4811: 8903, 4813: 8908,
	4814: 8911, 4815: 8912, 4816: 8903, 4817: 8913, 4818: 8909, 4819: 8903,
	4820: 8908, 4821: 8903, 4901: 8914, 4902: 8903, 4903: 8905, 4904: 8902,
	5229: 8909, 8042: 8909, 8043: 8909,
}

// primeMeridianDegrees returns the prime meridian in degrees east of
// Greenwich: from PrimeMeridianGeoKey, else PrimeMeridianLongitudeGeoKey (in
// the geographic angular unit), else from the EPSG geographic CRS code,
// else Greenwich. An unknown or user-defined meridian without a longitude
// is an error wrapping ErrUnsupported.
func primeMeridianDegrees(k *GeoKeys) (float64, error) {
	code, hasCode := k.Short(PrimeMeridianGeoKey)
	if pm, ok := primeMeridians[code]; hasCode && ok {
		return pm, nil
	}
	if lon, ok := k.Double(PrimeMeridianLongitudeGeoKey); ok {
		unit, err := angularUnitDegrees(k)
		if err != nil {
			return 0, err
		}
		pm := lon * unit
		if math.IsNaN(pm) || math.IsInf(pm, 0) {
			return 0, fmt.Errorf("%w: prime meridian longitude %v", ErrFormat, lon)
		}
		return pm, nil
	}
	if hasCode {
		return 0, fmt.Errorf("%w: prime meridian %d", ErrUnsupported, code)
	}
	if gcs, ok := k.Short(GeodeticCRSGeoKey); ok {
		if pmCode, ok := geographicPrimeMeridian[gcs]; ok {
			return primeMeridians[pmCode], nil
		}
	}
	return 0, nil // Greenwich
}

// datumFromKeys derives the geodetic datum from the geographic keys.
func datumFromKeys(k *GeoKeys) (crs.Datum, error) {
	var d crs.Datum
	found := false
	if code, ok := k.Short(GeodeticDatumGeoKey); ok && code != UserDefined {
		d, found = crs.DatumByEPSG(code)
	}
	if code, ok := k.Short(GeodeticCRSGeoKey); !found && ok && code >= 4000 && code < 5000 {
		// EPSG geographic CRS 4xxx use datum 6xxx.
		d, found = crs.DatumByEPSG(code + 2000)
	}
	if code, ok := k.Short(EllipsoidGeoKey); ok && code != UserDefined {
		if e, ok := crs.EllipsoidByEPSG(code); ok {
			d.Ellipsoid, found = e, true
		}
	}
	if a, ok := k.Double(EllipsoidSemiMajorAxisGeoKey); ok && a > 0 {
		if inv, ok := k.Double(EllipsoidInvFlatteningGeoKey); ok {
			d.Ellipsoid = crs.Ellipsoid{A: a, InvF: inv}
		} else if b, ok := k.Double(EllipsoidSemiMinorAxisGeoKey); ok {
			d.Ellipsoid = crs.NewEllipsoidAB(a, b)
		} else {
			d.Ellipsoid = crs.Ellipsoid{A: a}
		}
		found = true
	}
	if t, ok := k.Key(GeogTOWGS84GeoKey); ok && (len(t.Doubles) == 3 || len(t.Doubles) == 7) {
		h := crs.Helmert{Tx: t.Doubles[0], Ty: t.Doubles[1], Tz: t.Doubles[2]}
		if len(t.Doubles) == 7 {
			h.Rx, h.Ry, h.Rz, h.S = t.Doubles[3], t.Doubles[4], t.Doubles[5], t.Doubles[6]
		}
		d.ToWGS84 = &h
	}
	if !found {
		// No datum information at all: assume WGS 84 like most readers.
		return crs.DatumWGS84, nil
	}
	return d, nil
}

// unitScaled wraps a projection whose native unit is not the metre.
type unitScaled struct {
	crs.Projection
	unit float64 // metres per native unit
}

func (u unitScaled) FromWGS84(lon, lat float64) (float64, float64, error) {
	x, y, err := u.Projection.FromWGS84(lon, lat)
	if err != nil {
		return 0, 0, err
	}
	return scaledResult(x/u.unit, y/u.unit)
}

func (u unitScaled) ToWGS84(x, y float64) (float64, float64, error) {
	return u.Projection.ToWGS84(x*u.unit, y*u.unit)
}

// angleScaled wraps a geographic CRS whose native angular unit is not the
// degree.
type angleScaled struct {
	crs.Projection
	unit float64 // degrees per native unit
}

func (a angleScaled) FromWGS84(lon, lat float64) (float64, float64, error) {
	x, y, err := a.Projection.FromWGS84(lon, lat)
	if err != nil {
		return 0, 0, err
	}
	return scaledResult(x/a.unit, y/a.unit)
}

// scaledResult returns x and y, or crs.ErrOutOfDomain when scaling to a
// tiny native unit made them overflow.
func scaledResult(x, y float64) (float64, float64, error) {
	if math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) {
		return 0, 0, crs.ErrOutOfDomain
	}
	return x, y, nil
}

func (a angleScaled) ToWGS84(x, y float64) (float64, float64, error) {
	return a.Projection.ToWGS84(x*a.unit, y*a.unit)
}

func (a angleScaled) String() string {
	return fmt.Sprintf("%s, angular unit %.10g°", a.Projection.String(), a.unit)
}

func linearUnit(k *GeoKeys) float64 {
	if v, ok := k.Double(ProjLinearUnitSizeGeoKey); ok && v > 0 {
		return v
	}
	switch code, _ := k.Short(ProjLinearUnitsGeoKey); code {
	case 9002:
		return 0.3048
	case 9003:
		return 1200.0 / 3937.0
	case 9005:
		return 0.3047972654
	case 9036:
		return 1000
	}
	return 1
}

// userProjection builds a user-defined projected CRS. angUnit is the size
// of the geographic angular unit in degrees, which angular parameters are
// stored in; pm is the prime meridian in degrees east of Greenwich, which
// the origin longitude is relative to.
func userProjection(k *GeoKeys, d crs.Datum, angUnit, pm float64) (crs.Projection, error) {
	method, ok := k.Short(ProjMethodGeoKey)
	if !ok {
		return nil, fmt.Errorf("%w: projected CRS without EPSG code or projection method", ErrUnsupported)
	}
	unit := linearUnit(k)
	param := func(def float64, ids ...uint16) float64 {
		for _, id := range ids {
			if v, ok := k.Double(id); ok {
				return v
			}
		}
		return def
	}
	// angle reads an angular parameter in degrees; def is in degrees.
	angle := func(def float64, ids ...uint16) float64 {
		for _, id := range ids {
			if v, ok := k.Double(id); ok {
				return v * angUnit
			}
		}
		return def
	}
	fe := param(0, ProjFalseEastingGeoKey, ProjFalseOriginEastingGeoKey, ProjCenterEastingGeoKey) * unit
	fn := param(0, ProjFalseNorthingGeoKey, ProjFalseOriginNorthingGeoKey, ProjCenterNorthingGeoKey) * unit
	lat0 := angle(0, ProjNatOriginLatGeoKey, ProjFalseOriginLatGeoKey, ProjCenterLatGeoKey)
	lon0 := angle(0, ProjNatOriginLongGeoKey, ProjFalseOriginLongGeoKey, ProjCenterLongGeoKey, ProjStraightVertPoleLongGeoKey)
	k0 := param(1, ProjScaleAtNatOriginGeoKey, ProjScaleAtCenterGeoKey)
	var p crs.Projection
	switch method {
	case 1: // Transverse Mercator
		p = crs.NewTransverseMercator(d, lat0, lon0, k0, fe, fn)
	case 7: // Mercator
		if _, ok := k.Double(ProjStdParallel1GeoKey); ok {
			p = crs.NewMercator2SP(d, angle(0, ProjStdParallel1GeoKey), lon0, fe, fn)
		} else {
			p = crs.NewMercator(d, lon0, k0, fe, fn)
		}
	case 8: // Lambert Conformal Conic 2SP
		p = crs.NewLambertConformalConic2SP(d, lat0, lon0, angle(lat0, ProjStdParallel1GeoKey), angle(lat0, ProjStdParallel2GeoKey), fe, fn)
	case 9: // Lambert Conformal Conic 1SP
		p = crs.NewLambertConformalConic1SP(d, lat0, lon0, k0, fe, fn)
	case 10: // Lambert Azimuthal Equal Area
		p = crs.NewLambertAzimuthalEqualArea(d, lat0, lon0, fe, fn)
	case 11: // Albers Equal Area
		p = crs.NewAlbersEqualArea(d, lat0, lon0, angle(lat0, ProjStdParallel1GeoKey), angle(lat0, ProjStdParallel2GeoKey), fe, fn)
	case 15: // Polar Stereographic
		lts := angle(lat0, ProjStdParallel1GeoKey, ProjNatOriginLatGeoKey)
		p = crs.NewPolarStereographic(d, lts, lon0, k0, fe, fn, lts > 0)
	case 16: // Oblique Stereographic
		p = crs.NewObliqueStereographic(d, lat0, lon0, k0, fe, fn)
	case 17: // Equirectangular
		p = crs.NewEquirectangular(d, angle(0, ProjStdParallel1GeoKey, ProjCenterLatGeoKey), lon0, fe, fn)
	default:
		return nil, fmt.Errorf("%w: GeoTIFF projection method %d", ErrUnsupported, method)
	}
	p = crs.WithPrimeMeridian(p, pm)
	if math.Abs(unit-1) > 1e-12 {
		return unitScaled{p, unit}, nil
	}
	return p, nil
}
