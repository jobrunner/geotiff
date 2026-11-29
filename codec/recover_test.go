package codec

import (
	"bytes"
	"image"
	"image/jpeg"
	"strings"
	"testing"

	"github.com/klauspost/compress/flate"
	"github.com/klauspost/compress/zlib"
	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

func compressWith(t *testing.T, name string, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	var w interface {
		Write([]byte) (int, error)
		Close() error
	}
	var err error
	switch name {
	case "zlib":
		w = zlib.NewWriter(&buf)
	case "flate":
		w, err = flate.NewWriter(&buf, flate.DefaultCompression)
	case "zstd":
		w, err = zstd.NewWriter(&buf)
	case "xz":
		w, err = xz.WriterConfig{CheckSum: xz.None}.NewWriter(&buf)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestRecovered checks that the stream decoders report output that is
// shorter than the block in Params.Recovered and leave the field nil for
// complete data. The decoded bytes are the same either way.
func TestRecovered(t *testing.T) {
	const size = 4096
	full := bytes.Repeat([]byte{7}, size)
	short := full[:3000]
	cases := []struct {
		name        string
		comp        uint16
		short, full []byte
		want        string
	}{
		{"none", None, short, full, "uncompressed data ended after 3000 of 4096 bytes, rest filled with zeros"},
		{"packbits", PackBits, []byte{0x81, 7}, bytes.Repeat([]byte{0x81, 7}, 32), "packbits stream ended after 128 of 4096 bytes"},
		{"lzw", LZW, lzwEncode(short, false), lzwEncode(full, false), "lzw stream ended after 3000 of 4096 bytes"},
		{"zlib", Deflate, compressWith(t, "zlib", short), compressWith(t, "zlib", full), "deflate stream ended after 3000 of 4096 bytes"},
		{"raw deflate", AdobeDeflate, compressWith(t, "flate", short), compressWith(t, "flate", full), "deflate stream ended after 3000 of 4096 bytes"},
		{"zstd", ZSTD, compressWith(t, "zstd", short), compressWith(t, "zstd", full), "zstd stream ended after 3000 of 4096 bytes"},
		{"lzma", LZMA, compressWith(t, "xz", short), compressWith(t, "xz", full), "lzma stream ended after 3000 of 4096 bytes"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dec, ok := Lookup(c.comp)
			if !ok {
				t.Fatalf("no decoder for %d", c.comp)
			}
			dst := make([]byte, size)
			p := &Params{Compression: c.comp}
			if err := dec(dst, c.short, p); err != nil {
				t.Fatal(err)
			}
			if len(p.Recovered) != 1 || !strings.Contains(p.Recovered[0], c.want) {
				t.Errorf("short data: Recovered %q, want one entry containing %q", p.Recovered, c.want)
			}
			if !bytes.Equal(dst[:128], full[:128]) || dst[size-1] != 0 {
				t.Error("short data: decoded bytes changed")
			}
			p = &Params{Compression: c.comp}
			if err := dec(dst, c.full, p); err != nil {
				t.Fatal(err)
			}
			if p.Recovered != nil {
				t.Errorf("complete data: Recovered %q", p.Recovered)
			}
			if !bytes.Equal(dst, full) {
				t.Error("complete data: decoded bytes differ")
			}
		})
	}
}

// TestRecoveredZSTDLonger checks that a zstd stream holding more than the
// block is cut at the block size without a recovery, like libtiff does.
func TestRecoveredZSTDLonger(t *testing.T) {
	src := compressWith(t, "zstd", bytes.Repeat([]byte{7}, 8192))
	dst := make([]byte, 4096)
	p := &Params{}
	if err := decodeZSTD(dst, src, p); err != nil {
		t.Fatal(err)
	}
	if p.Recovered != nil {
		t.Errorf("Recovered %q", p.Recovered)
	}
}

// TestRecoveredCCITT checks that CCITT decoder diagnostics are reported
// while the decoded rows stay as before (white where nothing was decoded).
func TestRecoveredCCITT(t *testing.T) {
	// G4, 8x2 pixels: a V0 code finishes the first row, then the data
	// ends.
	dst := []byte{0xff, 0xff}
	p := &Params{Compression: CCITTFax4, Width: 8, Height: 2, SamplesPerPixel: 1, BitsPerSample: 1}
	if err := decodeCCITT(dst, []byte{0x80}, p); err != nil {
		t.Fatal(err)
	}
	if dst[0] != 0 || dst[1] != 0 {
		t.Errorf("decoded % x, want 00 00", dst)
	}
	if len(p.Recovered) != 1 || !strings.HasPrefix(p.Recovered[0], "ccitt: ") || strings.Contains(p.Recovered[0], "\n") {
		t.Errorf("Recovered %q, want one ccitt entry", p.Recovered)
	}
	// Two complete white rows (V0, V0) followed by EOFB.
	p = &Params{Compression: CCITTFax4, Width: 8, Height: 2, SamplesPerPixel: 1, BitsPerSample: 1}
	if err := decodeCCITT(dst, []byte{0xc0, 0x04, 0x00, 0x40}, p); err != nil {
		t.Fatal(err)
	}
	if p.Recovered != nil {
		t.Errorf("complete data: Recovered %q", p.Recovered)
	}
}

// TestImageSmallerThanBlock checks that JPEG and WebP images with fewer
// columns or rows than the block are reported in Params.Recovered (libtiff
// warns about such JPEG data and leaves the rest of the block zero), and
// that images of the block size or a last strip of the nominal block
// height are not.
func TestImageSmallerThanBlock(t *testing.T) {
	encode := func(w, h int) []byte {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, w, h)), nil); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	cases := []struct {
		w, h       int // JPEG size
		height, bh int // Params.Height and BlockHeight
		want       string
	}{
		{16, 12, 16, 16, "jpeg image of 16x12 pixels is smaller than the 16x16 block, rest filled with zeros"},
		{8, 16, 16, 16, "jpeg image of 8x16 pixels is smaller than the 16x16 block, rest filled with zeros"},
		{16, 16, 16, 16, ""},
		{16, 16, 12, 16, ""}, // last strip stored with the nominal height
		{16, 12, 12, 16, ""}, // last strip stored with its own height
	}
	for _, c := range cases {
		p := &Params{Width: 16, Height: c.height, BlockHeight: c.bh, SamplesPerPixel: 1, BitsPerSample: 8}
		if err := decodeJPEG(make([]byte, 16*c.height), encode(c.w, c.h), p); err != nil {
			t.Fatalf("%dx%d JPEG: %v", c.w, c.h, err)
		}
		if c.want == "" && p.Recovered != nil || c.want != "" && (len(p.Recovered) != 1 || p.Recovered[0] != c.want) {
			t.Errorf("%dx%d JPEG in %d of %d rows: Recovered %q, want %q", c.w, c.h, c.height, c.bh, p.Recovered, c.want)
		}
	}
	// WebP shares the copy into the block.
	p := &Params{Width: 16, Height: 16, SamplesPerPixel: 4, BitsPerSample: 8}
	if err := copyImage(make([]byte, 16*16*4), image.NewNRGBA(image.Rect(0, 0, 16, 15)), p, "webp"); err != nil {
		t.Fatal(err)
	}
	if want := "webp image of 16x15 pixels is smaller than the 16x16 block, rest filled with zeros"; len(p.Recovered) != 1 || p.Recovered[0] != want {
		t.Errorf("16x15 WebP: Recovered %q, want %q", p.Recovered, want)
	}
}
