// Copyright 2026 Jo Brunner
// SPDX-License-Identifier: Apache-2.0
//
// Derived from Esri LERC (https://github.com/Esri/lerc),
// Copyright 2015-2026 Esri, licensed under the Apache License 2.0.
// Changes: the C++ LERC2 decoder was translated to Go and adapted to this
// package's API. See lerc/NOTICE for Esri's notice, including the patent grant.

package lerc

import (
	"encoding/binary"
	"math"
)

// Lossless float/double compression introduced with Lerc2 v6
// (fpl_Lerc2Ext.cpp, fpl_EsriHuffman.cpp, fpl_UnitTypes.cpp upstream).
// The samples are split into byte planes; each plane is delta coded
// (up to 5 levels) and compressed with Huffman, RLE, PackBits or stored.
// A predictor (none, delta along rows, or rows+columns) is applied to the
// reassembled integers. Float bit patterns are additionally rearranged so
// that sign and exponent bits are contiguous.

const (
	fplMaxDelta = 5

	fplHuffNormal   = 0
	fplHuffRLE      = 1
	fplHuffRaw      = 2
	fplHuffPackBits = 3

	fplPredNone     = 0
	fplPredDelta1   = 1
	fplPredRowsCols = 2
)

// decodeHuffmanFlt decodes the lossless float data section (IEM 3).
func (d *decoder[T]) decodeHuffmanFlt(r []byte) error {
	hd := d.hd
	width, height := hd.nCols, hd.nRows
	if hd.nDepth > 1 {
		width, height = hd.nDepth, hd.nCols*hd.nRows
	}
	isDouble := hd.dt == DTDouble
	unit := 4
	if isDouble {
		unit = 8
	}
	n := width * height
	if len(r) < 1 {
		return corrupt("truncated float data")
	}
	pred := int(r[0])
	r = r[1:]
	if pred > 2 {
		return corrupt("invalid float predictor %d", pred)
	}
	raw := make([]byte, n*unit)
	var seen [8]bool
	plane := make([]byte, n)
	for b := 0; b < unit; b++ {
		if len(r) < 6 {
			return corrupt("truncated float byte plane header")
		}
		idx := int(r[0])
		level := int(r[1])
		csize := binary.LittleEndian.Uint32(r[2:])
		r = r[6:]
		if idx >= unit || seen[idx] {
			return corrupt("invalid float byte plane index")
		}
		seen[idx] = true
		if level > fplMaxDelta {
			return corrupt("invalid float delta level")
		}
		if uint64(len(r)) < uint64(csize) {
			return corrupt("truncated float byte plane")
		}
		if err := fplExtract(r[:csize], plane); err != nil {
			return err
		}
		r = r[csize:]
		// Undo the byte deltas.
		for l := level; l > 0; l-- {
			for i := l; i < n; i++ {
				plane[i] += plane[i-1]
			}
		}
		for i := 0; i < n; i++ {
			raw[i*unit+idx] = plane[i]
		}
	}

	delta := 0
	switch pred {
	case fplPredDelta1:
		delta = 1
	case fplPredRowsCols:
		delta = 2
	}
	if isDouble {
		v := make([]uint64, n)
		for i := range v {
			v[i] = binary.LittleEndian.Uint64(raw[8*i:])
		}
		if pred == fplPredRowsCols {
			restoreCross(v, width, height, add64)
		} else if delta > 0 {
			restoreBlock(v, width, height, delta, add64)
		}
		out := any(d.data).([]float64)
		for i, x := range v {
			out[i] = math.Float64frombits(x)
		}
		return nil
	}
	v := make([]uint32, n)
	for i := range v {
		v[i] = binary.LittleEndian.Uint32(raw[4*i:])
	}
	if pred == fplPredRowsCols {
		restoreCross(v, width, height, add32)
	} else if delta > 0 {
		restoreBlock(v, width, height, delta, add32)
	}
	out := any(d.data).([]float32)
	for i, x := range v {
		// undo moveBits2Front
		u := x&0x007FFFFF | ((x>>24)&0xFF)<<23 | ((x>>23)&1)<<31
		out[i] = math.Float32frombits(u)
	}
	return nil
}

// add32 adds mantissa (23 bits) and the 9 upper bits separately
// (ADD32_BIT_FLT).
func add32(a, b uint32) uint32 {
	const mant = 0x007FFFFF
	ret := (a + b) & mant
	ae := (a >> 23) & 0x1FF
	be := (b >> 23) & 0x1FF
	return ret | ((ae+be)&0x1FF)<<23
}

// add64 adds mantissa (52 bits) and the 12 upper bits separately
// (ADD64_BIT_DBL).
func add64(a, b uint64) uint64 {
	const mant = 0x000FFFFFFFFFFFFF
	ret := ((a & mant) + (b & mant)) & mant
	ae := (a >> 52) & 0xFFF
	be := (b >> 52) & 0xFFF
	return ret | ((ae+be)&0xFFF)<<52
}

func restoreBlock[U uint32 | uint64](v []U, cols, rows, delta int, add func(a, b U) U) {
	if delta == 2 {
		for r := 0; r < rows; r++ {
			row := v[r*cols : r*cols+cols]
			for i := 2; i < cols; i++ {
				row[i] = add(row[i], row[i-1])
			}
		}
	}
	if delta > 0 {
		for r := 0; r < rows; r++ {
			row := v[r*cols : r*cols+cols]
			for i := 1; i < cols; i++ {
				row[i] = add(row[i], row[i-1])
			}
		}
	}
}

func restoreCross[U uint32 | uint64](v []U, cols, rows int, add func(a, b U) U) {
	for c := 0; c < cols; c++ {
		for i := 1; i < rows; i++ {
			v[i*cols+c] = add(v[i*cols+c], v[(i-1)*cols+c])
		}
	}
	for r := 0; r < rows; r++ {
		row := v[r*cols : r*cols+cols]
		for i := 1; i < cols; i++ {
			row[i] = add(row[i], row[i-1])
		}
	}
}

// fplExtract decodes one compressed byte plane into out (len(out) bytes
// expected).
func fplExtract(src []byte, out []byte) error {
	if len(src) < 1 {
		return corrupt("empty float byte plane")
	}
	switch src[0] {
	case fplHuffRLE:
		if len(src) < 6 {
			return corrupt("truncated float RLE plane")
		}
		if binary.LittleEndian.Uint32(src[2:]) != uint32(len(out)) || uint64(len(out)) > math.MaxUint32 {
			return corrupt("float RLE plane size mismatch")
		}
		for i := range out {
			out[i] = src[1]
		}
		return nil
	case fplHuffRaw:
		if len(src)-1 < len(out) {
			return corrupt("truncated raw float plane")
		}
		copy(out, src[1:])
		return nil
	case fplHuffPackBits:
		return unpackBits(src[1:], out)
	case fplHuffNormal:
		var h huffman
		r, err := h.readCodeTable(src[1:], 5)
		if err != nil {
			return err
		}
		if err := h.buildTree(); err != nil {
			return err
		}
		br := bitReader{buf: r}
		for i := range out {
			v, ok := h.decodeOne(&br)
			if !ok {
				return corrupt("invalid float Huffman data")
			}
			out[i] = byte(v)
		}
		return nil
	}
	return corrupt("invalid float plane encoding %d", src[0])
}

// unpackBits decodes the PackBits variant used by the float codec.
func unpackBits(src []byte, out []byte) error {
	cur := 0
	for i := 0; i < len(src); {
		b := int(src[i])
		i++
		if b <= 127 {
			n := b + 1
			if cur+b >= len(out) || len(src)-i < n {
				return corrupt("invalid PackBits data")
			}
			copy(out[cur:], src[i:i+n])
			cur += n
			i += n
		} else {
			n := b - 127 + 1
			if cur+b-127 >= len(out) || i >= len(src) {
				return corrupt("invalid PackBits data")
			}
			for j := 0; j < n; j++ {
				out[cur+j] = src[i]
			}
			cur += n
			i++
		}
	}
	if cur != len(out) {
		return corrupt("PackBits size mismatch")
	}
	return nil
}
