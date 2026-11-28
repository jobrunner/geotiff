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

// sample is the set of Go types that correspond to the Lerc2 data types.
type sample interface {
	~int8 | ~uint8 | ~int16 | ~uint16 | ~int32 | ~uint32 | ~float32 | ~float64
}

// Image encode modes stored after the "one sweep" flag for Huffman capable
// blobs.
const (
	iemTiling            = 0
	iemDeltaHuffman      = 1
	iemHuffman           = 2
	iemDeltaDeltaHuffman = 3 // lossless float/double (v6)
)

// decoder holds the per-blob state for decoding samples of type T.
type decoder[T sample] struct {
	hd     *header
	mask   []byte // 1 byte per pixel
	data   []T
	zMaxV  []float64 // per-depth max (v >= 4)
	zMinV  []float64 // per-depth min (v >= 4)
	buf    []uint32  // scratch for bit unstuffing
	bs     bitStuffer
	isFlt  bool
	tsize  int
	readFn func([]byte) T
}

// decodeTyped decodes the data section r (everything after the mask) of a
// blob and returns the samples as little-endian bytes.
func decodeTyped[T sample](r []byte, hd *header, mask []byte) ([]byte, error) {
	d := &decoder[T]{hd: hd, mask: mask}
	d.tsize = hd.dt.Size()
	d.isFlt = hd.dt == DTFloat || hd.dt == DTDouble
	d.readFn = readFuncFor[T]()
	nPix := hd.nRows * hd.nCols
	d.data = make([]T, nPix*hd.nDepth)
	if err := d.run(r); err != nil {
		return nil, err
	}
	d.remapNoData()
	return toBytes(d.data), nil
}

func (d *decoder[T]) run(r []byte) error {
	hd := d.hd
	if hd.numValid == 0 {
		return nil
	}
	if hd.zMin == hd.zMax { // constant image
		d.fillConst()
		return nil
	}
	if hd.version >= 4 {
		n := hd.nDepth * d.tsize
		if len(r) < 2*n {
			return corrupt("truncated min/max ranges")
		}
		d.zMinV = make([]float64, hd.nDepth)
		d.zMaxV = make([]float64, hd.nDepth)
		equal := true
		for i := 0; i < hd.nDepth; i++ {
			d.zMinV[i] = toFloat(d.readFn(r[i*d.tsize:]))
			d.zMaxV[i] = toFloat(d.readFn(r[n+i*d.tsize:]))
			// memcmp semantics of the reference: compare bit patterns.
			if math.Float64bits(d.zMinV[i]) != math.Float64bits(d.zMaxV[i]) {
				equal = false
			}
		}
		r = r[2*n:]
		if equal {
			d.fillConst()
			return nil
		}
	}
	if len(r) < 1 {
		return corrupt("missing data flag")
	}
	oneSweep := r[0]
	r = r[1:]
	if oneSweep != 0 {
		return d.readOneSweep(r)
	}
	tryHuffInt := hd.version >= 2 && (hd.dt == DTByte || hd.dt == DTChar) && hd.maxZError == 0.5
	tryHuffFlt := hd.version >= 6 && d.isFlt && hd.maxZError == 0
	if tryHuffInt || tryHuffFlt {
		if len(r) < 1 {
			return corrupt("missing encode mode")
		}
		mode := int(r[0])
		r = r[1:]
		if mode > 3 || (mode > 2 && hd.version < 6) || (mode > 1 && hd.version < 4) {
			return corrupt("invalid image encode mode %d", mode)
		}
		if mode != iemTiling {
			switch {
			case tryHuffInt && (mode == iemDeltaHuffman || (hd.version >= 4 && mode == iemHuffman)):
				return d.decodeHuffman(r, mode)
			case tryHuffFlt && mode == iemDeltaDeltaHuffman:
				if err := d.decodeHuffmanFlt(r); err != nil {
					return err
				}
				d.zeroInvalid()
				return nil
			default:
				return corrupt("invalid image encode mode %d", mode)
			}
		}
	}
	return d.readTiles(r)
}

// remapNoData maps the temporary noData value used by the encoder to the
// original noData value (v6, nDepth > 1), as Lerc::RemapNoData does.
func (d *decoder[T]) remapNoData() {
	hd := d.hd
	if !hd.passNoData || hd.nDepth <= 1 {
		return
	}
	old, nw := fromFloat[T](hd.noDataVal), fromFloat[T](hd.noDataValOrig)
	if old == nw {
		return
	}
	nd := hd.nDepth
	for k, v := range d.mask {
		if v == 0 {
			continue
		}
		px := d.data[k*nd : k*nd+nd]
		for m := range px {
			if px[m] == old {
				px[m] = nw
			}
		}
	}
}

func (d *decoder[T]) zeroInvalid() {
	nd := d.hd.nDepth
	var zero T
	for k, v := range d.mask {
		if v == 0 {
			px := d.data[k*nd : k*nd+nd]
			for m := range px {
				px[m] = zero
			}
		}
	}
}

func (d *decoder[T]) fillConst() {
	hd := d.hd
	nd := hd.nDepth
	z := make([]T, nd)
	for m := range z {
		z[m] = fromFloat[T](hd.zMin)
	}
	if nd > 1 && hd.zMin != hd.zMax && len(d.zMinV) == nd {
		for m := range z {
			z[m] = fromFloat[T](d.zMinV[m])
		}
	}
	for k, v := range d.mask {
		if v != 0 {
			copy(d.data[k*nd:k*nd+nd], z)
		}
	}
}

func (d *decoder[T]) readOneSweep(r []byte) error {
	nd := d.hd.nDepth
	n := 0
	for _, v := range d.mask {
		if v != 0 {
			n++
		}
	}
	if len(r) < n*nd*d.tsize {
		return corrupt("truncated raw data")
	}
	p := 0
	for k, v := range d.mask {
		if v == 0 {
			continue
		}
		for m := 0; m < nd; m++ {
			d.data[k*nd+m] = d.readFn(r[p:])
			p += d.tsize
		}
	}
	return nil
}

func (d *decoder[T]) readTiles(r []byte) error {
	hd := d.hd
	mb := hd.microBlockSize
	numTilesV := (hd.nRows + mb - 1) / mb
	numTilesH := (hd.nCols + mb - 1) / mb
	var err error
	for iTile := 0; iTile < numTilesV; iTile++ {
		tileH := mb
		i0 := iTile * tileH
		if iTile == numTilesV-1 {
			tileH = hd.nRows - i0
		}
		for jTile := 0; jTile < numTilesH; jTile++ {
			tileW := mb
			j0 := jTile * tileW
			if jTile == numTilesH-1 {
				tileW = hd.nCols - j0
			}
			for iDepth := 0; iDepth < hd.nDepth; iDepth++ {
				if r, err = d.readTile(r, i0, i0+tileH, j0, j0+tileW, iDepth); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// dataTypeUsed returns the reduced data type used for a tile offset
// (Lerc2::GetDataTypeUsed); ok is false for an invalid combination.
func dataTypeUsed(dt DataType, tc int) (DataType, bool) {
	var r int
	switch dt {
	case DTShort, DTInt:
		r = int(dt) - tc
	case DTUShort, DTUInt:
		r = int(dt) - 2*tc
	case DTFloat:
		switch tc {
		case 0:
			return dt, true
		case 1:
			return DTShort, true
		default:
			return DTByte, true
		}
	case DTDouble:
		if tc == 0 {
			return dt, true
		}
		r = int(dt) - 2*tc + 1
	default:
		return dt, true
	}
	if r < int(DTChar) || r > int(DTDouble) {
		return 0, false
	}
	return DataType(r), true
}

// readVariable reads one value of type dt as float64.
func readVariable(b []byte, dt DataType) float64 {
	switch dt {
	case DTChar:
		return float64(int8(b[0]))
	case DTByte:
		return float64(b[0])
	case DTShort:
		return float64(int16(binary.LittleEndian.Uint16(b)))
	case DTUShort:
		return float64(binary.LittleEndian.Uint16(b))
	case DTInt:
		return float64(int32(binary.LittleEndian.Uint32(b)))
	case DTUInt:
		return float64(binary.LittleEndian.Uint32(b))
	case DTFloat:
		return float64(math.Float32frombits(binary.LittleEndian.Uint32(b)))
	case DTDouble:
		return math.Float64frombits(binary.LittleEndian.Uint64(b))
	}
	return 0
}

func (d *decoder[T]) readTile(r []byte, i0, i1, j0, j1, iDepth int) ([]byte, error) {
	hd := d.hd
	if len(r) < 1 {
		return nil, corrupt("truncated tile")
	}
	nCols, nd := hd.nCols, hd.nDepth
	flag := int(r[0])
	r = r[1:]

	diff := hd.version >= 5 && flag&4 != 0
	pattern := 15
	if hd.version >= 5 {
		pattern = 14
	}
	if (flag>>2)&pattern != (j0>>3)&pattern {
		return nil, corrupt("tile integrity check failed")
	}
	if diff && iDepth == 0 {
		return nil, corrupt("diff encoding for first depth")
	}
	bits67 := flag >> 6
	flag &= 3
	mask, data := d.mask, d.data

	switch flag {
	case 2: // all valid pixels are 0 (or equal to the previous depth)
		for i := i0; i < i1; i++ {
			k := i*nCols + j0
			m := k*nd + iDepth
			for j := j0; j < j1; j, k, m = j+1, k+1, m+nd {
				if mask[k] != 0 {
					if diff {
						data[m] = data[m-1]
					} else {
						data[m] = 0
					}
				}
			}
		}
		return r, nil

	case 0: // raw binary
		if diff {
			return nil, corrupt("raw tile with diff encoding")
		}
		p := 0
		for i := i0; i < i1; i++ {
			k := i*nCols + j0
			m := k*nd + iDepth
			for j := j0; j < j1; j, k, m = j+1, k+1, m+nd {
				if mask[k] != 0 {
					if len(r)-p < d.tsize {
						return nil, corrupt("truncated raw tile")
					}
					data[m] = d.readFn(r[p:])
					p += d.tsize
				}
			}
		}
		return r[p:], nil
	}

	// flag 1 (bit stuffed) or 3 (constant offset)
	baseDT := hd.dt
	if diff && hd.dt < DTFloat {
		baseDT = DTInt
	}
	dtUsed, ok := dataTypeUsed(baseDT, bits67)
	if !ok {
		return nil, corrupt("invalid tile offset type")
	}
	n := dtUsed.Size()
	if len(r) < n {
		return nil, corrupt("truncated tile offset")
	}
	offset := readVariable(r, dtUsed)
	r = r[n:]

	zMax := hd.zMax
	if hd.version >= 4 && nd > 1 {
		zMax = d.zMaxV[iDepth]
	}

	if flag == 3 { // constant offset for all valid pixels
		for i := i0; i < i1; i++ {
			k := i*nCols + j0
			m := k*nd + iDepth
			if !diff {
				val := fromFloat[T](offset)
				for j := j0; j < j1; j, k, m = j+1, k+1, m+nd {
					if mask[k] != 0 {
						data[m] = val
					}
				}
			} else {
				for j := j0; j < j1; j, k, m = j+1, k+1, m+nd {
					if mask[k] != 0 {
						z := offset + toFloat(data[m-1])
						data[m] = fromFloat[T](minF(z, zMax))
					}
				}
			}
		}
		return r, nil
	}

	maxCount := (i1 - i0) * (j1 - j0)
	var err error
	var vals []uint32
	vals, r, err = d.bs.decode(r, d.buf[:0], maxCount, hd.version)
	if err != nil {
		return nil, err
	}
	d.buf = vals
	invScale := 2 * hd.maxZError
	idx := 0
	allValid := len(vals) == maxCount
	for i := i0; i < i1; i++ {
		k := i*nCols + j0
		m := k*nd + iDepth
		for j := j0; j < j1; j, k, m = j+1, k+1, m+nd {
			if !allValid && mask[k] == 0 {
				continue
			}
			if idx >= len(vals) {
				return nil, corrupt("too few values in tile")
			}
			// The explicit conversion rounds the product and so prevents a
			// fused multiply-add, which Go (like C++ compilers) may emit on
			// arm64 but not on amd64. Results are thereby identical on all
			// platforms and match libLerc/GDAL on amd64.
			z := offset + float64(float64(vals[idx])*invScale)
			idx++
			if diff {
				z += toFloat(data[m-1])
			}
			data[m] = fromFloat[T](minF(z, zMax))
		}
	}
	return r, nil
}

// minF is std::min(z, zMax) for doubles (returns z unless zMax < z, so a NaN
// z is kept as in C++).
func minF(z, zMax float64) float64 {
	if zMax < z {
		return zMax
	}
	return z
}

// fromFloat converts like a C++ static_cast from double, without panicking
// for out-of-range or NaN input.
func fromFloat[T sample](z float64) T {
	var t T
	switch any(t).(type) {
	case float32, float64:
		return T(z)
	}
	if z != z { // NaN
		return 0
	}
	return T(z)
}

func toFloat[T sample](v T) float64 { return float64(v) }

// readFuncFor returns a function reading one little-endian T.
func readFuncFor[T sample]() func([]byte) T {
	var t T
	var f any
	switch any(t).(type) {
	case int8:
		f = func(b []byte) int8 { return int8(b[0]) }
	case uint8:
		f = func(b []byte) uint8 { return b[0] }
	case int16:
		f = func(b []byte) int16 { return int16(binary.LittleEndian.Uint16(b)) }
	case uint16:
		f = func(b []byte) uint16 { return binary.LittleEndian.Uint16(b) }
	case int32:
		f = func(b []byte) int32 { return int32(binary.LittleEndian.Uint32(b)) }
	case uint32:
		f = func(b []byte) uint32 { return binary.LittleEndian.Uint32(b) }
	case float32:
		f = func(b []byte) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(b)) }
	case float64:
		f = func(b []byte) float64 { return math.Float64frombits(binary.LittleEndian.Uint64(b)) }
	}
	return f.(func([]byte) T)
}

// toBytes serializes samples as little-endian bytes.
func toBytes[T sample](data []T) []byte {
	switch s := any(data).(type) {
	case []int8:
		out := make([]byte, len(s))
		for i, v := range s {
			out[i] = byte(v)
		}
		return out
	case []uint8:
		return s
	case []int16:
		out := make([]byte, 2*len(s))
		for i, v := range s {
			binary.LittleEndian.PutUint16(out[2*i:], uint16(v))
		}
		return out
	case []uint16:
		out := make([]byte, 2*len(s))
		for i, v := range s {
			binary.LittleEndian.PutUint16(out[2*i:], v)
		}
		return out
	case []int32:
		out := make([]byte, 4*len(s))
		for i, v := range s {
			binary.LittleEndian.PutUint32(out[4*i:], uint32(v))
		}
		return out
	case []uint32:
		out := make([]byte, 4*len(s))
		for i, v := range s {
			binary.LittleEndian.PutUint32(out[4*i:], v)
		}
		return out
	case []float32:
		out := make([]byte, 4*len(s))
		for i, v := range s {
			binary.LittleEndian.PutUint32(out[4*i:], math.Float32bits(v))
		}
		return out
	case []float64:
		out := make([]byte, 8*len(s))
		for i, v := range s {
			binary.LittleEndian.PutUint64(out[8*i:], math.Float64bits(v))
		}
		return out
	}
	panic("lerc: unreachable")
}
