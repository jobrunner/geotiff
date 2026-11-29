package codec

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/jobrunner/geotiff/lerc"
)

// TestLERCValidity checks the validity bitmap decodeLERC reports in
// Params.Valid for the layouts GDAL writes.
func TestLERCValidity(t *testing.T) {
	cases := []struct {
		file     string
		spp      int
		bits     int
		format   uint16
		wantNil  bool
		combined bool // one blob per sample: valid if any blob is valid
	}{
		{file: "v4_float32_d1_none_lossless.lerc2", spp: 1, bits: 32, format: 3, wantNil: true},
		{file: "v4_float32_d1_circle_lossless.lerc2", spp: 1, bits: 32, format: 3},
		{file: "v4_float32_d3_circle_lossless.lerc2", spp: 3, bits: 32, format: 3},
		{file: "v4_uint16_d3_circle_lossless.lerc2", spp: 3, bits: 16, format: 1},
		// Byte data with unassociated alpha: the mask becomes the alpha
		// sample and no bitmap is reported.
		{file: "v4_uint8_d3_circle_lossless.lerc2", spp: 4, bits: 8, format: 1, wantNil: true},
		{file: "v6_float32_3bands_maskperband.lerc2", spp: 3, bits: 32, format: 3, combined: true},
		{file: "v6_float32_3bands_sharedmask.lerc2", spp: 3, bits: 32, format: 3, combined: true},
		{file: "v6_int16_3bands_maskperband.lerc2", spp: 3, bits: 16, format: 2, combined: true},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			src, err := os.ReadFile(filepath.Join("../lerc/testdata/gen", c.file))
			if err != nil {
				t.Fatal(err)
			}
			blobs, err := lerc.Decode(src)
			if err != nil {
				t.Fatal(err)
			}
			w, h := blobs[0].Width, blobs[0].Height
			p := &Params{Compression: LERC, Width: w, Height: h, SamplesPerPixel: c.spp,
				BitsPerSample: c.bits, SampleFormat: c.format}
			dst := make([]byte, w*h*c.spp*c.bits/8)
			if err := decodeLERC(dst, src, p); err != nil {
				t.Fatal(err)
			}
			if c.wantNil {
				if p.Valid != nil {
					t.Fatalf("Valid = %d words, want nil", len(p.Valid))
				}
				return
			}
			if len(p.Valid) != (w*h+63)/64 {
				t.Fatalf("Valid has %d words, want %d", len(p.Valid), (w*h+63)/64)
			}
			if r := w * h % 64; r != 0 && p.Valid[len(p.Valid)-1]>>r != 0 {
				t.Errorf("bits beyond the last pixel are set: %#x", p.Valid[len(p.Valid)-1])
			}
			if c.combined && len(blobs) != c.spp {
				t.Fatalf("%d blobs, want %d", len(blobs), c.spp)
			}
			partly := 0
			for i := 0; i < w*h; i++ {
				want, all := false, true
				for _, b := range blobs {
					v := b.Mask == nil || b.Mask[i] != 0
					want = want || v
					all = all && v
				}
				if want && !all {
					partly++
				}
				if got := p.Valid[i/64]&(1<<(i%64)) != 0; got != want {
					t.Fatalf("pixel %d: valid %v, want %v", i, got, want)
				}
			}
			if c.file == "v6_float32_3bands_maskperband.lerc2" && partly == 0 {
				t.Error("fixture has no partly valid pixel; the combination rule is untested")
			}
		})
	}
}

func TestMaskBitmap(t *testing.T) {
	ones := func(n int) []byte { return bytes.Repeat([]byte{1}, n) }
	const n = 65 // one full word and one bit
	if got := maskBitmap(n, ones(n)); got != nil {
		t.Errorf("all-ones mask: %x, want nil", got)
	}
	if got := maskBitmap(n, nil, make([]byte, n)); got != nil {
		t.Errorf("nil mask among others: %x, want nil", got)
	}
	a, b := ones(n), ones(n)
	a[3], b[64] = 0, 0 // complementary holes: every pixel has a valid sample
	if got := maskBitmap(n, a, b); got != nil {
		t.Errorf("complementary masks: %x, want nil", got)
	}
	b[3] = 0
	got := maskBitmap(n, a, b)
	if len(got) != 2 || got[0] != ^uint64(1<<3) || got[1] != 1 {
		t.Errorf("pixel 3 invalid in both masks: %x", got)
	}
	got = maskBitmap(n, b)
	if len(got) != 2 || got[0] != ^uint64(1<<3) || got[1] != 0 {
		t.Errorf("single mask with holes at 3 and 64: %x", got)
	}
}

func TestNonZeroBits(t *testing.T) {
	for _, c := range []struct{ in, want uint64 }{
		{0, 0}, {1, 1}, {0x0100000000000000, 0x80}, {0x8000000000000080, 0x81},
		{0x0101010101010101, 0xff}, {0xff00ff00ff00ff00, 0xaa}, {0x007f000000000200, 0x42},
	} {
		if got := nonZeroBits(c.in); got != c.want {
			t.Errorf("nonZeroBits(%#x) = %#x, want %#x", c.in, got, c.want)
		}
	}
}
