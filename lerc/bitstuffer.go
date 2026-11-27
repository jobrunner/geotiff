// Copyright 2026 Jo Brunner
// SPDX-License-Identifier: Apache-2.0
//
// Derived from Esri LERC (https://github.com/Esri/lerc),
// Copyright 2015-2026 Esri, licensed under the Apache License 2.0.
// Changes: the C++ LERC2 decoder was translated to Go and adapted to this
// package's API. See lerc/NOTICE for Esri's notice, including the patent grant.

package lerc

import "encoding/binary"

// bitStuffer decodes BitStuffer2 encoded arrays of unsigned integers.
type bitStuffer struct {
	lut []uint32
	tmp []uint32
}

// decodeUInt reads an unsigned integer of nb (1, 2 or 4) bytes.
func decodeUInt(r []byte, nb int) (uint32, []byte, bool) {
	if len(r) < nb {
		return 0, r, false
	}
	switch nb {
	case 1:
		return uint32(r[0]), r[1:], true
	case 2:
		return uint32(binary.LittleEndian.Uint16(r)), r[2:], true
	case 4:
		return binary.LittleEndian.Uint32(r), r[4:], true
	}
	return 0, r, false
}

// decode decodes one BitStuffer2 block (simple or LUT variant) into dst
// (reusing its capacity). maxCount bounds the number of elements.
func (bs *bitStuffer) decode(r []byte, dst []uint32, maxCount int, version int) ([]uint32, []byte, error) {
	if len(r) < 1 {
		return nil, nil, corrupt("truncated bit stuffer header")
	}
	b := r[0]
	r = r[1:]
	bits67 := int(b >> 6)
	nb := 4
	if bits67 != 0 {
		nb = 3 - bits67
	}
	doLut := b&(1<<5) != 0
	numBits := int(b & 31)
	numElem, r, ok := decodeUInt(r, nb)
	if !ok || uint64(numElem) > uint64(maxCount) {
		return nil, nil, corrupt("invalid bit stuffer element count")
	}
	n := int(numElem)

	if !doLut {
		if numBits == 0 {
			dst = resizeU32(dst, n)
			clear(dst)
			return dst, r, nil
		}
		return bs.unstuff(r, dst, n, numBits, version)
	}

	if numBits == 0 || len(r) < 1 {
		return nil, nil, corrupt("invalid bit stuffer LUT")
	}
	nLut := int(r[0]) - 1
	r = r[1:]
	if nLut < 1 {
		return nil, nil, corrupt("invalid bit stuffer LUT size")
	}
	var err error
	bs.lut, r, err = bs.unstuff(r, bs.lut[:0], nLut, numBits, version)
	if err != nil {
		return nil, nil, err
	}
	nBitsLut := 0
	for nLut>>nBitsLut != 0 {
		nBitsLut++
	}
	dst, r, err = bs.unstuff(r, dst, n, nBitsLut, version)
	if err != nil {
		return nil, nil, err
	}
	// LUT index 0 is the implicit value 0.
	for i, v := range dst {
		switch {
		case v == 0:
		case int(v) <= nLut:
			dst[i] = bs.lut[v-1]
		default:
			return nil, nil, corrupt("bit stuffer LUT index out of range")
		}
	}
	return dst, r, nil
}

func resizeU32(s []uint32, n int) []uint32 {
	if cap(s) < n {
		return make([]uint32, n)
	}
	return s[:n]
}

// numTailBytesNotNeeded returns the number of bytes of the last uint32 that
// are not written by the encoder.
func numTailBytesNotNeeded(numElem, numBits int) int {
	numBitsTail := (uint64(numElem) * uint64(numBits)) & 31
	numBytesTail := int((numBitsTail + 7) >> 3)
	if numBytesTail > 0 {
		return 4 - numBytesTail
	}
	return 0
}

// unstuff extracts n values of numBits bits each.
func (bs *bitStuffer) unstuff(r []byte, dst []uint32, n, numBits, version int) ([]uint32, []byte, error) {
	if n <= 0 || numBits <= 0 || numBits >= 32 {
		return nil, nil, corrupt("invalid bit stuffing parameters")
	}
	numUInts := (n*numBits + 31) / 32
	numBytesUsed := numUInts*4 - numTailBytesNotNeeded(n, numBits)
	if len(r) < numBytesUsed {
		return nil, nil, corrupt("truncated bit stuffed data")
	}
	tmp := resizeU32(bs.tmp, numUInts)
	bs.tmp = tmp
	tmp[numUInts-1] = 0
	full := numBytesUsed / 4
	for i := 0; i < full; i++ {
		tmp[i] = binary.LittleEndian.Uint32(r[4*i:])
	}
	if rest := numBytesUsed - 4*full; rest > 0 {
		var w [4]byte
		copy(w[:], r[4*full:numBytesUsed])
		tmp[full] = binary.LittleEndian.Uint32(w[:])
	}
	dst = resizeU32(dst, n)

	if version >= 3 {
		// LSB first within little-endian uint32 words.
		src := 0
		bitPos := 0
		nb := uint(32 - numBits)
		for i := 0; i < n; i++ {
			if int(nb)-bitPos >= 0 {
				dst[i] = (tmp[src] << (nb - uint(bitPos))) >> nb
				bitPos += numBits
				if bitPos == 32 {
					src++
					bitPos = 0
				}
			} else {
				v := tmp[src] >> uint(bitPos)
				src++
				v |= (tmp[src] << (64 - uint(numBits) - uint(bitPos))) >> nb
				dst[i] = v
				bitPos -= int(nb)
			}
		}
	} else {
		// Before Lerc2 v3: MSB first, the tail bytes of the last word are
		// stored in its high bytes.
		ntbnn := numTailBytesNotNeeded(n, numBits)
		tmp[numUInts-1] <<= uint(8 * ntbnn)
		src := 0
		bitPos := 0
		for i := 0; i < n; i++ {
			if 32-bitPos >= numBits {
				dst[i] = (tmp[src] << uint(bitPos)) >> uint(32-numBits)
				bitPos += numBits
				if bitPos == 32 {
					bitPos = 0
					src++
				}
			} else {
				v := (tmp[src] << uint(bitPos)) >> uint(32-numBits)
				src++
				bitPos -= 32 - numBits
				v |= tmp[src] >> uint(32-bitPos)
				dst[i] = v
			}
		}
	}
	return dst, r[numBytesUsed:], nil
}
