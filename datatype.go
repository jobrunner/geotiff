// Copyright 2026 Jo Brunner
// SPDX-License-Identifier: Apache-2.0
//
// float24ToFloat32 follows GDAL's port/cpl_float.cpp (CPLTripleToFloat),
// Copyright (c) 2002, Industrial Light & Magic, a division of Lucas Digital
// Ltd. LLC. Used under the BSD-3-Clause license, see LICENSES/GDAL.txt.

package geotiff

import (
	"encoding/binary"
	"math"
)

// DataType is the in-memory type of decoded samples. Samples with bit depths
// that are not a power of two are widened to the next larger type (for
// example 1-, 4- or 12-bit samples become Uint8 or Uint16), and 16- and 24-bit
// floats are widened to Float32.
type DataType int

// Supported sample data types.
const (
	Unknown DataType = iota
	Uint8
	Int8
	Uint16
	Int16
	Uint32
	Int32
	Uint64
	Int64
	Float32
	Float64
	// Complex types store the real and imaginary part as consecutive values
	// of the component type.
	CInt16
	CInt32
	CFloat32
	CFloat64
)

var dataTypeNames = [...]string{"Unknown", "Uint8", "Int8", "Uint16", "Int16", "Uint32", "Int32",
	"Uint64", "Int64", "Float32", "Float64", "CInt16", "CInt32", "CFloat32", "CFloat64"}

// String returns the name of the data type, for example "Uint16".
func (d DataType) String() string {
	if d < 0 || int(d) >= len(dataTypeNames) {
		return "Unknown"
	}
	return dataTypeNames[d]
}

// Size returns the size in bytes of one sample.
func (d DataType) Size() int {
	switch d {
	case Uint8, Int8:
		return 1
	case Uint16, Int16:
		return 2
	case Uint32, Int32, Float32, CInt16:
		return 4
	case Uint64, Int64, Float64, CInt32, CFloat32:
		return 8
	case CFloat64:
		return 16
	}
	return 0
}

// IsComplex reports whether d is a complex type.
func (d DataType) IsComplex() bool { return d >= CInt16 }

// IsFloat reports whether d is a floating-point type (real or complex).
func (d DataType) IsFloat() bool {
	return d == Float32 || d == Float64 || d == CFloat32 || d == CFloat64
}

// componentType returns the type of one complex component, or d itself.
func (d DataType) componentType() DataType {
	switch d {
	case CInt16:
		return Int16
	case CInt32:
		return Int32
	case CFloat32:
		return Float32
	case CFloat64:
		return Float64
	}
	return d
}

// dataTypeFor maps TIFF sample format and bit depth to a storage type.
func dataTypeFor(format uint16, bits int) DataType {
	switch format {
	case SampleFormatUint, SampleFormatVoid, 0:
		switch {
		case bits <= 0:
			return Unknown
		case bits <= 8:
			return Uint8
		case bits <= 16:
			return Uint16
		case bits <= 32:
			return Uint32
		case bits <= 64:
			return Uint64
		}
	case SampleFormatInt:
		switch {
		case bits <= 0:
			return Unknown
		case bits <= 8:
			return Int8
		case bits <= 16:
			return Int16
		case bits <= 32:
			return Int32
		case bits <= 64:
			return Int64
		}
	case SampleFormatIEEEFP:
		switch bits {
		case 16, 24, 32:
			return Float32
		case 64:
			return Float64
		}
	case SampleFormatComplexInt:
		switch bits {
		case 32:
			return CInt16
		case 64:
			return CInt32
		}
	case SampleFormatComplexIEEEFP:
		switch bits {
		case 32, 64: // 32: pairs of half floats, widened
			return CFloat32
		case 128:
			return CFloat64
		}
	}
	return Unknown
}

// le is the byte order of decoded block buffers.
var le = binary.LittleEndian

// sampleFloat64 reads sample i (in units of the data type) from a decoded
// little-endian buffer. For complex types the real part is returned.
func sampleFloat64(buf []byte, dt DataType, i int) float64 {
	switch dt {
	case Uint8:
		return float64(buf[i])
	case Int8:
		return float64(int8(buf[i]))
	case Uint16:
		return float64(le.Uint16(buf[2*i:]))
	case Int16:
		return float64(int16(le.Uint16(buf[2*i:])))
	case Uint32:
		return float64(le.Uint32(buf[4*i:]))
	case Int32:
		return float64(int32(le.Uint32(buf[4*i:])))
	case Uint64:
		return float64(le.Uint64(buf[8*i:]))
	case Int64:
		return float64(int64(le.Uint64(buf[8*i:])))
	case Float32:
		return float64(math.Float32frombits(le.Uint32(buf[4*i:])))
	case Float64:
		return math.Float64frombits(le.Uint64(buf[8*i:]))
	case CInt16:
		return float64(int16(le.Uint16(buf[4*i:])))
	case CInt32:
		return float64(int32(le.Uint32(buf[8*i:])))
	case CFloat32:
		return float64(math.Float32frombits(le.Uint32(buf[8*i:])))
	case CFloat64:
		return math.Float64frombits(le.Uint64(buf[16*i:]))
	}
	return math.NaN()
}

// sampleComplex reads complex sample i; for real types the imaginary part is 0.
func sampleComplex(buf []byte, dt DataType, i int) complex128 {
	switch dt {
	case CInt16:
		return complex(float64(int16(le.Uint16(buf[4*i:]))), float64(int16(le.Uint16(buf[4*i+2:]))))
	case CInt32:
		return complex(float64(int32(le.Uint32(buf[8*i:]))), float64(int32(le.Uint32(buf[8*i+4:]))))
	case CFloat32:
		return complex(float64(math.Float32frombits(le.Uint32(buf[8*i:]))), float64(math.Float32frombits(le.Uint32(buf[8*i+4:]))))
	case CFloat64:
		return complex(math.Float64frombits(le.Uint64(buf[16*i:])), math.Float64frombits(le.Uint64(buf[16*i+8:])))
	}
	return complex(sampleFloat64(buf, dt, i), 0)
}

// putSampleFloat64 stores v as sample i, converting to the data type.
// Int64 and Uint64 are not handled and leave buf unchanged: float64 does
// not hold every 64-bit integer, and the conversion of a float64 beyond the
// integer range is platform dependent in Go. noDataFill.fill writes those
// types from the exact integer nodata value.
func putSampleFloat64(buf []byte, dt DataType, i int, v float64) {
	switch dt {
	case Uint8:
		buf[i] = uint8(clampRound(v, 0, math.MaxUint8))
	case Int8:
		buf[i] = uint8(int8(clampRound(v, math.MinInt8, math.MaxInt8)))
	case Uint16:
		le.PutUint16(buf[2*i:], uint16(clampRound(v, 0, math.MaxUint16)))
	case Int16:
		le.PutUint16(buf[2*i:], uint16(int16(clampRound(v, math.MinInt16, math.MaxInt16))))
	case Uint32:
		le.PutUint32(buf[4*i:], uint32(clampRound(v, 0, math.MaxUint32)))
	case Int32:
		le.PutUint32(buf[4*i:], uint32(int32(clampRound(v, math.MinInt32, math.MaxInt32))))
	case Float32:
		le.PutUint32(buf[4*i:], math.Float32bits(float32(v)))
	case Float64:
		le.PutUint64(buf[8*i:], math.Float64bits(v))
	case CInt16:
		le.PutUint16(buf[4*i:], uint16(int16(clampRound(v, math.MinInt16, math.MaxInt16))))
	case CInt32:
		le.PutUint32(buf[8*i:], uint32(int32(clampRound(v, math.MinInt32, math.MaxInt32))))
	case CFloat32:
		le.PutUint32(buf[8*i:], math.Float32bits(float32(v)))
	case CFloat64:
		le.PutUint64(buf[16*i:], math.Float64bits(v))
	}
}

func clampRound(v, lo, hi float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	v = math.Round(v)
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// halfToFloat32 converts an IEEE 754 binary16 value.
func halfToFloat32(h uint16) float32 {
	sign := uint32(h>>15) << 31
	exp := uint32(h>>10) & 0x1f
	mant := uint32(h & 0x3ff)
	switch {
	case exp == 0 && mant == 0:
		return math.Float32frombits(sign)
	case exp == 0: // subnormal
		for mant&0x400 == 0 {
			mant <<= 1
			exp--
		}
		exp++
		mant &= 0x3ff
		return math.Float32frombits(sign | (exp+112)<<23 | mant<<13)
	case exp == 0x1f:
		return math.Float32frombits(sign | 0xff<<23 | mant<<13)
	}
	return math.Float32frombits(sign | (exp+112)<<23 | mant<<13)
}

// float24ToFloat32 converts the 24-bit float format used by some writers
// (1 sign bit, 7 exponent bits with bias 63, 16 mantissa bits), as GDAL does.
func float24ToFloat32(v uint32) float32 {
	sign := (v >> 23) & 1
	exp := (v >> 16) & 0x7f
	mant := v & 0xffff
	switch exp {
	case 0x7f:
		if mant == 0 {
			return math.Float32frombits(sign<<31 | 0x7f800000)
		}
		return math.Float32frombits(sign<<31 | 0x7f800000 | mant<<7)
	case 0:
		if mant == 0 {
			return math.Float32frombits(sign << 31)
		}
		for mant&0x10000 == 0 {
			mant <<= 1
			exp--
		}
		exp++
		mant &= 0xffff
	}
	return math.Float32frombits(sign<<31 | (exp+64)<<23 | mant<<7)
}
