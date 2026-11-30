package lerc

import (
	"encoding/binary"
	"errors"
	"math"
	"testing"
)

// Hand-made blobs for the tile decoder (readTile) and the data paths before
// it. Each body starts after the header: mask size (0 for all valid), the
// per-depth ranges (v4+), the one-sweep flag and the tiles.

// i16 returns the little-endian encoding of the given int16 values.
func i16(v ...int16) []byte {
	var b []byte
	for _, x := range v {
		b = binary.LittleEndian.AppendUint16(b, uint16(x))
	}
	return b
}

// f32 returns the little-endian encoding of the given float32 values.
func f32(v ...float32) []byte {
	var b []byte
	for _, x := range v {
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(x))
	}
	return b
}

func cat(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

// Tile flag byte: bits 0-1 the tile type, bit 2 diff encoding (v5+), bits
// 6-7 the reduced offset type.
const (
	tileRaw   = 0
	tileStuff = 1
	tileZero  = 2
	tileConst = 3
	tileDiff  = 4
)

func decodeOne(t *testing.T, b []byte) Blob {
	t.Helper()
	blobs, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	return blobs[0]
}

// shortSpec returns a v5 int16 image of 1x2 pixels with the given depth,
// encoded as tiles.
func shortSpec(depth int) spec {
	return spec{version: 5, rows: 1, cols: 2, depth: depth, numValid: 2, mbSize: 8,
		dt: DTShort, maxZErr: 0.5, zMin: 0, zMax: 100}
}

func TestTileDiff(t *testing.T) {
	ranges := i16(0, 0, 100, 100)

	// Depth 1 copies depth 0 (zero tile with diff flag).
	got := decodeOne(t, shortSpec(2).blob(cat(i32(0), ranges, []byte{0},
		[]byte{tileConst}, i16(7), []byte{tileZero | tileDiff})))
	if want := i16(7, 7, 7, 7); string(got.Data) != string(want) {
		t.Errorf("zero diff tile: %v, want %v", got.Data, want)
	}

	// Constant offset added to depth 0, limited by the depth maximum.
	got = decodeOne(t, shortSpec(2).blob(cat(i32(0), i16(0, 0, 100, 60), []byte{0},
		[]byte{tileConst}, i16(40), []byte{tileConst | tileDiff}, i32(30))))
	if want := i16(40, 60, 40, 60); string(got.Data) != string(want) {
		t.Errorf("constant diff tile: %v, want %v", got.Data, want)
	}

	// Diff encoding is not allowed for depth 0 or for raw tiles.
	for _, tiles := range [][]byte{
		{tileZero | tileDiff, tileZero},
		cat([]byte{tileConst}, i16(7), []byte{tileRaw | tileDiff}),
	} {
		if _, err := Decode(shortSpec(2).blob(cat(i32(0), ranges, []byte{0}, tiles))); !errors.Is(err, ErrCorrupt) {
			t.Errorf("tiles %v: got %v", tiles, err)
		}
	}
}

func TestTileDiffFloat(t *testing.T) {
	// For float data the diff offset keeps its float type.
	s := spec{version: 5, rows: 1, cols: 1, depth: 2, numValid: 1, mbSize: 8,
		dt: DTFloat, maxZErr: 0.25, zMin: 0, zMax: 100}
	got := decodeOne(t, s.blob(cat(i32(0), f32(0, 0, 100, 100), []byte{0},
		[]byte{tileConst}, f32(2), []byte{tileConst | tileDiff}, f32(1.5))))
	if want := f32(2, 3.5); string(got.Data) != string(want) {
		t.Errorf("got %v, want %v", got.Data, want)
	}
}

func TestTileMaskedZeroDiff(t *testing.T) {
	// Only the valid pixel copies depth 0; the invalid one stays zero.
	s := shortSpec(2)
	s.numValid = 1
	rle := []byte{1, 0, 0x40, 0x00, 0x80} // pixels 0 1
	got := decodeOne(t, s.blob(cat(i32(int32(len(rle))), rle, i16(0, 0, 100, 100), []byte{0},
		[]byte{tileConst}, i16(7), []byte{tileZero | tileDiff})))
	if want := i16(0, 0, 7, 7); string(got.Data) != string(want) {
		t.Errorf("got %v, want %v", got.Data, want)
	}
}

func TestTileStuffedMax(t *testing.T) {
	// A single depth is limited by the header maximum, not by the range of
	// depth 0, which only matters for depth > 1.
	s := spec{version: 5, rows: 1, cols: 6, depth: 1, numValid: 6, mbSize: 8,
		dt: DTShort, maxZErr: 1, zMin: 0, zMax: 100}
	// Offset 50, then six 1 bit values (1 byte count, LSB first) of 1.
	stuffed := []byte{2<<6 | 1, 6, 0x3F}
	got := decodeOne(t, s.blob(cat(i32(0), i16(0, 10), []byte{0}, []byte{tileStuff}, i16(50), stuffed)))
	if want := i16(52, 52, 52, 52, 52, 52); string(got.Data) != string(want) {
		t.Errorf("got %v, want %v", got.Data, want)
	}
	// The values of a depth > 1 are limited by that depth's maximum.
	s.cols, s.numValid, s.depth = 3, 3, 2
	stuffed = []byte{2<<6 | 1, 3, 0x07}
	got = decodeOne(t, s.blob(cat(i32(0), i16(0, 0, 51, 100), []byte{0},
		[]byte{tileStuff}, i16(50), stuffed, []byte{tileStuff}, i16(50), stuffed)))
	if want := i16(51, 52, 51, 52, 51, 52); string(got.Data) != string(want) {
		t.Errorf("depth 2: got %v, want %v", got.Data, want)
	}
}

func TestTileValueCount(t *testing.T) {
	// 2x2 pixels in 1x1 tiles; the last tile (row 1, column 1) holds one
	// bit stuffed value. More values than pixels are rejected.
	s := spec{version: 5, rows: 2, cols: 2, depth: 1, numValid: 4, mbSize: 1,
		dt: DTShort, maxZErr: 1, zMin: 0, zMax: 100}
	blob := func(n byte) []byte {
		return s.blob(cat(i32(0), i16(0, 100), []byte{0},
			[]byte{tileZero, tileZero, tileZero, tileStuff}, i16(10), []byte{2<<6 | 1, n, 0x03}))
	}
	got := decodeOne(t, blob(1))
	if want := i16(0, 0, 0, 12); string(got.Data) != string(want) {
		t.Errorf("got %v, want %v", got.Data, want)
	}
	if _, err := Decode(blob(2)); !errors.Is(err, ErrCorrupt) {
		t.Errorf("two values for one pixel: got %v", err)
	}
}

func TestDataTypeUsed(t *testing.T) {
	cases := []struct {
		dt, want DataType
		tc       int
		ok       bool
	}{
		{DTShort, DTChar, 2, true},
		{DTShort, 0, 3, false},
		{DTInt, DTChar, 4, true},
		{DTUInt, DTByte, 2, true},
		{DTUInt, 0, 3, false},
		{DTDouble, DTDouble, 0, true},
		{DTDouble, DTShort, 3, true},
		{DTDouble, DTChar, 4, true},
		{DTDouble, 0, 5, false},
		{DTFloat, DTByte, 2, true},
	}
	for _, c := range cases {
		got, ok := dataTypeUsed(c.dt, c.tc)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("dataTypeUsed(%v, %d) = %v %v, want %v %v", c.dt, c.tc, got, ok, c.want, c.ok)
		}
	}
}

func TestRanges(t *testing.T) {
	// Equal per-depth ranges make the image constant per depth.
	s := shortSpec(2)
	got := decodeOne(t, s.blob(cat(i32(0), i16(3, 4, 3, 4))))
	if want := i16(3, 4, 3, 4); string(got.Data) != string(want) {
		t.Errorf("constant depths: %v, want %v", got.Data, want)
	}
	// A single depth with equal range is filled with the header minimum.
	s = shortSpec(1)
	s.zMin, s.zMax = 1, 2
	got = decodeOne(t, s.blob(cat(i32(0), i16(9, 9))))
	if want := i16(1, 1); string(got.Data) != string(want) {
		t.Errorf("constant single depth: %v, want %v", got.Data, want)
	}
	// Truncated ranges.
	if _, err := Decode(shortSpec(2).blob(cat(i32(0), i16(3, 4, 3)))); !errors.Is(err, ErrCorrupt) {
		t.Errorf("truncated ranges: got %v", err)
	}
}

func TestNoDataRemapMasked(t *testing.T) {
	// The temporary noData value 0 is remapped in valid pixels only.
	s := shortSpec(2)
	s.version, s.numValid, s.zMin, s.zMax = 6, 1, 3, 3
	s.passNoData, s.noData, s.noDataOrig = true, 0, 7
	rle := []byte{1, 0, 0x40, 0x00, 0x80} // pixels 0 1
	got := decodeOne(t, s.blob(cat(i32(int32(len(rle))), rle)))
	if want := i16(0, 0, 3, 3); string(got.Data) != string(want) {
		t.Errorf("got %v, want %v", got.Data, want)
	}
}

func TestOneSweep(t *testing.T) {
	s := spec{version: 3, rows: 2, cols: 3, depth: 1, numValid: 6, mbSize: 8,
		dt: DTByte, maxZErr: 0, zMin: 0, zMax: 9}
	data := []byte{1, 2, 3, 4, 5, 6}
	got := decodeOne(t, s.blob(cat(i32(0), []byte{1}, data)))
	if string(got.Data) != string(data) {
		t.Errorf("got %v", got.Data)
	}
	if _, err := Decode(s.blob(cat(i32(0), []byte{1}, data[:5]))); !errors.Is(err, ErrCorrupt) {
		t.Errorf("truncated: got %v", err)
	}
	// Depth 2 needs two bytes per pixel.
	s.version, s.depth = 4, 2
	data = append(data, data...)
	got = decodeOne(t, s.blob(cat(i32(0), []byte{0, 0, 9, 9}, []byte{1}, data)))
	if string(got.Data) != string(data) {
		t.Errorf("depth 2: got %v", got.Data)
	}
	if _, err := Decode(s.blob(cat(i32(0), []byte{0, 0, 9, 9}, []byte{1}, data[:11]))); !errors.Is(err, ErrCorrupt) {
		t.Errorf("depth 2 truncated: got %v", err)
	}
}

func TestMinF(t *testing.T) {
	// std::min semantics: z unless zMax < z, so -0 stays -0 for zMax 0.
	if z := minF(math.Copysign(0, -1), 0); !math.Signbit(z) {
		t.Errorf("minF(-0, 0) = %v", z)
	}
	if z := minF(3, 2); z != 2 {
		t.Errorf("minF(3, 2) = %v", z)
	}
	if z := minF(math.NaN(), 2); !math.IsNaN(z) {
		t.Errorf("minF(NaN, 2) = %v", z)
	}
}

func TestDecodeUInt(t *testing.T) {
	for _, nb := range []int{1, 2, 4} {
		b := []byte{1, 2, 3, 4}[:nb]
		if _, rest, ok := decodeUInt(b, nb); !ok || len(rest) != 0 {
			t.Errorf("%d bytes: ok %v, rest %v", nb, ok, rest)
		}
		if _, _, ok := decodeUInt(b[:nb-1], nb); ok {
			t.Errorf("%d bytes from %d", nb, nb-1)
		}
	}
	if _, _, ok := decodeUInt([]byte{1, 2, 3}, 3); ok {
		t.Error("3 byte integer accepted")
	}
}
