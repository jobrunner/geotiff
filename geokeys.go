package geotiff

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// GeoKey identifiers (GeoTIFF 1.1, OGC 19-008r4, with GeoTIFF 1.0 names noted).
const (
	GTModelTypeGeoKey              uint16 = 1024
	GTRasterTypeGeoKey             uint16 = 1025
	GTCitationGeoKey               uint16 = 1026
	GeodeticCRSGeoKey              uint16 = 2048 // GeographicTypeGeoKey in 1.0
	GeodeticCitationGeoKey         uint16 = 2049
	GeodeticDatumGeoKey            uint16 = 2050
	PrimeMeridianGeoKey            uint16 = 2051
	GeogLinearUnitsGeoKey          uint16 = 2052
	GeogLinearUnitSizeGeoKey       uint16 = 2053
	GeogAngularUnitsGeoKey         uint16 = 2054
	GeogAngularUnitSizeGeoKey      uint16 = 2055
	EllipsoidGeoKey                uint16 = 2056
	EllipsoidSemiMajorAxisGeoKey   uint16 = 2057
	EllipsoidSemiMinorAxisGeoKey   uint16 = 2058
	EllipsoidInvFlatteningGeoKey   uint16 = 2059
	GeogAzimuthUnitsGeoKey         uint16 = 2060
	PrimeMeridianLongitudeGeoKey   uint16 = 2061
	GeogTOWGS84GeoKey              uint16 = 2062
	ProjectedCRSGeoKey             uint16 = 3072 // ProjectedCSTypeGeoKey in 1.0
	ProjectedCitationGeoKey        uint16 = 3073
	ProjectionGeoKey               uint16 = 3074
	ProjMethodGeoKey               uint16 = 3075 // ProjCoordTransGeoKey in 1.0
	ProjLinearUnitsGeoKey          uint16 = 3076
	ProjLinearUnitSizeGeoKey       uint16 = 3077
	ProjStdParallel1GeoKey         uint16 = 3078
	ProjStdParallel2GeoKey         uint16 = 3079
	ProjNatOriginLongGeoKey        uint16 = 3080
	ProjNatOriginLatGeoKey         uint16 = 3081
	ProjFalseEastingGeoKey         uint16 = 3082
	ProjFalseNorthingGeoKey        uint16 = 3083
	ProjFalseOriginLongGeoKey      uint16 = 3084
	ProjFalseOriginLatGeoKey       uint16 = 3085
	ProjFalseOriginEastingGeoKey   uint16 = 3086
	ProjFalseOriginNorthingGeoKey  uint16 = 3087
	ProjCenterLongGeoKey           uint16 = 3088
	ProjCenterLatGeoKey            uint16 = 3089
	ProjCenterEastingGeoKey        uint16 = 3090
	ProjCenterNorthingGeoKey       uint16 = 3091
	ProjScaleAtNatOriginGeoKey     uint16 = 3092
	ProjScaleAtCenterGeoKey        uint16 = 3093
	ProjAzimuthAngleGeoKey         uint16 = 3094
	ProjStraightVertPoleLongGeoKey uint16 = 3095
	ProjRectifiedGridAngleGeoKey   uint16 = 3096
	VerticalGeoKey                 uint16 = 4096 // VerticalCSTypeGeoKey in 1.0
	VerticalCitationGeoKey         uint16 = 4097
	VerticalDatumGeoKey            uint16 = 4098
	VerticalUnitsGeoKey            uint16 = 4099
	CoordinateEpochGeoKey          uint16 = 5120
)

// Values of GTModelTypeGeoKey.
const (
	ModelTypeProjected  = 1
	ModelTypeGeographic = 2
	ModelTypeGeocentric = 3
)

// Values of GTRasterTypeGeoKey.
const (
	RasterPixelIsArea  = 1
	RasterPixelIsPoint = 2
)

// UserDefined is the GeoKey value for a user-defined (non EPSG) entity.
const UserDefined = 32767

var geoKeyNames = map[uint16]string{
	GTModelTypeGeoKey: "GTModelTypeGeoKey", GTRasterTypeGeoKey: "GTRasterTypeGeoKey",
	GTCitationGeoKey: "GTCitationGeoKey", GeodeticCRSGeoKey: "GeodeticCRSGeoKey",
	GeodeticCitationGeoKey: "GeodeticCitationGeoKey", GeodeticDatumGeoKey: "GeodeticDatumGeoKey",
	PrimeMeridianGeoKey: "PrimeMeridianGeoKey", GeogLinearUnitsGeoKey: "GeogLinearUnitsGeoKey",
	GeogLinearUnitSizeGeoKey: "GeogLinearUnitSizeGeoKey", GeogAngularUnitsGeoKey: "GeogAngularUnitsGeoKey",
	GeogAngularUnitSizeGeoKey: "GeogAngularUnitSizeGeoKey", EllipsoidGeoKey: "EllipsoidGeoKey",
	EllipsoidSemiMajorAxisGeoKey: "EllipsoidSemiMajorAxisGeoKey", EllipsoidSemiMinorAxisGeoKey: "EllipsoidSemiMinorAxisGeoKey",
	EllipsoidInvFlatteningGeoKey: "EllipsoidInvFlatteningGeoKey", GeogAzimuthUnitsGeoKey: "GeogAzimuthUnitsGeoKey",
	PrimeMeridianLongitudeGeoKey: "PrimeMeridianLongitudeGeoKey", GeogTOWGS84GeoKey: "GeogTOWGS84GeoKey",
	ProjectedCRSGeoKey: "ProjectedCRSGeoKey", ProjectedCitationGeoKey: "ProjectedCitationGeoKey",
	ProjectionGeoKey: "ProjectionGeoKey", ProjMethodGeoKey: "ProjMethodGeoKey",
	ProjLinearUnitsGeoKey: "ProjLinearUnitsGeoKey", ProjLinearUnitSizeGeoKey: "ProjLinearUnitSizeGeoKey",
	ProjStdParallel1GeoKey: "ProjStdParallel1GeoKey", ProjStdParallel2GeoKey: "ProjStdParallel2GeoKey",
	ProjNatOriginLongGeoKey: "ProjNatOriginLongGeoKey", ProjNatOriginLatGeoKey: "ProjNatOriginLatGeoKey",
	ProjFalseEastingGeoKey: "ProjFalseEastingGeoKey", ProjFalseNorthingGeoKey: "ProjFalseNorthingGeoKey",
	ProjFalseOriginLongGeoKey: "ProjFalseOriginLongGeoKey", ProjFalseOriginLatGeoKey: "ProjFalseOriginLatGeoKey",
	ProjFalseOriginEastingGeoKey: "ProjFalseOriginEastingGeoKey", ProjFalseOriginNorthingGeoKey: "ProjFalseOriginNorthingGeoKey",
	ProjCenterLongGeoKey: "ProjCenterLongGeoKey", ProjCenterLatGeoKey: "ProjCenterLatGeoKey",
	ProjCenterEastingGeoKey: "ProjCenterEastingGeoKey", ProjCenterNorthingGeoKey: "ProjCenterNorthingGeoKey",
	ProjScaleAtNatOriginGeoKey: "ProjScaleAtNatOriginGeoKey", ProjScaleAtCenterGeoKey: "ProjScaleAtCenterGeoKey",
	ProjAzimuthAngleGeoKey: "ProjAzimuthAngleGeoKey", ProjStraightVertPoleLongGeoKey: "ProjStraightVertPoleLongGeoKey",
	ProjRectifiedGridAngleGeoKey: "ProjRectifiedGridAngleGeoKey", VerticalGeoKey: "VerticalGeoKey",
	VerticalCitationGeoKey: "VerticalCitationGeoKey", VerticalDatumGeoKey: "VerticalDatumGeoKey",
	VerticalUnitsGeoKey: "VerticalUnitsGeoKey", CoordinateEpochGeoKey: "CoordinateEpochGeoKey",
}

// GeoKeyName returns the GeoTIFF 1.1 name of a key, or "" if unknown.
func GeoKeyName(id uint16) string { return geoKeyNames[id] }

// GeoKey is one entry of the GeoKeyDirectory. Exactly one of the value
// fields is set, depending on where the key stores its value.
type GeoKey struct {
	ID      uint16
	Short   []uint16  // values stored in the directory or another SHORT tag
	Doubles []float64 // values from GeoDoubleParams
	ASCII   string    // value from GeoAsciiParams, without the "|" terminator
}

// String formats the key with its GeoTIFF 1.1 name and value.
func (k GeoKey) String() string {
	name := GeoKeyName(k.ID)
	if name == "" {
		name = fmt.Sprintf("GeoKey%d", k.ID)
	}
	switch {
	case k.ASCII != "":
		return fmt.Sprintf("%s: %q", name, k.ASCII)
	case k.Doubles != nil:
		return fmt.Sprintf("%s: %v", name, k.Doubles)
	}
	return fmt.Sprintf("%s: %v", name, k.Short)
}

// GeoKeys is a parsed GeoKeyDirectory.
type GeoKeys struct {
	Version, Revision, MinorRevision int
	keys                             map[uint16]GeoKey
}

// parseGeoKeys decodes the GeoKeyDirectory and its parameter tags.
func parseGeoKeys(d *ifd) (*GeoKeys, error) {
	dirTag := d.tag(TagGeoKeyDirectory)
	if dirTag == nil {
		return nil, nil
	}
	raw, err := dirTag.Uints()
	if err != nil {
		return nil, err
	}
	if len(raw) < 4 {
		return nil, fmt.Errorf("%w: GeoKeyDirectory too short", ErrFormat)
	}
	// The directory consists of SHORT values. A hostile file may store it
	// with another (for example signed) type; reject values outside the
	// SHORT range so that offsets and counts below are never negative.
	dir := make([]int, len(raw))
	for i, v := range raw {
		if v > math.MaxUint16 {
			return nil, fmt.Errorf("%w: GeoKeyDirectory value %d out of range", ErrFormat, int64(v))
		}
		dir[i] = int(v)
	}
	doubles, _ := d.floats(TagGeoDoubleParams)
	var ascii string
	if t := d.tag(TagGeoASCIIParams); t != nil {
		ascii = string(t.Bytes())
	}
	gk := &GeoKeys{Version: dir[0], Revision: dir[1], MinorRevision: dir[2], keys: map[uint16]GeoKey{}}
	n := dir[3]
	for i := 0; i < n; i++ {
		e := 4 + 4*i
		if e+3 >= len(dir) {
			break // tolerate a NumberOfKeys that overstates the directory
		}
		id, loc, count, val := uint16(dir[e]), uint16(dir[e+1]), dir[e+2], dir[e+3]
		k := GeoKey{ID: id}
		switch loc {
		case 0:
			k.Short = []uint16{uint16(val)}
		case TagGeoKeyDirectory:
			if val+count <= len(dir) {
				for _, v := range dir[val : val+count] {
					k.Short = append(k.Short, uint16(v))
				}
			}
		case TagGeoDoubleParams:
			if val >= 0 && val+count <= len(doubles) {
				k.Doubles = append([]float64(nil), doubles[val:val+count]...)
			} else {
				continue
			}
		case TagGeoASCIIParams:
			if val >= 0 && val <= len(ascii) {
				end := min(val+count, len(ascii))
				s := ascii[val:end]
				s = strings.TrimRight(s, "|\x00")
				k.ASCII = s
			} else {
				continue
			}
		default:
			continue
		}
		gk.keys[id] = k
	}
	return gk, nil
}

// Key returns the key with the given id.
func (g *GeoKeys) Key(id uint16) (GeoKey, bool) {
	if g == nil {
		return GeoKey{}, false
	}
	k, ok := g.keys[id]
	return k, ok
}

// Keys returns all keys ordered by id.
func (g *GeoKeys) Keys() []GeoKey {
	if g == nil {
		return nil
	}
	out := make([]GeoKey, 0, len(g.keys))
	for _, k := range g.keys {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Short returns the first SHORT value of a key.
func (g *GeoKeys) Short(id uint16) (int, bool) {
	k, ok := g.Key(id)
	if !ok || len(k.Short) == 0 {
		return 0, false
	}
	return int(k.Short[0]), true
}

// Double returns the first double value of a key. SHORT values are accepted
// too, since some writers store small integers that way.
func (g *GeoKeys) Double(id uint16) (float64, bool) {
	k, ok := g.Key(id)
	if !ok {
		return 0, false
	}
	if len(k.Doubles) > 0 {
		return k.Doubles[0], true
	}
	if len(k.Short) > 0 {
		return float64(k.Short[0]), true
	}
	return 0, false
}

// ASCII returns the ASCII value of a key.
func (g *GeoKeys) ASCII(id uint16) (string, bool) {
	k, ok := g.Key(id)
	if !ok || k.ASCII == "" {
		return "", false
	}
	return k.ASCII, true
}
