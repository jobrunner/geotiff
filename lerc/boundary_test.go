package lerc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
)

// The tests in this file construct small blobs by hand to check the decoder
// at the exact limits of its validity checks, which the reference blobs do
// not reach.

// spec describes the header of a hand-made blob.
type spec struct {
	version, rows, cols, depth, numValid, mbSize, blobsMore int
	dt                                                      DataType
	passNoData                                              bool
	maxZErr, zMin, zMax, noData, noDataOrig                 float64
	blobSize                                                int // 0: actual length
}

// newSpec returns a valid all-valid single-band byte image with constant
// value 5.
func newSpec(version, rows, cols int) spec {
	return spec{version: version, rows: rows, cols: cols, depth: 1, numValid: rows * cols,
		mbSize: 8, dt: DTByte, maxZErr: 0.5, zMin: 5, zMax: 5}
}

// header returns the encoded header of s with the given blob size.
func (s spec) header(blobSize int) []byte {
	b := []byte(fileKey)
	b = binary.LittleEndian.AppendUint32(b, uint32(s.version))
	if s.version >= 3 {
		b = binary.LittleEndian.AppendUint32(b, 0) // checksum, set by blob
	}
	ints := []int{s.rows, s.cols}
	if s.version >= 4 {
		ints = append(ints, s.depth)
	}
	ints = append(ints, s.numValid, s.mbSize, blobSize, int(s.dt))
	if s.version >= 6 {
		ints = append(ints, s.blobsMore)
	}
	for _, v := range ints {
		b = binary.LittleEndian.AppendUint32(b, uint32(int32(v)))
	}
	dbls := []float64{s.maxZErr, s.zMin, s.zMax}
	if s.version >= 6 {
		var pass byte
		if s.passNoData {
			pass = 1
		}
		b = append(b, pass, 0, 0, 0)
		dbls = append(dbls, s.noData, s.noDataOrig)
	}
	for _, v := range dbls {
		b = binary.LittleEndian.AppendUint64(b, math.Float64bits(v))
	}
	return b
}

// blob returns the header of s followed by body, with blob size and
// checksum filled in.
func (s spec) blob(body []byte) []byte {
	n := len(s.header(0)) + len(body)
	size := s.blobSize
	if size == 0 {
		size = n
	}
	b := append(s.header(size), body...)
	if s.version >= 3 {
		const off = len(fileKey) + 4
		binary.LittleEndian.PutUint32(b[off:], fletcher32(b[off+4:]))
	}
	return b
}

// i32 returns the little-endian encoding of the given int32 values.
func i32(v ...int32) []byte {
	var b []byte
	for _, x := range v {
		b = binary.LittleEndian.AppendUint32(b, uint32(x))
	}
	return b
}

func TestHeaderLimits(t *testing.T) {
	ok := func(name string, s spec) {
		t.Helper()
		hdr := s.header(0)
		if s.blobSize == 0 {
			s.blobSize = len(hdr)
		}
		// The header alone, without mask or data, must parse.
		if _, err := readHeader(s.header(s.blobSize)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := func(name string, s spec) {
		t.Helper()
		if s.blobSize == 0 {
			s.blobSize = len(s.header(0))
		}
		if _, err := readHeader(s.header(s.blobSize)); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: got %v, want ErrCorrupt", name, err)
		}
	}
	mod := func(f func(*spec)) spec {
		s := newSpec(6, 2, 3)
		f(&s)
		return s
	}

	for v := 1; v <= currentVersion; v++ {
		ok("version", newSpec(v, 2, 3))
	}
	bad("zero rows", mod(func(s *spec) { s.rows, s.numValid = 0, 0 }))
	bad("zero cols", mod(func(s *spec) { s.cols, s.numValid = 0, 0 }))
	bad("zero depth", mod(func(s *spec) { s.depth = 0 }))
	ok("no valid pixel", mod(func(s *spec) { s.numValid = 0 }))
	bad("negative valid count", mod(func(s *spec) { s.numValid = -1 }))
	bad("too many valid pixels", mod(func(s *spec) { s.numValid = 7 }))
	bad("micro block size 0", mod(func(s *spec) { s.mbSize = 0 }))
	ok("micro block size 32", mod(func(s *spec) { s.mbSize = 32 }))
	bad("micro block size 33", mod(func(s *spec) { s.mbSize = 33 }))
	ok("first data type", mod(func(s *spec) { s.dt = DTChar }))
	ok("last data type", mod(func(s *spec) { s.dt = DTDouble }))
	bad("data type -1", mod(func(s *spec) { s.dt = -1 }))
	bad("data type 8", mod(func(s *spec) { s.dt = 8 }))
	bad("negative blob count", mod(func(s *spec) { s.blobsMore = -1 }))
	bad("blob size one byte short", mod(func(s *spec) { s.blobSize = len(s.header(0)) - 1 }))

	// Size limits: the largest accepted image is MaxInt32 bytes.
	ok("MaxInt32 pixels", mod(func(s *spec) { s.rows, s.cols, s.numValid = 1, math.MaxInt32, 0 }))
	bad("MaxInt32+1 pixels", mod(func(s *spec) { s.rows, s.cols, s.numValid = 2, 1<<30, 0 }))
	ok("MaxInt32 depth", mod(func(s *spec) { s.rows, s.cols, s.depth, s.numValid = 1, 1, math.MaxInt32, 0 }))
	bad("pixels times depth too large", mod(func(s *spec) {
		s.rows, s.cols, s.depth, s.numValid = 40000, 40000, 2, 0
	}))
	bad("pixels times sample size too large", mod(func(s *spec) {
		s.rows, s.cols, s.dt, s.numValid = 1, math.MaxInt32, DTShort, 0
	}))

	// Truncated headers. A header cut after its version reports the version
	// first, so a future version is recognised from 10 bytes.
	if _, err := readHeader(i32Prefix(7)); !errors.Is(err, ErrUnsupported) {
		t.Errorf("future version in a 10 byte header: got %v", err)
	}
	full := newSpec(6, 2, 3).header(0)
	if _, err := readHeader(full[:len(full)-1]); !errors.Is(err, ErrCorrupt) {
		t.Errorf("header one byte short: got %v", err)
	}
}

// i32Prefix returns the file key followed by the given version.
func i32Prefix(version int32) []byte {
	return append([]byte(fileKey), i32(version)...)
}

func TestGetInfoMaskSize(t *testing.T) {
	s := newSpec(6, 2, 3)
	b := s.blob(i32(0))
	if _, err := GetInfo(b); err != nil {
		t.Fatal(err)
	}
	if _, err := GetInfo(b[:len(b)-1]); !errors.Is(err, ErrCorrupt) {
		t.Errorf("missing mask size: got %v", err)
	}
	if _, err := GetInfo(s.blob(i32(-1))); !errors.Is(err, ErrCorrupt) {
		t.Errorf("negative mask size: got %v", err)
	}
}

func TestConstantBlob(t *testing.T) {
	for v := 1; v <= currentVersion; v++ {
		blobs, err := Decode(newSpec(v, 2, 3).blob(i32(0)))
		if err != nil {
			t.Fatalf("v%d: %v", v, err)
		}
		if len(blobs) != 1 || string(blobs[0].Data) != "\x05\x05\x05\x05\x05\x05" || blobs[0].Mask != nil {
			t.Errorf("v%d: got %+v", v, blobs)
		}
	}
}

func TestChecksumFromVersion3(t *testing.T) {
	for v := 1; v <= currentVersion; v++ {
		b := newSpec(v, 2, 3).blob(i32(0))
		b[len(b)-4] ^= 1 // mask size 1 for an all-valid image
		_, err := Decode(b)
		want := ErrCorrupt
		if v >= 3 {
			want = ErrChecksum
		}
		if !errors.Is(err, want) {
			t.Errorf("v%d: got %v, want %v", v, err, want)
		}
	}
}

func TestNoDataDepth(t *testing.T) {
	// Depth 1 keeps the value 9: noData mapping is for depth > 1 only.
	s := newSpec(6, 2, 3)
	s.passNoData, s.noData, s.noDataOrig, s.zMin, s.zMax = true, 9, 7, 9, 9
	blobs, err := Decode(s.blob(i32(0)))
	if err != nil {
		t.Fatal(err)
	}
	if blobs[0].HasNoData || string(blobs[0].Data) != strings.Repeat("\x09", 6) {
		t.Errorf("depth 1: noData %v, data %v", blobs[0].HasNoData, blobs[0].Data)
	}
	s.depth = 2
	blobs, err = Decode(s.blob(i32(0)))
	if err != nil {
		t.Fatal(err)
	}
	if !blobs[0].HasNoData || blobs[0].NoData != 7 {
		t.Errorf("depth 2: noData %v %v, want true 7", blobs[0].HasNoData, blobs[0].NoData)
	}
	// The encoder's temporary noData value 9 is mapped back to 7.
	if string(blobs[0].Data) != strings.Repeat("\x07", 12) {
		t.Errorf("depth 2: data %v", blobs[0].Data)
	}
}

func TestMultiBlobErrors(t *testing.T) {
	one := newSpec(5, 2, 3).blob(i32(0))

	// An error in the first blob has no blob prefix, one in a later blob has.
	bad := newSpec(5, 2, 3).blob(i32(1))
	_, err := Decode(bad)
	if err == nil || strings.Contains(err.Error(), "blob 0") {
		t.Errorf("first blob: got %v", err)
	}
	_, err = Decode(append(append([]byte(nil), one...), bad...))
	if err == nil || !strings.Contains(err.Error(), "blob 1: ") {
		t.Errorf("second blob: got %v", err)
	}
	_, err = Decode(append(append([]byte(nil), one...), one[:20]...))
	if err == nil || !strings.Contains(err.Error(), "blob 1: ") {
		t.Errorf("truncated second header: got %v", err)
	}

	_, err = Decode(i32Prefix(7))
	if err == nil || strings.Contains(err.Error(), "blob 0") {
		t.Errorf("first header: got %v", err)
	}

	// The truncation message reports the bytes needed and available.
	_, err = Decode(append(append([]byte(nil), one...), one[:len(one)-1]...))
	if want := fmt.Sprintf("blob 1: truncated (need %d bytes, have %d)", len(one), len(one)-1); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("truncated blob: got %v, want %q", err, want)
	}

	// v6 announces further blobs.
	s := newSpec(6, 2, 3)
	s.blobsMore = 1
	_, err = Decode(s.blob(i32(0)))
	if want := "blob 0: 1 more blobs announced"; !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), want) {
		t.Errorf("missing announced blob: got %v, want %q", err, want)
	}
	s2 := newSpec(6, 2, 3)
	blobs, err := Decode(append(s.blob(i32(0)), s2.blob(i32(0))...))
	if err != nil || len(blobs) != 2 {
		t.Errorf("announced blob: got %d blobs, %v", len(blobs), err)
	}
}

func TestMaskAtEndOfBlob(t *testing.T) {
	// One of two pixels valid; the constant image needs no data after the
	// mask, so the mask ends exactly at the end of the blob.
	s := newSpec(6, 1, 2)
	s.numValid = 1
	rle := []byte{1, 0, 0x80, 0x00, 0x80} // literal run of 1 byte, end marker
	body := append(i32(int32(len(rle))), rle...)
	blobs, err := Decode(s.blob(body))
	if err != nil {
		t.Fatal(err)
	}
	if string(blobs[0].Mask) != "\x01\x00" || string(blobs[0].Data) != "\x05\x00" {
		t.Errorf("mask %v data %v", blobs[0].Mask, blobs[0].Data)
	}
}

func TestRLEMask(t *testing.T) {
	cases := []struct {
		name string
		src  []byte
		n    int
		want string // one character per pixel, "" for an error
	}{
		{"end marker only", []byte{0x00, 0x80}, 3, "000"},
		{"literal 9 pixels", []byte{2, 0, 0xA5, 0x80, 0x00, 0x80}, 9, "101001011"},
		{"repeat run", []byte{0xFE, 0xFF, 0xF0, 0x00, 0x80}, 12, "111100001111"},
		{"empty repeat run", []byte{0, 0, 0xAA, 0x00, 0x80}, 3, "000"},
		{"empty repeat run without value", []byte{0, 0, 0x00, 0x80}, 3, ""},
		{"too short", []byte{0x00}, 3, ""},
		{"run beyond mask", []byte{2, 0, 1, 2, 0x00, 0x80}, 8, ""},
		{"run beyond source", []byte{3, 0, 1, 2, 0x00, 0x80}, 24, ""},
	}
	for _, c := range cases {
		mask := make([]byte, c.n)
		err := rleDecodeMask(c.src, mask)
		if c.want == "" {
			if err == nil {
				t.Errorf("%s: no error", c.name)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		var got strings.Builder
		for _, m := range mask {
			got.WriteByte('0' + m)
		}
		if got.String() != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got.String(), c.want)
		}
	}
}
