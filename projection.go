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
	if err == nil && s.Status == Outside && ds.geographicWrap() {
		// Rasters in 0..360 longitudes: retry with the shifted longitude.
		alt := lon + 360
		if lon > 0 {
			alt = lon - 360
		}
		if x2, y2, err2 := ds.FromLonLat(alt, lat); err2 == nil {
			if s2, err2 := ds.Sample(ctx, x2, y2); err2 == nil && s2.Status != Outside {
				return s2, nil
			}
		}
	}
	return s, err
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
		return crs.NewGeographic(datum), nil
	}
	if model != ModelTypeProjected {
		return nil, fmt.Errorf("%w: model type %d", ErrUnsupported, model)
	}
	return userProjection(k, datum)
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
	return x / u.unit, y / u.unit, err
}

func (u unitScaled) ToWGS84(x, y float64) (float64, float64, error) {
	return u.Projection.ToWGS84(x*u.unit, y*u.unit)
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

func userProjection(k *GeoKeys, d crs.Datum) (crs.Projection, error) {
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
	fe := param(0, ProjFalseEastingGeoKey, ProjFalseOriginEastingGeoKey, ProjCenterEastingGeoKey) * unit
	fn := param(0, ProjFalseNorthingGeoKey, ProjFalseOriginNorthingGeoKey, ProjCenterNorthingGeoKey) * unit
	lat0 := param(0, ProjNatOriginLatGeoKey, ProjFalseOriginLatGeoKey, ProjCenterLatGeoKey)
	lon0 := param(0, ProjNatOriginLongGeoKey, ProjFalseOriginLongGeoKey, ProjCenterLongGeoKey, ProjStraightVertPoleLongGeoKey)
	k0 := param(1, ProjScaleAtNatOriginGeoKey, ProjScaleAtCenterGeoKey)
	var p crs.Projection
	switch method {
	case 1: // Transverse Mercator
		p = crs.NewTransverseMercator(d, lat0, lon0, k0, fe, fn)
	case 7: // Mercator
		if lts, ok := k.Double(ProjStdParallel1GeoKey); ok {
			p = crs.NewMercator2SP(d, lts, lon0, fe, fn)
		} else {
			p = crs.NewMercator(d, lon0, k0, fe, fn)
		}
	case 8: // Lambert Conformal Conic 2SP
		p = crs.NewLambertConformalConic2SP(d, lat0, lon0, param(lat0, ProjStdParallel1GeoKey), param(lat0, ProjStdParallel2GeoKey), fe, fn)
	case 9: // Lambert Conformal Conic 1SP
		p = crs.NewLambertConformalConic1SP(d, lat0, lon0, k0, fe, fn)
	case 10: // Lambert Azimuthal Equal Area
		p = crs.NewLambertAzimuthalEqualArea(d, lat0, lon0, fe, fn)
	case 11: // Albers Equal Area
		p = crs.NewAlbersEqualArea(d, lat0, lon0, param(lat0, ProjStdParallel1GeoKey), param(lat0, ProjStdParallel2GeoKey), fe, fn)
	case 15: // Polar Stereographic
		lts := param(lat0, ProjStdParallel1GeoKey, ProjNatOriginLatGeoKey)
		p = crs.NewPolarStereographic(d, lts, lon0, k0, fe, fn, lts > 0)
	case 16: // Oblique Stereographic
		p = crs.NewObliqueStereographic(d, lat0, lon0, k0, fe, fn)
	case 17: // Equirectangular
		p = crs.NewEquirectangular(d, param(0, ProjStdParallel1GeoKey, ProjCenterLatGeoKey), lon0, fe, fn)
	default:
		return nil, fmt.Errorf("%w: GeoTIFF projection method %d", ErrUnsupported, method)
	}
	if math.Abs(unit-1) > 1e-12 {
		return unitScaled{p, unit}, nil
	}
	return p, nil
}
