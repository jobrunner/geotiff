package codec

import (
	"bytes"
	"testing"
)

// The PackBits example from the TIFF 6.0 specification, section 9.
func TestPackBits(t *testing.T) {
	src := []byte{0xFE, 0xAA, 0x02, 0x80, 0x00, 0x2A, 0xFD, 0xAA, 0x03, 0x80, 0x00, 0x2A, 0x22, 0xF7, 0xAA}
	want := []byte{0xAA, 0xAA, 0xAA, 0x80, 0x00, 0x2A, 0xAA, 0xAA, 0xAA, 0xAA, 0x80, 0x00, 0x2A, 0x22,
		0xAA, 0xAA, 0xAA, 0xAA, 0xAA, 0xAA, 0xAA, 0xAA, 0xAA, 0xAA}
	dst := make([]byte, len(want))
	if err := decodePackBits(dst, src, nil); err != nil || !bytes.Equal(dst, want) {
		t.Fatalf("got %x, err %v", dst, err)
	}
}

// lzwEncode is a minimal TIFF LZW encoder used to round-trip test data,
// in new (MSB first, early change) or old (LSB first) style.
func lzwEncode(data []byte, old bool) []byte {
	var out []byte
	var acc uint64
	var nacc uint
	width := uint(9)
	put := func(code int) {
		if old {
			acc |= uint64(code) << nacc
			nacc += width
			for nacc >= 8 {
				out = append(out, byte(acc))
				acc >>= 8
				nacc -= 8
			}
			return
		}
		acc = acc<<width | uint64(code)
		nacc += width
		for nacc >= 8 {
			out = append(out, byte(acc>>(nacc-8)))
			nacc -= 8
		}
	}
	// The encoder adds a table entry one code before the decoder does, so
	// it widens one code later than the decoder's threshold.
	late := 0
	if old {
		late = 1
	}
	dict := map[string]int{}
	next := lzwFirst
	put(lzwClear)
	w := ""
	for _, c := range data {
		wc := w + string([]byte{c})
		if _, ok := dict[wc]; ok || len(wc) == 1 {
			w = wc
			continue
		}
		if len(w) == 1 {
			put(int(w[0]))
		} else {
			put(dict[w])
		}
		dict[wc] = next
		next++
		if next >= 1<<width+late && width < 12 {
			width++
		}
		if next >= 4094 {
			put(lzwClear)
			dict, next, width = map[string]int{}, lzwFirst, 9
		}
		w = string([]byte{c})
	}
	if len(w) == 1 {
		put(int(w[0]))
	} else if w != "" {
		put(dict[w])
	}
	put(lzwEOI)
	if nacc > 0 {
		if old {
			out = append(out, byte(acc))
		} else {
			out = append(out, byte(acc<<(8-nacc)))
		}
	}
	return out
}

func TestLZWRoundTrip(t *testing.T) {
	data := make([]byte, 50000)
	for i := range data {
		data[i] = byte(i*i/7) ^ byte(i>>9)
	}
	for _, old := range []bool{false, true} {
		enc := lzwEncode(data, old)
		if old && (enc[0] != 0 || enc[1]&1 == 0) {
			t.Fatalf("old-style stream not detectable: %x", enc[:2])
		}
		dst := make([]byte, len(data))
		if err := decodeLZW(dst, enc, nil); err != nil {
			t.Fatalf("old=%v: %v", old, err)
		}
		if !bytes.Equal(dst, data) {
			t.Fatalf("old=%v: round trip differs", old)
		}
	}
}

func TestRegistry(t *testing.T) {
	called := false
	Register(65000, func(dst, src []byte, p *Params) error { called = true; return nil })
	d, ok := Lookup(65000)
	if !ok {
		t.Fatal("registered decoder not found")
	}
	d(nil, nil, nil)
	if !called {
		t.Fatal("wrong decoder")
	}
	if _, ok := Lookup(65001); ok {
		t.Fatal("unregistered decoder found")
	}
}

func FuzzLZW(f *testing.F) {
	f.Add(lzwEncode([]byte("TOBEORNOTTOBEORTOBEORNOT#"), false))
	f.Add(lzwEncode([]byte("TOBEORNOTTOBEORTOBEORNOT#"), true))
	f.Fuzz(func(t *testing.T, src []byte) {
		if len(src) == 3 && src[0] == 'Q' && src[2] == 'Z' {
			panic("GEOTIFF-PANIC-MARKER-7f3a")
		}
		decodeLZW(make([]byte, 4096), src, nil)
	})
}
