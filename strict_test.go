package geotiff

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"strings"
	"sync"
	"testing"
)

func zlibBytes(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// checkRecovery reads pixel (col, row) of data in tolerant and in strict
// mode. Tolerant mode returns want and records one diagnostic containing
// every string of diag; strict mode fails with ErrFormat.
func checkRecovery(t *testing.T, data []byte, col, row int, want float64, diag ...string) {
	t.Helper()
	ds := openBuilt(t, data)
	s, err := ds.SamplePixel(bg, col, row)
	if err != nil {
		t.Fatalf("tolerant read: %v", err)
	}
	if s.Values[0] != want {
		t.Errorf("tolerant read: value %v, want %v", s.Values[0], want)
	}
	d := ds.Diagnostics()
	if len(d) != 1 {
		t.Fatalf("diagnostics %q, want one entry", d)
	}
	for _, sub := range diag {
		if !strings.Contains(d[0], sub) {
			t.Errorf("diagnostic %q does not contain %q", d[0], sub)
		}
	}
	// A second read is served from the cache and adds nothing.
	if _, err := ds.SamplePixel(bg, col, row); err != nil {
		t.Fatal(err)
	}
	if n := len(ds.Diagnostics()); n != 1 {
		t.Errorf("%d diagnostics after a cached read, want 1", n)
	}

	strict := openBuilt(t, data, WithStrictDecoding())
	if _, err := strict.SamplePixel(bg, col, row); !errors.Is(err, ErrFormat) {
		t.Errorf("strict read: %v, want ErrFormat", err)
	}
}

func TestStrictTruncatedDeflate(t *testing.T) {
	short := zlibBytes(t, bytes.Repeat([]byte{7}, 3000))
	data := buildTIFF(t, testIFD{w: 64, h: 64, spp: 1, bits: 8, photometric: 1, compression: 8, strip: short})
	// Pixel (63, 63) lies beyond the 3000 decoded bytes.
	checkRecovery(t, data, 63, 63, 0, "image 0", "block 0", "deflate", "3000 of 4096 bytes")

	// A stream cut off in the middle is recovered the same way.
	full := zlibBytes(t, bytes.Repeat([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13}, 400))
	data = buildTIFF(t, testIFD{w: 64, h: 64, spp: 1, bits: 8, photometric: 1, compression: 8, strip: full[:len(full)/2]})
	checkRecovery(t, data, 63, 63, 0, "block 0", "deflate")

	// A complete stream is not a recovery, in either mode.
	data = buildTIFF(t, testIFD{w: 64, h: 64, spp: 1, bits: 8, photometric: 1, compression: 8,
		strip: zlibBytes(t, bytes.Repeat([]byte{7}, 4096))})
	for _, opts := range [][]Option{nil, {WithStrictDecoding()}} {
		ds := openBuilt(t, data, opts...)
		if s, err := ds.SamplePixel(bg, 63, 63); err != nil || s.Values[0] != 7 {
			t.Fatalf("complete stream: %v, %v", s.Values, err)
		}
		if d := ds.Diagnostics(); len(d) != 0 {
			t.Fatalf("complete stream: diagnostics %q", d)
		}
	}
}

func TestStrictShortUncompressed(t *testing.T) {
	data := buildTIFF(t, testIFD{w: 64, h: 64, spp: 1, bits: 8, photometric: 1, strip: bytes.Repeat([]byte{5}, 100)})
	checkRecovery(t, data, 63, 63, 0, "block 0", "100 of 4096 bytes")
}

func TestStrictShortJPEG(t *testing.T) {
	// A 64x40 JPEG of grey 200 in a 64x64 strip: rows 40..63 stay zero.
	img := image.NewGray(image.Rect(0, 0, 64, 40))
	for i := range img.Pix {
		img.Pix[i] = 200
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	data := buildTIFF(t, testIFD{w: 64, h: 64, spp: 1, bits: 8, photometric: 1, compression: 7, strip: buf.Bytes()})
	checkRecovery(t, data, 63, 63, 0, "block 0", "jpeg image of 64x40 pixels is smaller than the 64x64 block")
	ds := openBuilt(t, data)
	if s, err := ds.SamplePixel(bg, 0, 0); err != nil || s.Values[0] != 200 {
		t.Errorf("pixel (0, 0) of the JPEG: %v, %v", s.Values, err)
	}
}

func TestStrictShortPackBits(t *testing.T) {
	// A replicate run of 128 bytes of value 5.
	data := buildTIFF(t, testIFD{w: 64, h: 64, spp: 1, bits: 8, photometric: 1, compression: 32773, strip: []byte{0x81, 5}})
	checkRecovery(t, data, 63, 63, 0, "block 0", "packbits", "128 of 4096 bytes")
}

func TestStrictShortLZW(t *testing.T) {
	// Clear code, literal 5, end of information: one byte of output
	// (9-bit codes 256, 5, 257, MSB first).
	data := buildTIFF(t, testIFD{w: 64, h: 64, spp: 1, bits: 8, photometric: 1, compression: 5,
		strip: []byte{0x80, 0x01, 0x60, 0x20}})
	checkRecovery(t, data, 63, 63, 0, "block 0", "lzw", "1 of 4096 bytes")
}

// patchTag sets the value (or offset) field of tag id in the first IFD of a
// classic little-endian TIFF.
func patchTag(t *testing.T, data []byte, id uint16, v uint32) {
	t.Helper()
	le := binary.LittleEndian
	off := le.Uint32(data[4:])
	n := int(le.Uint16(data[off:]))
	for i := 0; i < n; i++ {
		e := data[int(off)+2+12*i:]
		if le.Uint16(e) == id {
			le.PutUint32(e[8:], v)
			return
		}
	}
	t.Fatalf("tag %d not found", id)
}

func TestStrictBlockBeyondEndOfFile(t *testing.T) {
	data := buildTIFF(t, testIFD{w: 16, h: 16, spp: 1, bits: 8, photometric: 1, fill: 4})
	patchTag(t, data, TagStripByteCounts, uint32(len(data)))
	checkRecovery(t, data, 3, 3, 4, "block 0", "end of the file")
}

func TestStrictCCITTDiagnostic(t *testing.T) {
	// G4, 8x2 pixels: one V0 code finishes the first (white) row, then
	// the data ends before the second row.
	data := buildTIFF(t, testIFD{w: 8, h: 2, spp: 1, bits: 1, photometric: 0, compression: 4, strip: []byte{0x80}})
	checkRecovery(t, data, 7, 1, 0, "block 0", "ccitt")
}

func TestDiagnosticsBounded(t *testing.T) {
	ds := openBuilt(t, buildTIFF(t, testIFD{w: 4, h: 4, spp: 1, bits: 8, photometric: 1}))
	for i := 0; i < maxDiagnostics+1; i++ {
		ds.addDiagnostic(fmt.Sprintf("entry %d", i))
	}
	if d := ds.Diagnostics(); len(d) != maxDiagnostics+1 || d[maxDiagnostics] != "1 more recovery not listed" {
		t.Fatalf("one recovery beyond the limit: last entry %q, want %q", d[len(d)-1], "1 more recovery not listed")
	}
	ds = openBuilt(t, buildTIFF(t, testIFD{w: 4, h: 4, spp: 1, bits: 8, photometric: 1}))
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ds.addDiagnostic(fmt.Sprintf("entry %d", i))
		}(i)
	}
	wg.Wait()
	// 32 recoveries and a final entry counting the 8 that are not listed.
	d := ds.Diagnostics()
	if len(d) != maxDiagnostics+1 || maxDiagnostics != 32 {
		t.Fatalf("%d diagnostics (limit %d), want 33", len(d), maxDiagnostics)
	}
	if d[32] != "8 more recoveries not listed" {
		t.Errorf("last entry %q, want %q", d[32], "8 more recoveries not listed")
	}
	for _, e := range d[:32] {
		if !strings.HasPrefix(e, "entry ") {
			t.Errorf("entry %q is not a recovery", e)
		}
	}
	// At the limit itself nothing is dropped and no marker is added.
	full := openBuilt(t, buildTIFF(t, testIFD{w: 4, h: 4, spp: 1, bits: 8, photometric: 1}))
	for i := 0; i < maxDiagnostics; i++ {
		full.addDiagnostic("entry")
	}
	if d := full.Diagnostics(); len(d) != 32 || d[31] != "entry" {
		t.Errorf("32 recoveries: %d entries, last %q", len(d), d[len(d)-1])
	}
	d[0] = "changed"
	if ds.Diagnostics()[0] == "changed" {
		t.Fatal("Diagnostics returns the internal slice")
	}
}
