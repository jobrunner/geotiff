package lerc

import (
	"encoding/binary"
	"errors"
	"testing"
)

// hc is one Huffman code word: value v with n bits.
type hc struct {
	v uint32
	n int
}

// msb packs code words MSB first into little-endian uint32 words, as read
// by unstuffCodes and bitReader, and appends extra zero words.
func msb(extra int, codes ...hc) []byte {
	var words []uint32
	g := 0
	for _, c := range codes {
		for j := c.n - 1; j >= 0; j-- {
			if g/32 == len(words) {
				words = append(words, 0)
			}
			words[g/32] |= ((c.v >> uint(j)) & 1) << uint(31-g%32)
			g++
		}
	}
	words = append(words, make([]uint32, extra)...)
	var b []byte
	for _, w := range words {
		b = binary.LittleEndian.AppendUint32(b, w)
	}
	return b
}

// stuff encodes vals with numBits bits each as a simple BitStuffer2 block
// with a one byte count, LSB first (Lerc2 v3+).
func stuff(vals []uint32, numBits int) []byte {
	b := []byte{2<<6 | byte(numBits), byte(len(vals))}
	data := make([]byte, (len(vals)*numBits+7)/8)
	for j := 0; j < len(vals)*numBits; j++ {
		data[j/8] |= byte((vals[j/numBits]>>uint(j%numBits))&1) << uint(j%8)
	}
	return append(b, data...)
}

// codeTable encodes a Huffman code table (version 2) for the indices
// i0 .. i0+len(lens)-1 (modulo size); codes holds the code of every entry
// with a non-zero length.
func codeTable(size, i0 int, lens []uint32, codes ...hc) []byte {
	b := i32(2, int32(size), int32(i0), int32(i0+len(lens)))
	b = append(b, stuff(lens, 6)...)
	return append(b, msb(0, codes...)...)
}

// small is a complete code: symbol 0 "0", 1 "10", 3 "11"; symbol 2 unused.
var (
	smallLens  = []uint32{1, 2, 0, 2}
	smallCodes = []hc{{0, 1}, {2, 2}, {3, 2}}
)

// longCodes is a complete code with lengths 13, 13, 12, ..., 1 for the
// symbols 0 to 13; symbol 13-j is j ones followed by a zero, symbol 0 is
// 13 ones. Codes longer than the 12 bit lookup table use the tree.
func longCodes() ([]uint32, []hc) {
	lens := make([]uint32, 14)
	codes := make([]hc, 14)
	for s := 1; s < 14; s++ {
		j := 13 - s
		lens[s] = uint32(j + 1)
		codes[s] = hc{(1<<uint(j) - 1) << 1, j + 1}
	}
	lens[0], codes[0] = 13, hc{1<<13 - 1, 13}
	return lens, codes
}

func readTable(t *testing.T, b []byte) *huffman {
	t.Helper()
	var h huffman
	rest, err := h.readCodeTable(b, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest) != 0 {
		t.Fatalf("%d bytes left after code table", len(rest))
	}
	if err := h.buildTree(); err != nil {
		t.Fatal(err)
	}
	return &h
}

func decodeAll(h *huffman, buf []byte, n int) ([]int, bool) {
	br := bitReader{buf: buf}
	var out []int
	for range n {
		v, ok := h.decodeOne(&br)
		if !ok {
			return out, false
		}
		out = append(out, v)
	}
	return out, true
}

func TestHuffmanSmall(t *testing.T) {
	h := readTable(t, codeTable(4, 0, smallLens, smallCodes...))
	got, ok := decodeAll(h, msb(0, hc{0, 1}, hc{2, 2}, hc{3, 2}, hc{0, 1}), 4)
	if !ok || len(got) != 4 || got[0] != 0 || got[1] != 1 || got[2] != 3 || got[3] != 0 {
		t.Errorf("got %v %v", got, ok)
	}

	// 15 symbols of 2 bits and one of 1 bit fill a word; the last symbol
	// starts 2 bits before its end and needs no further word.
	var codes []hc
	for range 15 {
		codes = append(codes, hc{2, 2})
	}
	codes = append(codes, hc{0, 1})
	got, ok = decodeAll(h, msb(0, codes...), 16)
	if !ok || got[15] != 0 {
		t.Errorf("full word: %v %v", got, ok)
	}
	if _, ok := decodeAll(h, msb(0, codes...)[:3], 1); ok {
		t.Error("decoded from 3 bytes")
	}
}

func TestHuffmanWrappedTable(t *testing.T) {
	// Indices 3 to 6 of a table of size 4 wrap to the entries 3, 0, 1, 2.
	lens := []uint32{2, 1, 2, 0} // entries 3, 0, 1, 2
	h := readTable(t, codeTable(4, 3, lens, hc{3, 2}, hc{0, 1}, hc{2, 2}))
	got, ok := decodeAll(h, msb(0, hc{3, 2}, hc{0, 1}, hc{2, 2}), 3)
	if !ok || got[0] != 3 || got[1] != 0 || got[2] != 1 {
		t.Errorf("got %v %v", got, ok)
	}
}

func TestHuffmanTableErrors(t *testing.T) {
	bad := func(name string, b []byte) {
		t.Helper()
		var h huffman
		if _, err := h.readCodeTable(b, 3); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	table := codeTable(4, 0, smallLens, smallCodes...)
	mod := func(i int, v int32) []byte {
		b := append([]byte(nil), table...)
		binary.LittleEndian.PutUint32(b[4*i:], uint32(v))
		return b
	}
	bad("version 1", mod(0, 1))
	bad("empty range", mod(2, 4))
	bad("negative start", mod(2, -1))
	bad("size above maximum", mod(1, huffMaxHistoSize+1))
	bad("empty range without lengths", append(i32(2, 4, 2, 2), 2<<6, 0))
	bad("start beyond twice the size", i32(2, 4, 8, 9))
	bad("end beyond twice the size", codeTable(4, 5, []uint32{1, 2, 0, 2}, smallCodes...))
	bad("truncated codes", table[:len(table)-1])

	// A table of the maximum size is accepted.
	var h huffman
	if _, err := h.readCodeTable(mod(1, huffMaxHistoSize), 3); err != nil {
		t.Errorf("maximum size: %v", err)
	}
}

func TestHuffmanCodeWords(t *testing.T) {
	// Two 16 bit codes fill the first word exactly; the third code starts
	// in the second word.
	lens := []uint32{16, 16, 1}
	codes := []hc{{0xFFFF, 16}, {0xFFFE, 16}, {0, 1}}
	b := codeTable(3, 0, lens, codes...)
	var h huffman
	if _, err := h.readCodeTable(b, 3); err != nil {
		t.Fatal(err)
	}
	if h.codes[0].code != 0xFFFF || h.codes[1].code != 0xFFFE || h.codes[2].code != 0 {
		t.Errorf("codes %v", h.codes)
	}
	if _, err := h.readCodeTable(b[:len(b)-2], 3); !errors.Is(err, ErrCorrupt) {
		t.Errorf("third code missing: got %v", err)
	}
	if _, err := h.readCodeTable(codeTable(2, 0, lens[:2], codes[:2]...), 3); err != nil {
		t.Errorf("two codes in one word: %v", err)
	}

	// A code crossing into the second word needs that word.
	lens = []uint32{20, 20}
	codes = []hc{{0xFFFFF, 20}, {0xFFFFE, 20}}
	b = codeTable(2, 0, lens, codes...)
	if _, err := h.readCodeTable(b, 3); err != nil {
		t.Fatal(err)
	}
	if h.codes[1].code != 0xFFFFE {
		t.Errorf("crossing code %x", h.codes[1].code)
	}
	if _, err := h.readCodeTable(b[:len(b)-4], 3); !errors.Is(err, ErrCorrupt) {
		t.Errorf("second word missing: got %v", err)
	}

	// Codes of 32 bits are the longest allowed.
	if _, err := h.readCodeTable(codeTable(1, 0, []uint32{32}, hc{0x80000001, 32}), 3); err != nil {
		t.Errorf("32 bit code: %v", err)
	}
	if h.codes[0].code != 0x80000001 {
		t.Errorf("32 bit code %x", h.codes[0].code)
	}
	if _, err := h.readCodeTable(append(codeTable(1, 0, []uint32{33}), 0, 0, 0, 0, 0, 0, 0, 0), 3); !errors.Is(err, ErrCorrupt) {
		t.Errorf("33 bit code: got %v", err)
	}
}

func TestHuffmanRange(t *testing.T) {
	cases := []struct {
		lens           []uint16
		i0, i1, maxLen int
		ok             bool
	}{
		{[]uint16{1, 1}, 0, 2, 1, true},
		{[]uint16{0, 1, 2, 2, 0}, 1, 4, 2, true},
		{[]uint16{3, 0, 0, 0}, 0, 1, 3, true},
		{[]uint16{1, 0, 0, 1}, 3, 5, 1, true},          // wraps around
		{[]uint16{1, 0, 1, 0}, 0, 3, 1, true},          // gap not longer than the outer one
		{[]uint16{2, 1, 0, 0, 0, 1}, 5, 8, 2, true},    // wraps around
		{[]uint16{1, 0, 0, 1, 0, 0, 1}, 3, 8, 1, true}, // first of two equal gaps
		{[]uint16{32}, 0, 1, 32, true},
		{[]uint16{33}, 0, 0, 0, false},
		{[]uint16{0, 0, 0}, 0, 0, 0, false},
		{nil, 0, 0, 0, false},
	}
	for _, c := range cases {
		h := huffman{codes: make([]huffEntry, len(c.lens))}
		for i, l := range c.lens {
			h.codes[i].len = l
		}
		i0, i1, maxLen, ok := h.getRange()
		if ok != c.ok || (ok && (i0 != c.i0 || i1 != c.i1 || maxLen != c.maxLen)) {
			t.Errorf("%v: got %d %d %d %v, want %d %d %d %v", c.lens, i0, i1, maxLen, ok, c.i0, c.i1, c.maxLen, c.ok)
		}
	}
	h := huffman{codes: make([]huffEntry, huffMaxHistoSize)}
	h.codes[0].len = 1
	if _, _, _, ok := h.getRange(); ok {
		t.Error("table of size huffMaxHistoSize accepted")
	}
}

func TestHuffmanTree(t *testing.T) {
	lens, codes := longCodes()
	h := readTable(t, codeTable(14, 0, lens, codes...))
	if len(h.nodes) == 0 {
		t.Fatal("no decode tree for 13 bit codes")
	}
	// Symbol 0 and 1 have 13 bit codes and go through the tree.
	seq := []int{0, 13, 1, 2, 0}
	var words []hc
	for _, s := range seq {
		words = append(words, codes[s])
	}
	buf := msb(0, words...)
	got, ok := decodeAll(h, buf, len(seq))
	if !ok {
		t.Fatalf("decode failed after %v", got)
	}
	for i := range seq {
		if got[i] != seq[i] {
			t.Errorf("symbol %d: got %d, want %d", i, got[i], seq[i])
		}
	}
	// A long code starting 12 bits before the end of the data: the lookup
	// table still fits, the tree runs out of data.
	words = nil
	for range 20 {
		words = append(words, codes[13])
	}
	words = append(words, codes[0])
	if got, ok := decodeAll(h, msb(0, words...)[:4], 21); ok || len(got) != 20 {
		t.Errorf("code beyond the end of the data: decoded %d symbols", len(got))
	}
}

func TestDecodeHuffmanEnd(t *testing.T) {
	// The encoder always writes one word more than the data needs: a
	// stream that ends at a word boundary needs one more word, one that
	// ends inside a word needs that word and one more.
	for _, n := range []int{16, 15} {
		s := spec{version: 4, rows: 1, cols: n, depth: 1, numValid: n, mbSize: 8,
			dt: DTByte, maxZErr: 0.5, zMin: 0, zMax: 3}
		var codes []hc
		for range n {
			codes = append(codes, hc{2, 2}) // symbol 1
		}
		body := func(extra int) []byte {
			return cat(i32(0), []byte{0, 3}, []byte{0, iemHuffman},
				codeTable(4, 0, smallLens, smallCodes...), msb(extra, codes...))
		}
		got := decodeOne(t, s.blob(body(1)))
		for i, v := range got.Data {
			if v != 1 {
				t.Fatalf("%d pixels: pixel %d = %d", n, i, v)
			}
		}
		if _, err := Decode(s.blob(body(0))); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%d pixels without final word: got %v", n, err)
		}
	}
}

func TestDecodeHuffmanMasked(t *testing.T) {
	// 4x2 pixels, only pixels 5 and 6 valid: two symbols are decoded.
	s := spec{version: 4, rows: 2, cols: 4, depth: 1, numValid: 2, mbSize: 8,
		dt: DTByte, maxZErr: 0.5, zMin: 0, zMax: 3}
	rle := []byte{1, 0, 0x06, 0x00, 0x80}
	got := decodeOne(t, s.blob(cat(i32(int32(len(rle))), rle, []byte{0, 3}, []byte{0, iemHuffman},
		codeTable(4, 0, smallLens, smallCodes...), msb(1, hc{2, 2}, hc{3, 2}))))
	if want := []byte{0, 0, 0, 0, 0, 1, 3, 0}; string(got.Data) != string(want) {
		t.Errorf("got %v, want %v", got.Data, want)
	}
}
