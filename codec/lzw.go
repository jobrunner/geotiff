package codec

// TIFF LZW decoding (TIFF 6.0 section 13).
//
// The decoder writes straight into the destination block instead of going
// through an io.Reader, which avoids copying and lets it stop as soon as the
// block is full. It also understands the "old-style" LSB-first variant written
// by libtiff before version 5, detected the same way libtiff does.

const (
	lzwClear    = 256
	lzwEOI      = 257
	lzwFirst    = 258
	lzwMaxBits  = 12
	lzwMaxCodes = 1 << lzwMaxBits
)

type lzwTable struct {
	prefix [lzwMaxCodes]uint16
	suffix [lzwMaxCodes]byte
	first  [lzwMaxCodes]byte
	length [lzwMaxCodes]uint16
}

func decodeLZW(dst, src []byte, p *Params) error {
	oldStyle := len(src) >= 2 && src[0] == 0 && src[1]&1 != 0
	t := new(lzwTable)
	for i := 0; i < 256; i++ {
		t.suffix[i] = byte(i)
		t.first[i] = byte(i)
		t.length[i] = 1
	}

	var (
		bits  uint64 // bit buffer
		nbits uint   // valid bits in buffer
		pos   int    // read position in src
		width uint   = 9
		next         = lzwFirst
		prev         = -1
		out   int
		early = 1 // TIFF LZW increases the code width one code early
	)
	if oldStyle {
		early = 0
	}
	readCode := func() (int, bool) {
		for nbits < width {
			if pos >= len(src) {
				return 0, false
			}
			if oldStyle {
				bits |= uint64(src[pos]) << nbits
			} else {
				bits = bits<<8 | uint64(src[pos])
			}
			pos++
			nbits += 8
		}
		var c int
		if oldStyle {
			c = int(bits & (1<<width - 1))
			bits >>= width
		} else {
			c = int(bits>>(nbits-width)) & (1<<width - 1)
		}
		nbits -= width
		if !oldStyle {
			bits &= 1<<nbits - 1
		}
		return c, true
	}
	// emit writes the string for code c at dst[out:], clipped to dst.
	emit := func(c int) {
		n := int(t.length[c])
		end := out + n
		for i := end - 1; i >= out; i-- {
			if i < len(dst) {
				dst[i] = t.suffix[c]
			}
			c = int(t.prefix[c])
		}
		out = end
	}

	for out < len(dst) {
		code, ok := readCode()
		if !ok {
			break // ran out of data; libtiff tolerates unterminated strips
		}
		if code == lzwEOI {
			break
		}
		if code == lzwClear {
			width, next, prev = 9, lzwFirst, -1
			continue
		}
		switch {
		case prev < 0:
			if code >= 256 {
				return corrupt("lzw", "first code %d after clear is not a literal", code)
			}
			dst[out] = byte(code)
			out++
		case code < next:
			emit(code)
			if next < lzwMaxCodes {
				t.prefix[next] = uint16(prev)
				t.suffix[next] = t.first[code]
				t.first[next] = t.first[prev]
				t.length[next] = t.length[prev] + 1
				next++
			}
		case code == next && next < lzwMaxCodes:
			t.prefix[next] = uint16(prev)
			t.suffix[next] = t.first[prev]
			t.first[next] = t.first[prev]
			t.length[next] = t.length[prev] + 1
			next++
			emit(code)
		default:
			return corrupt("lzw", "invalid code %d (next free code %d)", code, next)
		}
		prev = code
		if next+early >= 1<<width && width < lzwMaxBits {
			width++
		}
	}
	shortStream(p, "lzw", out, dst)
	return nil
}
