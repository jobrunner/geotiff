package codec

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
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
	// 16 KiB of noise, twice: the repeat needs matches 16 KiB back, more
	// than the minimum dictionary of 4 KiB.
	noise := make([]byte, 16<<10)
	x := uint32(1)
	for i := range noise {
		x = x*1664525 + 1013904223
		noise[i] = byte(x >> 24)
	}
	want := append(append([]byte(nil), noise...), noise...)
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
	if !errors.Is(decodeErr, ErrCorrupt) {
		t.Fatalf("error %v, want ErrCorrupt (image larger than its block)", decodeErr)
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
		if !errors.Is(unwrapErr, ErrTooLarge) || errors.Is(unwrapErr, ErrCorrupt) {
			t.Errorf("kind %d: error %v, want ErrTooLarge", kind, unwrapErr)
		}
		if n > 6<<20 {
			t.Errorf("kind %d: allocated %d bytes, want at most 6 MiB", kind, n)
		}
	}
}

// progressiveJPEG is a 16x16 YCbCr progressive JPEG written by GDAL
// (gdal_translate -of JPEG -co PROGRESSIVE=ON).
const progressiveJPEG = "" +
	"ffd8ffe000104a46494600010100000100010000ffdb00430008060607060508" +
	"0707070909080a0c140d0c0b0b0c1912130f141d1a1f1e1d1a1c1c20242e2720" +
	"222c231c1c2837292c30313434341f27393d38323c2e333432ffdb0043010909" +
	"090c0b0c180d0d1832211c213232323232323232323232323232323232323232" +
	"323232323232323232323232323232323232323232323232323232323232ffc2" +
	"0011080010001003012200021101031101ffc400150001010000000000000000" +
	"0000000000000003ffc40014010100000000000000000000000000000004ffda" +
	"000c03010002100310000001b070bfffc4001410010000000000000000000000" +
	"0000000020ffda00080101000105021fffc40014110100000000000000000000" +
	"000000000000ffda0008010301013f017fffc400141101000000000000000000" +
	"00000000000000ffda0008010201013f017fffc4001410010000000000000000" +
	"0000000000000020ffda0008010100063f021fffc40014100100000000000000" +
	"000000000000000020ffda0008010100013f211fffda000c0301000200030000" +
	"0010fbffc40014110100000000000000000000000000000000ffda0008010301" +
	"013f107fffc40014110100000000000000000000000000000000ffda00080102" +
	"01013f107fffc40014100100000000000000000000000000000020ffda000801" +
	"0100013f101fffd9"

// TestJPEGLargerThanBlock rejects valid JPEGs one pixel wider or taller
// than their block, even without a memory limit. A last strip may be as
// tall as the nominal block height.
func TestJPEGLargerThanBlock(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 17, 16)), nil); err != nil {
		t.Fatal(err)
	}
	p := &Params{Width: 16, Height: 16, SamplesPerPixel: 1, BitsPerSample: 8}
	if err := decodeJPEG(make([]byte, 256), buf.Bytes(), p); err == nil {
		t.Error("17x16 in a 16x16 block: no error")
	}
	buf.Reset()
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 16, 16)), nil); err != nil {
		t.Fatal(err)
	}
	last := &Params{Width: 16, Height: 12, BlockHeight: 16, SamplesPerPixel: 1, BitsPerSample: 8}
	if err := decodeJPEG(make([]byte, 16*12), buf.Bytes(), last); err != nil {
		t.Errorf("16x16 in a last strip of 12 of 16 rows: %v", err)
	}
	last.BlockHeight = 12
	if err := decodeJPEG(make([]byte, 16*12), buf.Bytes(), last); err == nil {
		t.Error("16x16 in a block of 12 rows: no error")
	}
}

// TestJPEGProgressiveBounded declares 1024x1024 pixels in the frame header
// of a progressive YCbCr JPEG in a 1024x1024 block with an 8 MiB limit.
// image/jpeg allocates up to 15 bytes per pixel for such a frame (planes
// and coefficients), so it must be rejected before decoding.
func TestJPEGProgressiveBounded(t *testing.T) {
	src, err := hex.DecodeString(progressiveJPEG)
	if err != nil {
		t.Fatal(err)
	}
	sof := bytes.Index(src, []byte{0xFF, 0xC2})
	if sof < 0 {
		t.Fatal("no SOF2 marker")
	}
	binary.BigEndian.PutUint16(src[sof+5:], 1024)
	binary.BigEndian.PutUint16(src[sof+7:], 1024)
	p := &Params{Width: 1024, Height: 1024, SamplesPerPixel: 3, BitsPerSample: 8, MaxBytes: 8 << 20}
	dst := make([]byte, 1024*1024*3)
	decodeErr := error(nil)
	n := allocated(func() { decodeErr = decodeJPEG(dst, src, p) })
	if !errors.Is(decodeErr, ErrTooLarge) || errors.Is(decodeErr, ErrCorrupt) {
		t.Fatalf("error %v, want ErrTooLarge", decodeErr)
	}
	if n > 4<<20 {
		t.Errorf("rejecting the frame allocated %d bytes, want at most 4 MiB", n)
	}
}

// TestLERCUnwrapZSTDFrames unwraps one Zstandard frame with a content size
// through the shared decoder, and two frames whose total exceeds the
// limit although the first frame's content size does not.
func TestLERCUnwrapZSTDFrames(t *testing.T) {
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	half := bytes.Repeat([]byte("lerc"), 128<<10) // 512 KiB
	one := enc.EncodeAll(half, nil)
	out, err := unwrapLERC(one, 2, &Params{MaxBytes: 768 << 10})
	if err != nil || !bytes.Equal(out, half) {
		t.Fatalf("one frame: %d bytes, error %v", len(out), err)
	}
	two := append(append([]byte(nil), one...), one...)
	if _, err := unwrapLERC(two, 2, &Params{MaxBytes: 768 << 10}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("two frames above the limit: error %v, want ErrTooLarge", err)
	}
	out, err = unwrapLERC(two, 2, &Params{MaxBytes: 2 << 20})
	if err != nil || len(out) != 2*len(half) {
		t.Fatalf("two frames: %d bytes, error %v", len(out), err)
	}
}

// TestZSTDWindowErrTooLarge decodes a stream that needs a 8 MiB window
// into a block with a 1 MiB limit: valid data, reported as ErrTooLarge.
func TestZSTDWindowErrTooLarge(t *testing.T) {
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf, zstd.WithWindowSize(8<<20))
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1<<20)
	for i := range chunk {
		chunk[i] = byte(i * 7 % 253)
	}
	for i := 0; i < 16; i++ {
		if _, err := zw.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	err = decodeZSTD(make([]byte, 4096), buf.Bytes(), &Params{MaxBytes: 1 << 20})
	if !errors.Is(err, ErrTooLarge) || errors.Is(err, ErrCorrupt) {
		t.Fatalf("error %v, want ErrTooLarge", err)
	}
}

// TestZSTDDamagedErrCorrupt damages the first block of a stream that fits
// its 4 KiB destination. Since DecodeAll errors fall back to streaming,
// damage must still be reported as ErrCorrupt, not as ErrTooLarge, on
// every architecture.
func TestZSTDDamagedErrCorrupt(t *testing.T) {
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderCRC(false))
	if err != nil {
		t.Fatal(err)
	}
	plain := make([]byte, 4096)
	for i := range plain {
		plain[i] = byte(i * 13 % 251)
	}
	src := enc.EncodeAll(plain, nil)
	// Keep the frame and block headers (at most 17 bytes), damage the
	// compressed block.
	if len(src) < 40 {
		t.Fatalf("stream of %d bytes too short to damage", len(src))
	}
	for i := 20; i < len(src)-4; i++ {
		src[i] ^= 0xA5
	}
	err = decodeZSTD(make([]byte, len(plain)), src, &Params{MaxBytes: 1 << 20})
	if !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrTooLarge) {
		t.Fatalf("error %v, want ErrCorrupt", err)
	}
}

// TestZSTDStreamNoLimit decodes the start of a stream larger than its
// block without a memory limit (MaxBytes 0): the window may then be as
// large as the stream needs.
func TestZSTDStreamNoLimit(t *testing.T) {
	enc, err := zstd.NewWriter(nil, zstd.WithWindowSize(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	plain := make([]byte, 2<<20)
	for i := range plain {
		plain[i] = byte(i * 13 % 251)
	}
	dst := make([]byte, 4096)
	if err := decodeZSTD(dst, enc.EncodeAll(plain, nil), &Params{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(dst, plain[:len(dst)]) {
		t.Error("the start of the stream was not decoded")
	}
}

// TestImageSizeLimitBoundary accepts a baseline gray JPEG whose buffers
// take exactly MaxBytes and rejects it one byte below.
func TestImageSizeLimitBoundary(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 16, 16)), nil); err != nil {
		t.Fatal(err)
	}
	p := &Params{Width: 16, Height: 16, SamplesPerPixel: 1, BitsPerSample: 8, MaxBytes: 256}
	if err := decodeJPEG(make([]byte, 256), buf.Bytes(), p); err != nil {
		t.Errorf("buffers of exactly MaxBytes: %v", err)
	}
	p.MaxBytes = 255
	if err := decodeJPEG(make([]byte, 256), buf.Bytes(), p); !errors.Is(err, ErrTooLarge) {
		t.Errorf("buffers above MaxBytes: error %v, want ErrTooLarge", err)
	}
}

// TestLERCUnwrapLimitBoundary unwraps a Deflate layer of exactly the
// limit and rejects it one byte below.
func TestLERCUnwrapLimitBoundary(t *testing.T) {
	var def bytes.Buffer
	fw := zlib.NewWriter(&def)
	if _, err := fw.Write(make([]byte, 64<<10)); err != nil {
		t.Fatal(err)
	}
	if err := fw.Close(); err != nil {
		t.Fatal(err)
	}
	if out, err := unwrapLERC(def.Bytes(), 1, &Params{MaxBytes: 64 << 10}); err != nil || len(out) != 64<<10 {
		t.Errorf("exactly the limit: %d bytes, error %v", len(out), err)
	}
	if _, err := unwrapLERC(def.Bytes(), 1, &Params{MaxBytes: 64<<10 - 1}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("one byte above the limit: error %v, want ErrTooLarge", err)
	}
}
