package geotiff

import (
	"encoding/binary"
	"math"
	"testing"
)

// TestHalfToFloat32 checks the conversion of IEEE half floats, including
// subnormals, which are normalised into float32.
func TestHalfToFloat32(t *testing.T) {
	for _, c := range []struct {
		h    uint16
		want float64
	}{
		{0x0000, 0},
		{0x0001, math.Ldexp(1, -24)},        // smallest subnormal
		{0x03ff, 1023 * math.Ldexp(1, -24)}, // largest subnormal
		{0x8200, -512 * math.Ldexp(1, -24)},
		{0x0400, math.Ldexp(1, -14)}, // smallest normal
		{0x3c00, 1},
		{0xc000, -2},
		{0x7c00, math.Inf(1)},
	} {
		if got := float64(halfToFloat32(c.h)); got != c.want {
			t.Errorf("halfToFloat32(%#04x) = %v, want %v", c.h, got, c.want)
		}
	}
	if got := halfToFloat32(0x8000); got != 0 || !math.Signbit(float64(got)) {
		t.Errorf("halfToFloat32(0x8000) = %v, want -0", got)
	}
	if got := halfToFloat32(0x7e00); !math.IsNaN(float64(got)) {
		t.Errorf("halfToFloat32(0x7e00) = %v, want NaN", got)
	}
}

// TestFloat24ToFloat32 checks the conversion of 24-bit floats (exponent
// bias 63, 16 mantissa bits), including subnormals.
func TestFloat24ToFloat32(t *testing.T) {
	for _, c := range []struct {
		v    uint32
		want float64
	}{
		{0x000000, 0},
		{0x000001, math.Ldexp(1, -78)},         // smallest subnormal
		{0x00ffff, 65535 * math.Ldexp(1, -78)}, // largest subnormal
		{0x800100, -256 * math.Ldexp(1, -78)},
		{0x010000, math.Ldexp(1, -62)}, // smallest normal
		{0x3f0000, 1},
		{0xc00000, -2},
		{0x3f8000, 1.5},
		{0x7f0000, math.Inf(1)},
	} {
		if got := float64(float24ToFloat32(c.v)); got != c.want {
			t.Errorf("float24ToFloat32(%#06x) = %v, want %v", c.v, got, c.want)
		}
	}
	if got := float24ToFloat32(0x7f0001); !math.IsNaN(float64(got)) {
		t.Errorf("float24ToFloat32(0x7f0001) = %v, want NaN", got)
	}
}

// TestFloat24Raster reads an uncompressed 24-bit float image and checks
// every sample.
func TestFloat24Raster(t *testing.T) {
	vals := []uint32{0x3f0000, 0xc00000, 0x3f8000, 0x000001}
	var strip []byte
	for _, v := range vals {
		strip = append(strip, byte(v), byte(v>>8), byte(v>>16))
	}
	file := predictorTIFF(binary.LittleEndian, 4, 1, 1, 24, SampleFormatIEEEFP, PredictorNone, 1, [][]byte{strip})
	r, err := openBuilt(t, file).ReadWindow(bg, Window{Width: 4, Height: 1})
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range vals {
		if got, want := r.At(i, 0, 0), float64(float24ToFloat32(v)); got != want {
			t.Errorf("sample %d = %v, want %v", i, got, want)
		}
	}
}

// TestDataTypeClasses checks String, IsComplex and IsFloat of every data
// type and of values outside the list.
func TestDataTypeClasses(t *testing.T) {
	names := []string{"Unknown", "Uint8", "Int8", "Uint16", "Int16", "Uint32", "Int32",
		"Uint64", "Int64", "Float32", "Float64", "CInt16", "CInt32", "CFloat32", "CFloat64"}
	for d := Unknown; d <= CFloat64; d++ {
		if got := d.String(); got != names[d] {
			t.Errorf("DataType(%d).String() = %q, want %q", int(d), got, names[d])
		}
		if got, want := d.IsComplex(), d >= CInt16; got != want {
			t.Errorf("%v.IsComplex() = %v", d, got)
		}
		if got, want := d.IsFloat(), d == Float32 || d == Float64 || d == CFloat32 || d == CFloat64; got != want {
			t.Errorf("%v.IsFloat() = %v", d, got)
		}
	}
	for _, d := range []DataType{-1, CFloat64 + 1} {
		if got := d.String(); got != "Unknown" {
			t.Errorf("DataType(%d).String() = %q, want Unknown", int(d), got)
		}
	}
}

// TestSampleFloat64Complex reads the real part of the third sample of each
// complex type.
func TestSampleFloat64Complex(t *testing.T) {
	le := binary.LittleEndian
	for _, c := range []struct {
		dt  DataType
		put func(b []byte, i int, v float64)
	}{
		{CInt16, func(b []byte, i int, v float64) { le.PutUint16(b[4*i:], uint16(int16(v))) }},
		{CInt32, func(b []byte, i int, v float64) { le.PutUint32(b[8*i:], uint32(int32(v))) }},
		{CFloat32, func(b []byte, i int, v float64) { le.PutUint32(b[8*i:], math.Float32bits(float32(v))) }},
		{CFloat64, func(b []byte, i int, v float64) { le.PutUint64(b[16*i:], math.Float64bits(v)) }},
	} {
		buf := make([]byte, 4*c.dt.Size())
		for i := range 4 {
			c.put(buf, i, float64(-10*(i+1)))
		}
		if got := sampleFloat64(buf, c.dt, 2); got != -30 {
			t.Errorf("%v: sample 2 = %v, want -30", c.dt, got)
		}
	}
}
