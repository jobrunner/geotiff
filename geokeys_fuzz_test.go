package geotiff

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"testing"
)

// geoKeyFuzzTypes are the field types FuzzGeoKeys stores the
// GeoKeyDirectory and GeoDoubleParams tags with. Files in the wild use
// SHORT and DOUBLE; hostile files may use any integer or floating point
// type.
var (
	geoKeyDirTypes    = []FieldType{TypeShort, TypeSShort, TypeLong, TypeSLong, TypeByte, TypeLong8}
	geoKeyDoubleTypes = []FieldType{TypeDouble, TypeFloat, TypeRational, TypeSLong}
)

// fuzzTag builds a loaded tag of type typ from raw value bytes in byte order
// bo. Trailing bytes that do not make up a whole value are dropped.
func fuzzTag(id uint16, typ FieldType, bo binary.ByteOrder, raw []byte) *Tag {
	size := typ.Size()
	n := len(raw) / size
	return &Tag{ID: id, Type: typ, Count: uint64(n), bo: bo, data: raw[:n*size]}
}

// FuzzGeoKeys feeds arbitrary GeoKeyDirectory, GeoDoubleParams and
// GeoAsciiParams values to the GeoKey parser, then derives the projection
// from the keys and converts a coordinate with it. Nothing may panic, the
// keys must be consistent, and a conversion without error must give finite
// coordinates.
func FuzzGeoKeys(f *testing.F) {
	for _, name := range []string{"userdefined_tmerc.tif", "userdefined_lcc_usft.tif", "userdefined_laea.tif",
		"userdefined_polar.tif", "ntf_paris_geographic_grad.tif", "ntf_lambert2_userdefined.tif",
		"dhdn_gk3.tif", "geographic.tif", "webmercator.tif", "british_grid.tif"} {
		b, err := os.ReadFile("testdata/gdal/" + name)
		if err != nil {
			f.Fatal(err)
		}
		ds := openFuzzSeed(f, b)
		img := ds.Image()
		var dir, dbl, asc []byte
		dirType, dblType := uint8(0), uint8(0)
		if t := img.Tag(TagGeoKeyDirectory); t != nil {
			dir = t.Bytes()
			dirType = fieldTypeIndex(geoKeyDirTypes, t.Type)
		}
		if t := img.Tag(TagGeoDoubleParams); t != nil {
			dbl = t.Bytes()
			dblType = fieldTypeIndex(geoKeyDoubleTypes, t.Type)
		}
		if t := img.Tag(TagGeoASCIIParams); t != nil {
			asc = t.Bytes()
		}
		f.Add(dir, dirType, dbl, dblType, asc, ds.f.bo == binary.BigEndian)
		ds.Close()
	}
	// A user-defined projected CRS with every value stored out of line.
	le := binary.LittleEndian
	var dir []byte
	for _, v := range []uint16{1, 1, 0, 6,
		GTModelTypeGeoKey, 0, 1, ModelTypeProjected,
		ProjectedCRSGeoKey, 0, 1, UserDefined,
		ProjMethodGeoKey, 0, 1, 1,
		ProjNatOriginLongGeoKey, TagGeoDoubleParams, 1, 0,
		ProjLinearUnitSizeGeoKey, TagGeoDoubleParams, 1, 1,
		GTCitationGeoKey, TagGeoASCIIParams, 5, 0} {
		dir = le.AppendUint16(dir, v)
	}
	var dbl []byte
	for _, v := range []float64{9, 0.3048} {
		dbl = le.AppendUint64(dbl, math.Float64bits(v))
	}
	f.Add(dir, uint8(0), dbl, uint8(0), []byte("test|\x00"), false)

	f.Fuzz(func(t *testing.T, dir []byte, dirType uint8, dbl []byte, dblType uint8, asc []byte, bigEndian bool) {
		var bo binary.ByteOrder = binary.LittleEndian
		if bigEndian {
			bo = binary.BigEndian
		}
		d := &ifd{tags: map[uint16]*Tag{
			TagGeoKeyDirectory: fuzzTag(TagGeoKeyDirectory, geoKeyDirTypes[int(dirType)%len(geoKeyDirTypes)], bo, dir),
		}}
		if dbl != nil {
			d.tags[TagGeoDoubleParams] = fuzzTag(TagGeoDoubleParams, geoKeyDoubleTypes[int(dblType)%len(geoKeyDoubleTypes)], bo, dbl)
		}
		if asc != nil {
			d.tags[TagGeoASCIIParams] = fuzzTag(TagGeoASCIIParams, TypeASCII, bo, asc)
		}
		k, err := parseGeoKeys(d)
		if err != nil || k == nil {
			return
		}
		prev := -1
		for _, key := range k.Keys() {
			if int(key.ID) <= prev {
				t.Fatalf("keys not ordered by id: %d after %d", key.ID, prev)
			}
			prev = int(key.ID)
			set := 0
			if len(key.Short) > 0 {
				set++
			}
			if len(key.Doubles) > 0 {
				set++
			}
			if key.ASCII != "" {
				set++
			}
			if set > 1 {
				t.Fatalf("key %d has %d value fields set", key.ID, set)
			}
			_ = key.String()
			k.Short(key.ID)
			k.Double(key.ID)
			k.ASCII(key.ID)
		}
		p, err := projectionFromKeys(k)
		if err != nil {
			return
		}
		_ = p.String()
		p.IsGeographic()
		for _, ll := range [][2]float64{{10, 50}, {-179.5, -89}, {0, 0}} {
			x, y, err := p.FromWGS84(ll[0], ll[1])
			if err != nil {
				continue
			}
			if !finite(x) || !finite(y) {
				t.Fatalf("FromWGS84(%v, %v) = (%v, %v) without error (%v)", ll[0], ll[1], x, y, p)
			}
			lon, lat, err := p.ToWGS84(x, y)
			if err == nil && (!finite(lon) || !finite(lat)) {
				t.Fatalf("ToWGS84(%v, %v) = (%v, %v) without error (%v)", x, y, lon, lat, p)
			}
		}
	})
}

// openFuzzSeed opens a seed file from memory with a private cache.
func openFuzzSeed(f *testing.F, data []byte) *Dataset {
	f.Helper()
	ds, err := Open(bg, bytes.NewReader(data), int64(len(data)), WithCache(NewCache(1<<20)))
	if err != nil {
		f.Fatal(err)
	}
	return ds
}

// fieldTypeIndex returns the index of typ in types, or 0.
func fieldTypeIndex(types []FieldType, typ FieldType) uint8 {
	for i, v := range types {
		if v == typ {
			return uint8(i)
		}
	}
	return 0
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
