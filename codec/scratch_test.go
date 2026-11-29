package codec

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"runtime"
	"testing"

	"github.com/klauspost/compress/zlib"
	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

// allocated returns the bytes fn allocates on the heap.
func allocated(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// TestZSTDOutputBounded decodes a stream of 64 MiB of repeated data
// without a frame content size into a 4 KiB block. The decoder must stop at the end
// of dst instead of inflating the whole stream into memory.
func TestZSTDOutputBounded(t *testing.T) {
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf, zstd.WithWindowSize(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1<<20)
	for i := range chunk {
		chunk[i] = byte(i % 251)
	}
	for i := 0; i < 64; i++ {
		if _, err := zw.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	src := buf.Bytes()
	dst := make([]byte, 4096)
	decodeErr := error(nil)
	n := allocated(func() { decodeErr = decodeZSTD(dst, src, &Params{MaxBytes: 16 << 20}) })
	if decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if !bytes.Equal(dst, chunk[:len(dst)]) {
		t.Error("the start of the stream was not decoded")
	}
	if n > 16<<20 {
		t.Errorf("decoding into 4 KiB allocated %d bytes, want at most 16 MiB", n)
	}
}

// TestLZMADictionaryBounded decodes an xz stream whose LZMA2 filter
// announces a 4 GiB dictionary. The dictionary never needs to be larger
// than the block, so the decoder must not allocate what the header claims.
func TestLZMADictionaryBounded(t *testing.T) {
	want := bytes.Repeat([]byte("geotiff "), 512)
	var buf bytes.Buffer
	zw, err := xz.WriterConfig{DictCap: 1 << 16, CheckSum: xz.None}.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zw.Write(want); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	src := buf.Bytes()
	// Block header: size, flags, filter id 0x21, property size 1, property.
	if src[14] != 0x21 || src[15] != 1 {
		t.Fatalf("unexpected block header % x", src[12:20])
	}
	src[16] = 40 // 4 GiB - 1
	dst := make([]byte, len(want))
	decodeErr := error(nil)
	n := allocated(func() { decodeErr = decodeLZMA(dst, src, &Params{}) })
	if decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if !bytes.Equal(dst, want) {
		t.Fatal("decoded data differs")
	}
	if n > 16<<20 {
		t.Errorf("decoding %d bytes allocated %d bytes, want at most 16 MiB", len(want), n)
	}
}

// TestJPEGDimensionsBounded patches the frame header of a 16x16 JPEG to
// 20000x20000 pixels. The image buffer of that size exceeds MaxBytes, so
// the decoder must fail before allocating it.
func TestJPEGDimensionsBounded(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 16, 16)), nil); err != nil {
		t.Fatal(err)
	}
	src := buf.Bytes()
	sof := bytes.Index(src, []byte{0xFF, 0xC0})
	if sof < 0 {
		t.Fatal("no SOF0 marker")
	}
	binary.BigEndian.PutUint16(src[sof+5:], 20000)
	binary.BigEndian.PutUint16(src[sof+7:], 20000)
	p := &Params{Width: 16, Height: 16, SamplesPerPixel: 1, BitsPerSample: 8, MaxBytes: 16 << 20}
	decodeErr := error(nil)
	n := allocated(func() { decodeErr = decodeJPEG(make([]byte, 256), src, p) })
	if decodeErr == nil {
		t.Fatal("no error")
	}
	if n > 16<<20 {
		t.Errorf("rejecting the image allocated %d bytes, want at most 16 MiB", n)
	}
}

// TestLERCUnwrapBounded unwraps a Zstandard and a Deflate layer that
// inflate to 8 MiB with a block memory limit of 1 MiB: an error, not an
// 8 MiB buffer.
func TestLERCUnwrapBounded(t *testing.T) {
	big := make([]byte, 8<<20)
	zenc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	var def bytes.Buffer
	fw := zlib.NewWriter(&def)
	if _, err := fw.Write(big); err != nil {
		t.Fatal(err)
	}
	if err := fw.Close(); err != nil {
		t.Fatal(err)
	}
	for kind, src := range map[uint32][]byte{1: def.Bytes(), 2: zenc.EncodeAll(big, nil)} {
		var unwrapErr error
		n := allocated(func() { _, unwrapErr = unwrapLERC(src, kind, &Params{MaxBytes: 1 << 20}) })
		if unwrapErr == nil {
			t.Errorf("kind %d: no error", kind)
		}
		if n > 6<<20 {
			t.Errorf("kind %d: allocated %d bytes, want at most 6 MiB", kind, n)
		}
	}
}
