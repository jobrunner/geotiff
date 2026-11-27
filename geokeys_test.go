package geotiff

import (
	"encoding/binary"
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
