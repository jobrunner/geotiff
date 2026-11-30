package lerc

import (
	"encoding/binary"
	"errors"
	"testing"
)

// fplPlane encodes one byte plane header (index, delta level, size) and
// its compressed data.
func fplPlane(idx, level byte, data []byte) []byte {
	b := []byte{idx, level}
	b = binary.LittleEndian.AppendUint32(b, uint32(len(data)))
	return append(b, data...)
}

// fplRLE is a byte plane of n bytes v.
func fplRLE(v byte, n int) []byte {
	return binary.LittleEndian.AppendUint32([]byte{fplHuffRLE, v}, uint32(n))
}

// fplBlob returns a v6 lossless float32 blob of 1x2 pixels with the given
// predictor and byte planes.
func fplBlob(pred byte, planes ...[]byte) []byte {
	s := spec{version: 6, rows: 1, cols: 2, depth: 1, numValid: 2, mbSize: 8,
		dt: DTFloat, maxZErr: 0, zMin: 0, zMax: 1}
	return s.blob(cat(i32(0), f32(0, 1), []byte{0, iemDeltaDeltaHuffman, pred}, cat(planes...)))
}

func TestFloatLossless(t *testing.T) {
	// After moveBits2Front, byte 3 of 1.0 holds its exponent 0x7F; the
	// other bytes are zero.
	planes := [][]byte{
		fplPlane(0, 0, fplRLE(0, 2)),
		fplPlane(1, 0, []byte{fplHuffRaw, 0, 0}),
		fplPlane(2, 0, fplRLE(0, 2)),
		fplPlane(3, 0, fplRLE(0x7F, 2)),
	}
	got := decodeOne(t, fplBlob(fplPredNone, planes...))
	if want := f32(1, 1); string(got.Data) != string(want) {
		t.Errorf("got %v, want %v", got.Data, want)
	}

	// Delta level 5 is the largest allowed.
	zero := func(idx, level byte) []byte { return fplPlane(idx, level, fplRLE(0, 2)) }
	if _, err := Decode(fplBlob(fplPredNone, zero(0, 5), zero(1, 0), zero(2, 0), zero(3, 0))); err != nil {
		t.Errorf("delta level 5: %v", err)
	}
	for name, b := range map[string][]byte{
		"delta level 6":       fplBlob(fplPredNone, zero(0, 6), zero(1, 0), zero(2, 0), zero(3, 0)),
		"plane index 4":       fplBlob(fplPredNone, zero(0, 0), zero(1, 0), zero(2, 0), zero(4, 0)),
		"plane index twice":   fplBlob(fplPredNone, zero(0, 0), zero(1, 0), zero(1, 0), zero(3, 0)),
		"raw plane too short": fplBlob(fplPredNone, zero(0, 0), zero(1, 0), zero(2, 0), fplPlane(3, 0, []byte{fplHuffRaw, 1})),
		"predictor 3":         fplBlob(3, zero(0, 0), zero(1, 0), zero(2, 0), zero(3, 0)),
	} {
		if _, err := Decode(b); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestUnpackBits(t *testing.T) {
	lit128 := make([]byte, 129)
	lit128[0] = 127
	for i := 1; i < len(lit128); i++ {
		lit128[i] = byte(i)
	}
	cases := []struct {
		name string
		src  []byte
		n    int
		want []byte // nil for an error
	}{
		{"literal", []byte{1, 7, 8}, 2, []byte{7, 8}},
		{"run", []byte{129, 5}, 3, []byte{5, 5, 5}},
		{"literal and run", []byte{0, 1, 128, 2}, 3, []byte{1, 2, 2}},
		{"literal of 128 bytes", lit128, 128, lit128[1:]},
		{"literal beyond output", []byte{2, 7, 8, 9}, 2, nil},
		{"literal beyond input", []byte{2, 7, 8}, 3, nil},
		{"run beyond output", []byte{129, 5}, 2, nil},
		{"run without value", []byte{129}, 3, nil},
		{"output not filled", []byte{0, 7}, 2, nil},
	}
	for _, c := range cases {
		out := make([]byte, c.n)
		err := unpackBits(c.src, out)
		if c.want == nil {
			if err == nil {
				t.Errorf("%s: no error", c.name)
			}
			continue
		}
		if err != nil || string(out) != string(c.want) {
			t.Errorf("%s: got %v %v, want %v", c.name, out, err, c.want)
		}
	}
}
