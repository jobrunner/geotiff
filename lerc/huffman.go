// Copyright 2026 Jo Brunner
// SPDX-License-Identifier: Apache-2.0
//
// Derived from Esri LERC (https://github.com/Esri/lerc),
// Copyright 2015-2026 Esri, licensed under the Apache License 2.0.
// Changes: the C++ LERC2 decoder was translated to Go and adapted to this
// package's API. See lerc/NOTICE for Esri's notice, including the patent grant.

package lerc

import "encoding/binary"

const (
	huffMaxHistoSize = 1 << 15
	huffMaxBitsLUT   = 12
)

type huffEntry struct {
	len  uint16
	code uint32
}

type huffNode struct {
	child [2]int32 // index into nodes, 0 = none (root is never a child)
	value int32    // >= 0 for leaves
}

// huffman is a canonical Huffman decoder as used by Lerc2 (Huffman.cpp).
type huffman struct {
	codes      []huffEntry
	lut        []int32 // (len << 16) | value, or -1
	numBitsLUT int
	skip       int
	nodes      []huffNode
}

func wrap(i, size int) int {
	if i < size {
		return i
	}
	return i - size
}

// readCodeTable reads the code table header and code lengths and codes.
func (h *huffman) readCodeTable(r []byte, version int) ([]byte, error) {
	if len(r) < 16 {
		return nil, corrupt("truncated Huffman header")
	}
	ver := int(le32(r))
	size := int(le32(r[4:]))
	i0 := int(le32(r[8:]))
	i1 := int(le32(r[12:]))
	r = r[16:]
	if ver < 2 {
		return nil, corrupt("invalid Huffman version")
	}
	if i0 >= i1 || i0 < 0 || size < 0 || size > huffMaxHistoSize {
		return nil, corrupt("invalid Huffman table range")
	}
	if wrap(i0, size) >= size || wrap(i1-1, size) >= size {
		return nil, corrupt("invalid Huffman table range")
	}
	var bs bitStuffer
	lens, r, err := bs.decode(r, nil, i1-i0, version)
	if err != nil {
		return nil, err
	}
	if len(lens) != i1-i0 {
		return nil, corrupt("Huffman code length count mismatch")
	}
	h.codes = make([]huffEntry, size)
	for i := i0; i < i1; i++ {
		h.codes[wrap(i, size)].len = uint16(lens[i-i0])
	}
	return h.unstuffCodes(r, i0, i1)
}

func (h *huffman) unstuffCodes(r []byte, i0, i1 int) ([]byte, error) {
	size := len(h.codes)
	p := 0
	bitPos := 0
	for i := i0; i < i1; i++ {
		k := wrap(i, size)
		l := int(h.codes[k].len)
		if l == 0 {
			continue
		}
		if len(r)-p < 4 || l > 32 {
			return nil, corrupt("truncated Huffman codes")
		}
		temp := binary.LittleEndian.Uint32(r[p:])
		h.codes[k].code = (temp << uint(bitPos)) >> uint(32-l)
		if 32-bitPos >= l {
			bitPos += l
			if bitPos == 32 {
				bitPos = 0
				p += 4
			}
		} else {
			bitPos += l - 32
			p += 4
			if len(r)-p < 4 {
				return nil, corrupt("truncated Huffman codes")
			}
			temp = binary.LittleEndian.Uint32(r[p:])
			h.codes[k].code |= temp >> uint(32-bitPos)
		}
	}
	n := p
	if bitPos > 0 {
		n += 4
	}
	if len(r) < n {
		return nil, corrupt("truncated Huffman codes")
	}
	return r[n:], nil
}

// getRange finds the (possibly wrapping) index range of used codes.
func (h *huffman) getRange() (i0, i1, maxLen int, ok bool) {
	size := len(h.codes)
	if size == 0 || size >= huffMaxHistoSize {
		return 0, 0, 0, false
	}
	i := 0
	for i < size && h.codes[i].len == 0 {
		i++
	}
	i0 = i
	i = size - 1
	for i >= 0 && h.codes[i].len == 0 {
		i--
	}
	i1 = i + 1
	if i1 <= i0 {
		return 0, 0, 0, false
	}
	segFirst, segLen := 0, 0
	for j := 0; j < size; {
		for j < size && h.codes[j].len > 0 {
			j++
		}
		k0 := j
		for j < size && h.codes[j].len == 0 {
			j++
		}
		if j-k0 > segLen {
			segFirst, segLen = k0, j-k0
		}
	}
	if size-segLen < i1-i0 {
		i0 = segFirst + segLen
		i1 = segFirst + size
	}
	if i1 <= i0 {
		return 0, 0, 0, false
	}
	for i := i0; i < i1; i++ {
		if l := int(h.codes[wrap(i, size)].len); l > maxLen {
			maxLen = l
		}
	}
	if maxLen <= 0 || maxLen > 32 {
		return 0, 0, 0, false
	}
	return i0, i1, maxLen, true
}

// buildTree builds the decode LUT and, for long codes, the decode tree.
func (h *huffman) buildTree() error {
	i0, i1, maxLen, ok := h.getRange()
	if !ok {
		return corrupt("invalid Huffman code table")
	}
	size := len(h.codes)
	needTree := maxLen > huffMaxBitsLUT
	h.numBitsLUT = min(maxLen, huffMaxBitsLUT)
	h.lut = make([]int32, 1<<h.numBitsLUT)
	for i := range h.lut {
		h.lut[i] = -1
	}
	minZeroBits := 32
	for i := i0; i < i1; i++ {
		k := wrap(i, size)
		l := int(h.codes[k].len)
		if l == 0 {
			continue
		}
		code := h.codes[k].code
		if l <= h.numBitsLUT {
			code <<= uint(h.numBitsLUT - l)
			n := uint32(1) << uint(h.numBitsLUT-l)
			e := int32(l)<<16 | int32(k)
			for j := uint32(0); j < n; j++ {
				h.lut[code|j] = e
			}
		} else {
			shift := 1
			for code >>= 1; code != 0; code >>= 1 {
				shift++
			}
			minZeroBits = min(minZeroBits, l-shift)
		}
	}
	h.skip = 0
	h.nodes = h.nodes[:0]
	if !needTree {
		return nil
	}
	h.skip = minZeroBits
	h.nodes = append(h.nodes, huffNode{value: -1}) // root
	for i := i0; i < i1; i++ {
		k := wrap(i, size)
		l := int(h.codes[k].len)
		if l == 0 || l <= h.numBitsLUT {
			continue
		}
		code := h.codes[k].code
		node := 0
		for j := l - h.skip - 1; j >= 0; j-- {
			bit := (code >> uint(j)) & 1
			c := h.nodes[node].child[bit]
			if c == 0 {
				h.nodes = append(h.nodes, huffNode{value: -1})
				c = int32(len(h.nodes) - 1)
				h.nodes[node].child[bit] = c
			}
			node = int(c)
			if j == 0 {
				h.nodes[node].value = int32(k)
			}
		}
	}
	return nil
}

// bitReader reads MSB-first bits from little-endian uint32 words.
type bitReader struct {
	buf    []byte
	p      int // byte offset of the current word
	bitPos int
}

// decodeOne decodes one Huffman symbol.
func (h *huffman) decodeOne(br *bitReader) (int, bool) {
	if br.bitPos < 0 || br.bitPos >= 32 || len(br.buf)-br.p < 4 {
		return 0, false
	}
	temp := binary.LittleEndian.Uint32(br.buf[br.p:])
	nl := uint(h.numBitsLUT)
	v := (temp << uint(br.bitPos)) >> (32 - nl)
	if 32-br.bitPos < h.numBitsLUT {
		if len(br.buf)-br.p < 8 {
			return 0, false
		}
		temp = binary.LittleEndian.Uint32(br.buf[br.p+4:])
		v |= temp >> (64 - uint(br.bitPos) - nl)
	}
	if e := h.lut[v]; e >= 0 {
		br.bitPos += int(e >> 16)
		if br.bitPos >= 32 {
			br.bitPos -= 32
			br.p += 4
		}
		return int(e & 0xffff), true
	}
	if len(h.nodes) == 0 {
		return 0, false
	}
	br.bitPos += h.skip
	if br.bitPos >= 32 {
		br.bitPos -= 32
		br.p += 4
	}
	node := 0
	for len(br.buf)-br.p >= 4 {
		temp = binary.LittleEndian.Uint32(br.buf[br.p:])
		bit := (temp << uint(br.bitPos)) >> 31
		br.bitPos++
		if br.bitPos == 32 {
			br.bitPos = 0
			br.p += 4
		}
		c := h.nodes[node].child[bit]
		if c == 0 {
			return 0, false
		}
		node = int(c)
		if val := h.nodes[node].value; val >= 0 {
			return int(val), true
		}
	}
	return 0, false
}

// decodeHuffman decodes 8-bit data coded with Huffman or delta Huffman
// (Lerc2::DecodeHuffman).
func (d *decoder[T]) decodeHuffman(r []byte, mode int) error {
	hd := d.hd
	var h huffman
	r, err := h.readCodeTable(r, hd.version)
	if err != nil {
		return err
	}
	if err := h.buildTree(); err != nil {
		return err
	}
	offset := 0
	if hd.dt == DTChar {
		offset = 128
	}
	height, width, nd := hd.nRows, hd.nCols, hd.nDepth
	br := bitReader{buf: r}
	data, mask := d.data, d.mask
	allValid := hd.numValid == width*height

	next := func() (T, error) {
		val, ok := h.decodeOne(&br)
		if !ok {
			return 0, corrupt("invalid Huffman data")
		}
		return T(val - offset), nil
	}

	switch mode {
	case iemDeltaHuffman:
		for iDepth := 0; iDepth < nd; iDepth++ {
			var prev T
			for k, m, i := 0, iDepth, 0; i < height; i++ {
				for j := 0; j < width; j, k, m = j+1, k+1, m+nd {
					if !allValid && mask[k] == 0 {
						continue
					}
					delta, err := next()
					if err != nil {
						return err
					}
					switch {
					case j > 0 && (allValid || mask[k-1] != 0):
						delta += prev
					case i > 0 && (allValid || mask[k-width] != 0):
						delta += data[m-width*nd]
					default:
						delta += prev
					}
					data[m] = delta
					prev = delta
				}
			}
		}
	case iemHuffman:
		for k := 0; k < height*width; k++ {
			if !allValid && mask[k] == 0 {
				continue
			}
			for m := 0; m < nd; m++ {
				v, err := next()
				if err != nil {
					return err
				}
				data[k*nd+m] = v
			}
		}
	default:
		return corrupt("invalid Huffman mode")
	}
	numUInts := 1
	if br.bitPos > 0 {
		numUInts++
	}
	if len(r) < br.p+numUInts*4 {
		return corrupt("truncated Huffman data")
	}
	return nil
}
