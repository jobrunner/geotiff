package geotiff

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/jobrunner/geotiff/codec"
)

// progressiveJPEG16 is a 16x16 YCbCr progressive JPEG written by GDAL
// (gdal_translate -of JPEG -co PROGRESSIVE=ON), 520 bytes.
const progressiveJPEG16 = "" +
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

// buildProgressiveJPEGTIFF returns a 16x16 RGB TIFF with one strip that
// holds the progressive JPEG (compression 7).
func buildProgressiveJPEGTIFF(t *testing.T) []byte {
	t.Helper()
	jpg, err := hex.DecodeString(progressiveJPEG16)
	if err != nil {
		t.Fatal(err)
	}
	data := buildTIFF(t, testIFD{w: 16, h: 16, spp: 3, bits: 8, photometric: 2})
	le := binary.LittleEndian
	ifd := int(le.Uint32(data[4:]))
	var offset int
	found := false
	for i, n := 0, int(le.Uint16(data[ifd:])); i < n; i++ {
		e := data[ifd+2+12*i:]
		switch le.Uint16(e) {
		case TagCompression:
			le.PutUint16(e[8:], codec.JPEG)
			found = true
		case TagStripOffsets:
			offset = int(le.Uint32(e[8:]))
		}
	}
	if !found || offset == 0 {
		t.Fatal("tags not found")
	}
	copy(data[offset:], jpg)
	return data
}

// TestBudgetScratchErrTooLarge decodes a block whose decoder scratch
// (15 bytes per pixel for a progressive YCbCr JPEG, 3840 bytes) exceeds
// the operation budget although the block (768 bytes) and the ReadWindow
// pre-check fit. The error is ErrTooLarge, not corrupt data.
func TestBudgetScratchErrTooLarge(t *testing.T) {
	data := buildProgressiveJPEGTIFF(t)
	// Without a small budget the block decodes.
	ok := openBuilt(t, data)
	if _, err := ok.SamplePixel(bg, 1, 1); err != nil {
		t.Fatalf("default budget: %v", err)
	}
	small := openBuilt(t, data, WithMaxOperationBytes(3000), WithCache(NewCache(0)))
	if _, err := small.SamplePixel(bg, 1, 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("SamplePixel: error %v, want ErrTooLarge", err)
	} else if errors.Is(err, codec.ErrCorrupt) {
		t.Errorf("SamplePixel: error %v must not be corrupt", err)
	}
	if _, err := small.ReadWindow(bg, Window{Width: 16, Height: 16}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("ReadWindow: error %v, want ErrTooLarge", err)
	}
}

// TestBlockOverLimitClassification checks that a block above
// WithMaxBlockBytes or the operation budget matches ErrTooLarge and keeps
// matching ErrUnsupported.
func TestBlockOverLimitClassification(t *testing.T) {
	data := buildTIFF(t, testIFD{w: 16, h: 16, spp: 1, bits: 8})
	for name, opt := range map[string]Option{
		"WithMaxBlockBytes":     WithMaxBlockBytes(100),
		"WithMaxOperationBytes": WithMaxOperationBytes(100),
	} {
		ds := openBuilt(t, data, opt, WithCache(NewCache(0)))
		_, err := ds.SamplePixel(bg, 1, 1)
		if !errors.Is(err, ErrTooLarge) || !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: SamplePixel error %v, want ErrTooLarge and ErrUnsupported", name, err)
		}
	}
}

// TestCompressedBlockOverLimit stores a strip whose compressed size exceeds
// WithMaxBlockBytes although its decoded size fits: the read fails with
// ErrTooLarge and ErrFormat before the strip is read.
func TestCompressedBlockOverLimit(t *testing.T) {
	data := buildTIFF(t, testIFD{w: 8, h: 8, spp: 1, bits: 8, compression: 8, strip: make([]byte, 200)})
	ds := openBuilt(t, data, WithMaxBlockBytes(100), WithCache(NewCache(0)))
	_, err := ds.SamplePixel(bg, 1, 1)
	if !errors.Is(err, ErrTooLarge) || !errors.Is(err, ErrFormat) {
		t.Fatalf("SamplePixel error %v, want ErrTooLarge and ErrFormat", err)
	}
	if want := "compressed block of 200 bytes exceeds the limit of 100"; !strings.Contains(err.Error(), want) {
		t.Errorf("SamplePixel error %q, want it to contain %q", err, want)
	}
}
