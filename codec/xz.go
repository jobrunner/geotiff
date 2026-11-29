package codec

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"

	"github.com/ulikunitz/xz/lzma"
)

// decodeLZMA decodes the .xz streams written by libtiff's LZMA codec.
//
// libtiff puts a delta filter in front of LZMA2 (distance 1 unless a
// predictor-like setting asks otherwise), which the xz package's stream
// reader does not support. The container is therefore parsed here and only
// the raw LZMA2 data is handed to package lzma; the delta filter is undone
// afterwards. Integrity checks are not verified.
func decodeLZMA(dst, src []byte, p *Params) error {
	if len(src) < 12 || !bytes.Equal(src[:6], []byte{0xFD, '7', 'z', 'X', 'Z', 0}) {
		return corrupt("lzma", "missing xz stream header")
	}
	checkSize := [16]int{0, 4, 4, 4, 8, 8, 8, 16, 16, 16, 32, 32, 32, 64, 64, 64}[src[7]&0x0F]
	pos, out := 12, 0
	for out < len(dst) && pos < len(src) {
		hs := int(src[pos])
		if hs == 0 {
			break // index: no more blocks
		}
		hs = (hs + 1) * 4
		if pos+hs > len(src) {
			return corrupt("lzma", "truncated block header")
		}
		hdr := src[pos+1 : pos+hs-4]
		pos += hs
		flags := hdr[0]
		r := bytes.NewReader(hdr[1:])
		if flags&0x40 != 0 {
			if _, err := binary.ReadUvarint(r); err != nil {
				return corrupt("lzma", "block header: %v", err)
			}
		}
		if flags&0x80 != 0 {
			if _, err := binary.ReadUvarint(r); err != nil {
				return corrupt("lzma", "block header: %v", err)
			}
		}
		var deltaDist, dictCap int
		for f := 0; f <= int(flags&3); f++ {
			id, err1 := binary.ReadUvarint(r)
			n, err2 := binary.ReadUvarint(r)
			if err1 != nil || err2 != nil || n > 8 {
				return corrupt("lzma", "bad filter flags")
			}
			props := make([]byte, n)
			if _, err := io.ReadFull(r, props); err != nil {
				return corrupt("lzma", "bad filter properties")
			}
			switch {
			case id == 0x03 && n == 1:
				deltaDist = int(props[0]) + 1
			case id == 0x21 && n == 1:
				p := int(props[0])
				if p > 40 {
					return corrupt("lzma", "bad dictionary size")
				}
				if p == 40 {
					dictCap = 1<<31 - 1
				} else {
					dictCap = (2 | p&1) << (p/2 + 11)
				}
			default:
				return corrupt("lzma", "unsupported xz filter 0x%x", id)
			}
		}
		if dictCap == 0 {
			return corrupt("lzma", "no LZMA2 filter")
		}
		// The block data must not be larger than the remaining input; the
		// LZMA2 reader stops at its end marker.
		cr := &countingReader{r: bytes.NewReader(src[pos:])}
		// Matches never reach back beyond the start of the block, so a
		// dictionary larger than the output is never used: do not
		// allocate what the header announces (up to 4 GiB).
		dictCap = min(dictCap, 2*len(dst))
		zr, err := lzma.Reader2Config{DictCap: max(dictCap, lzma.MinDictCap)}.NewReader2(cr)
		if err != nil {
			return corrupt("lzma", "%v", err)
		}
		start := out
		n, err := io.ReadFull(zr, dst[out:])
		out += n
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return corrupt("lzma", "%v", err)
		}
		if deltaDist > 0 {
			b := dst[start:out]
			for i := deltaDist; i < len(b); i++ {
				b[i] += b[i-deltaDist]
			}
		}
		if out >= len(dst) {
			break
		}
		// Skip to the next block: block padding and check.
		pos += cr.n
		pos = (pos + 3) &^ 3
		pos += checkSize
	}
	shortStream(p, "lzma", out, dst)
	return nil
}

type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}
