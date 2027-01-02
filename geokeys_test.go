package geotiff

import (
	"encoding/binary"
	"math"
	"testing"
)

// geoKeyIFD builds an IFD holding only a GeoKeyDirectory tag of the given
// type with the given values.
func geoKeyIFD(typ FieldType, vals ...int) *ifd {
	b := make([]byte, 2*len(vals))
	for i, v := range vals {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(v)) // negative values wrap like int16
	}
	t := &Tag{ID: TagGeoKeyDirectory, Type: typ, Count: uint64(len(vals)), bo: binary.LittleEndian, data: b}
	return &ifd{tags: map[uint16]*Tag{TagGeoKeyDirectory: t}}
}

// TestGeoKeysHostileDirectory feeds directories whose entries point outside
// the directory, including negative values from signed tag types.
func TestGeoKeysHostileDirectory(t *testing.T) {
	cases := map[string]*ifd{
		// key 1024 stored in the directory itself at offset -1 (SSHORT)
		"negative offset": geoKeyIFD(TypeSShort, 1, 1, 0, 1, 1024, int(TagGeoKeyDirectory), 1, -1),
		// negative count
		"negative count": geoKeyIFD(TypeSShort, 1, 1, 0, 1, 1024, int(TagGeoKeyDirectory), -5, 4),
		// negative number of keys
		"negative key count": geoKeyIFD(TypeSShort, 1, 1, 0, -1),
		// offset beyond the directory
		"offset past end": geoKeyIFD(TypeShort, 1, 1, 0, 1, 1024, int(TagGeoKeyDirectory), 1, 1000),
	}
	for name, d := range cases {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panic: %v", r)
				}
			}()
			k, _ := parseGeoKeys(d)
			if k != nil {
				if key, ok := k.Key(1024); ok && len(key.Short) > 0 {
					t.Fatalf("out-of-range key value accepted: %v", key)
				}
			}
		})
	}
}

// TestGeoKeyAccessors checks String, Keys and the typed accessors, also on
// a nil GeoKeys.
func TestGeoKeyAccessors(t *testing.T) {
	for _, c := range []struct {
		k    GeoKey
		want string
	}{
		{GeoKey{ID: GTCitationGeoKey, ASCII: "WGS 84"}, `GTCitationGeoKey: "WGS 84"`},
		{GeoKey{ID: ProjFalseEastingGeoKey, Doubles: []float64{1.5}}, "ProjFalseEastingGeoKey: [1.5]"},
		{GeoKey{ID: 60000, Short: []uint16{5}}, "GeoKey60000: [5]"},
	} {
		if got := c.k.String(); got != c.want {
			t.Errorf("String() = %q, want %q", got, c.want)
		}
	}

	var none *GeoKeys
	if none.Keys() != nil {
		t.Error("Keys of nil GeoKeys is not nil")
	}
	if _, ok := none.ASCII(GTCitationGeoKey); ok {
		t.Error("ASCII of nil GeoKeys reports a value")
	}

	k := &GeoKeys{keys: map[uint16]GeoKey{
		GTCitationGeoKey:       {ID: GTCitationGeoKey, ASCII: "WGS 84"},
		GeodeticCitationGeoKey: {ID: GeodeticCitationGeoKey, ASCII: ""},
		GTModelTypeGeoKey:      {ID: GTModelTypeGeoKey, Short: []uint16{2}},
	}}
	keys := k.Keys()
	if len(keys) != 3 || keys[0].ID != GTModelTypeGeoKey || keys[1].ID != GTCitationGeoKey || keys[2].ID != GeodeticCitationGeoKey {
		t.Errorf("Keys() = %v, want ordered by id", keys)
	}
	if s, ok := k.ASCII(GTCitationGeoKey); !ok || s != "WGS 84" {
		t.Errorf("ASCII(GTCitationGeoKey) = %q, %v", s, ok)
	}
	if _, ok := k.ASCII(GeodeticCitationGeoKey); ok {
		t.Error("ASCII of an empty value reports a value")
	}
	if _, ok := k.ASCII(GTModelTypeGeoKey); ok {
		t.Error("ASCII of a SHORT key reports a value")
	}
}

// TestGeoKeysBounds parses a directory whose values lie exactly at the
// bounds of the directory, GeoDoubleParams and GeoAsciiParams, and just
// beyond them.
func TestGeoKeysBounds(t *testing.T) {
	d := geoKeyIFD(TypeShort,
		1, 1, 0, 8,
		1024, 0, 1, 2, // SHORT in the entry
		3072, int(TagGeoKeyDirectory), 2, 36, // the last two values of the directory
		3073, int(TagGeoDoubleParams), 2, 0, // all doubles
		3074, int(TagGeoDoubleParams), 2, 1, // one double beyond the end: dropped
		3075, int(TagGeoASCIIParams), 4, 0, // "WGS|"
		3076, int(TagGeoASCIIParams), 3, 7, // at the end of the ASCII value: empty
		3077, int(TagGeoKeyDirectory), 5, 36, // beyond the directory: no values
		3078, int(TagGeoASCIIParams), 1, 8, // beyond the ASCII value: dropped
		7, 65535)
	var dbl []byte
	for _, v := range []float64{1.5, 2.5} {
		dbl = binary.LittleEndian.AppendUint64(dbl, math.Float64bits(v))
	}
	d.tags[TagGeoDoubleParams] = &Tag{ID: TagGeoDoubleParams, Type: TypeDouble, Count: 2, bo: binary.LittleEndian, data: dbl}
	d.tags[TagGeoASCIIParams] = &Tag{ID: TagGeoASCIIParams, Type: TypeASCII, Count: 7, bo: binary.LittleEndian, data: []byte("WGS|84|")}
	k, err := parseGeoKeys(d)
	if err != nil {
		t.Fatal(err)
	}
	want := map[uint16]string{
		1024: "GTModelTypeGeoKey: [2]",
		3072: "ProjectedCRSGeoKey: [7 65535]",
		3073: "ProjectedCitationGeoKey: [1.5 2.5]",
		3075: `ProjMethodGeoKey: "WGS"`,
		3076: "ProjLinearUnitsGeoKey: []",
		3077: "ProjLinearUnitSizeGeoKey: []",
	}
	keys := k.Keys()
	if len(keys) != len(want) {
		t.Fatalf("keys %v, want %d keys", keys, len(want))
	}
	for _, key := range keys {
		if got := key.String(); got != want[key.ID] {
			t.Errorf("key %d = %q, want %q", key.ID, got, want[key.ID])
		}
	}
	if s, ok := k.ASCII(3076); ok || s != "" {
		t.Errorf("ASCII(3076) = %q, %v, want no value", s, ok)
	}

	// A NumberOfKeys that overstates the directory, with a truncated last
	// entry, and one that understates it.
	for _, c := range []struct {
		d    *ifd
		want int
	}{
		{geoKeyIFD(TypeShort, 1, 1, 0, 3, 1024, 0, 1, 2, 1025, 0, 1, 1, 3000, 0, 1), 2},
		{geoKeyIFD(TypeShort, 1, 1, 0, 1, 1024, 0, 1, 2, 1025, 0, 1, 1), 1},
		{geoKeyIFD(TypeShort, 1, 1, 0, 0), 0},
	} {
		k, err := parseGeoKeys(c.d)
		if err != nil || k == nil || len(k.Keys()) != c.want {
			t.Errorf("parseGeoKeys = %v, %v, want %d keys", k, err, c.want)
		}
	}
}
