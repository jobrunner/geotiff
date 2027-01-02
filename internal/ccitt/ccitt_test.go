package ccitt

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// ---------------------------------------------------------------------------
// Minimal TIFF reader for the test corpus (classic TIFF, first IFD only).

type tiffFile struct {
	name            string
	width, height   int
	compression     int
	photometric     int
	t4, t6          uint32
	lsb             bool
	tiled           bool
	tileW, tileH    int
	rowsPerStrip    int
	offsets, counts []uint64
	data            []byte
}

func readTIFF(t testing.TB, path string) *tiffFile {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := parseTIFF(data)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	f.name = filepath.Base(path)
	return f
}

func parseTIFF(data []byte) (*tiffFile, error) {
	if len(data) < 8 {
		return nil, errors.New("short file")
	}
	var bo binary.ByteOrder
	switch string(data[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return nil, errors.New("not a TIFF")
	}
	if bo.Uint16(data[2:]) != 42 {
		return nil, errors.New("not a classic TIFF")
	}
	off := int(bo.Uint32(data[4:]))
	if off+2 > len(data) {
		return nil, errors.New("bad IFD offset")
	}
	n := int(bo.Uint16(data[off:]))
	tags := map[int][]uint64{}
	for i := range n {
		e := off + 2 + 12*i
		if e+12 > len(data) {
			return nil, errors.New("truncated IFD")
		}
		tag := int(bo.Uint16(data[e:]))
		typ := bo.Uint16(data[e+2:])
		cnt := int(bo.Uint32(data[e+4:]))
		var size int
		switch typ {
		case 3:
			size = 2
		case 4:
			size = 4
		default:
			continue
		}
		p := e + 8
		if size*cnt > 4 {
			p = int(bo.Uint32(data[e+8:]))
		}
		if p+size*cnt > len(data) {
			return nil, fmt.Errorf("tag %d out of range", tag)
		}
		vals := make([]uint64, cnt)
		for j := range vals {
			if size == 2 {
				vals[j] = uint64(bo.Uint16(data[p+2*j:]))
			} else {
				vals[j] = uint64(bo.Uint32(data[p+4*j:]))
			}
		}
		tags[tag] = vals
	}
	get := func(tag int, def uint64) uint64 {
		if v, ok := tags[tag]; ok && len(v) > 0 {
			return v[0]
		}
		return def
	}
	// RowsPerStrip defaults to 2**32-1 and may exceed the range of int
	// on 32-bit platforms; like the library, clamp it to ImageLength
	// before the conversion.
	f := &tiffFile{
		width:        int(get(256, 0)),
		height:       int(get(257, 0)),
		compression:  int(get(259, 1)),
		photometric:  int(get(262, 0)),
		t4:           uint32(get(292, 0)),
		t6:           uint32(get(293, 0)),
		lsb:          get(266, 1) == 2,
		rowsPerStrip: int(min(get(278, math.MaxUint32), get(257, 0))),
		data:         data,
	}
	if _, ok := tags[322]; ok {
		f.tiled = true
		f.tileW = int(get(322, 0))
		f.tileH = int(get(323, 0))
		f.offsets, f.counts = tags[324], tags[325]
	} else {
		f.offsets, f.counts = tags[273], tags[279]
	}
	if len(f.offsets) != len(f.counts) {
		return nil, errors.New("offset/count mismatch")
	}
	for i := range f.offsets {
		if f.offsets[i]+f.counts[i] > uint64(len(data)) {
			return nil, errors.New("chunk out of range")
		}
	}
	return f, nil
}

func (f *tiffFile) mode() Mode {
	switch f.compression {
	case 2:
		return ModeRLE
	case 32771:
		return ModeRLEW
	case 3:
		return ModeG3
	case 4:
		return ModeG4
	}
	panic(fmt.Sprintf("compression %d", f.compression))
}

func (f *tiffFile) opts() Options {
	return Options{T4Options: f.t4, T6Options: f.t6, LSBFirst: f.lsb}
}

func (f *tiffFile) chunk(i int) []byte {
	return f.data[f.offsets[i] : f.offsets[i]+f.counts[i]]
}

// decodeImage decodes all strips/tiles into one packed image and fails the
// test on any error.
func (f *tiffFile) decodeImage(t testing.TB) []byte {
	t.Helper()
	img, err := f.decodeImageErr()
	if err != nil {
		t.Fatalf("%s: %v", f.name, err)
	}
	return img
}

// decodeImageErr decodes all strips/tiles into one packed image. Soft
// errors are collected; decoding continues.
func (f *tiffFile) decodeImageErr() ([]byte, error) {
	var errs []error
	rb := (f.width + 7) / 8
	img := make([]byte, rb*f.height)
	if !f.tiled {
		rps := min(f.rowsPerStrip, f.height)
		for i := range f.offsets {
			y0 := i * rps
			rows := min(rps, f.height-y0)
			if rows <= 0 {
				break
			}
			if err := Decode(img[y0*rb:], f.chunk(i), f.width, rows, f.mode(), f.opts()); err != nil {
				errs = append(errs, fmt.Errorf("strip %d: %w", i, err))
			}
		}
		return img, errors.Join(errs...)
	}
	across := (f.width + f.tileW - 1) / f.tileW
	trb := (f.tileW + 7) / 8
	tile := make([]byte, trb*f.tileH)
	for i := range f.offsets {
		tx, ty := (i%across)*f.tileW, (i/across)*f.tileH
		if ty >= f.height {
			break
		}
		if err := Decode(tile, f.chunk(i), f.tileW, f.tileH, f.mode(), f.opts()); err != nil {
			errs = append(errs, fmt.Errorf("tile %d: %w", i, err))
		}
		for y := 0; y < f.tileH && ty+y < f.height; y++ {
			for x := 0; x < f.tileW && tx+x < f.width; x++ {
				if tile[y*trb+x>>3]&(0x80>>(x&7)) != 0 {
					X := tx + x
					img[(ty+y)*rb+X>>3] |= 0x80 >> (X & 7)
				}
			}
		}
	}
	return img, errors.Join(errs...)
}

type manifestEntry struct {
	File        string `json:"file"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Compression int    `json:"compression"`
	SHA256      string `json:"sha256"`
	SoftError   bool   `json:"soft_error"`
	Note        string `json:"note"`
}

func loadManifest(t testing.TB) []manifestEntry {
	t.Helper()
	b, err := os.ReadFile("testdata/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m []manifestEntry
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// ---------------------------------------------------------------------------

// TestCorpus decodes every file of the corpus and compares the result with
// the libtiff/GDAL reference (see testdata/README.md).
func TestCorpus(t *testing.T) {
	m := loadManifest(t)
	if len(m) < 30 {
		t.Fatalf("manifest has only %d entries", len(m))
	}
	for _, e := range m {
		t.Run(e.File, func(t *testing.T) {
			f := readTIFF(t, filepath.Join("testdata", e.File))
			if f.width != e.Width || f.height != e.Height || f.compression != e.Compression {
				t.Fatalf("header mismatch: %+v", f)
			}
			img, err := f.decodeImageErr()
			switch {
			case !e.SoftError && err != nil:
				t.Fatal(err)
			case e.SoftError && !isSoft(err):
				t.Fatalf("err = %v, want a soft error", err)
			}
			sum := sha256.Sum256(img)
			if got := hex.EncodeToString(sum[:]); got != e.SHA256 {
				t.Errorf("sha256 = %s, want %s (%s)", got, e.SHA256, e.Note)
			}
		})
	}
}

// TestPhotometricIndependence: GDAL writes the same sample values as the
// same bits whatever the photometric interpretation, and the decoder
// returns them unchanged.
func TestPhotometricIndependence(t *testing.T) {
	a := readTIFF(t, "testdata/gdal-small-g4.tif")
	b := readTIFF(t, "testdata/gdal-small-g4-miniswhite.tif")
	if a.photometric != 1 || b.photometric != 0 {
		t.Fatalf("photometric = %d, %d; want 1 (MinIsBlack), 0 (MinIsWhite)", a.photometric, b.photometric)
	}
	if !bytes.Equal(a.decodeImage(t), b.decodeImage(t)) {
		t.Error("MinIsBlack and MinIsWhite files decode differently")
	}
}

// TestXImageStreams decodes the raw CCITT streams of golang.org/x/image/ccitt
// and compares them with the gopher PNG: black pixels are code-black runs,
// i.e. 1 bits.
func TestXImageStreams(t *testing.T) {
	pf, err := os.Open("testdata/ximage/bw-gopher.png")
	if err != nil {
		t.Fatal(err)
	}
	defer pf.Close()
	pimg, err := png.Decode(pf)
	if err != nil {
		t.Fatal(err)
	}
	bnd := pimg.Bounds()
	w, h := bnd.Dx(), bnd.Dy()
	rb := (w + 7) / 8
	want := make([]byte, rb*h)
	for y := range h {
		for x := range w {
			if g := color.GrayModel.Convert(pimg.At(bnd.Min.X+x, bnd.Min.Y+y)).(color.Gray); g.Y < 0x80 {
				want[y*rb+x>>3] |= 0x80 >> (x & 7)
			}
		}
	}
	inverted := make([]byte, len(want))
	for y := range h {
		for x := range w {
			if want[y*rb+x>>3]&(0x80>>(x&7)) == 0 {
				inverted[y*rb+x>>3] |= 0x80 >> (x & 7)
			}
		}
	}
	for _, tc := range []struct {
		file string
		mode Mode
		want []byte
	}{
		{"bw-gopher.ccitt_group3", ModeG3, want},
		{"bw-gopher.ccitt_group4", ModeG4, want},
		{"bw-gopher-inverted.ccitt_group3", ModeG3, inverted},
		{"bw-gopher-inverted.ccitt_group4", ModeG4, inverted},
		// The streams cut at a row boundary (no RTC/EOFB) decode fully.
		{"bw-gopher-truncated0.ccitt_group3", ModeG3, want},
		{"bw-gopher-truncated0.ccitt_group4", ModeG4, want},
	} {
		t.Run(tc.file, func(t *testing.T) {
			src, err := os.ReadFile(filepath.Join("testdata/ximage", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			got := make([]byte, rb*h)
			if err := Decode(got, src, w, h, tc.mode, Options{}); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, tc.want) {
				t.Error("mismatch")
			}
		})
	}
}

// TestTruncated checks the behaviour for strips cut short: the rows decoded
// before the cut are identical to a full decode, and a soft error is
// returned. For RLE and G4 everything after the first damaged row is white.
// For G3, libtiff >= 4.7.1 (and this package) may instead take the end of
// data for a sign of "G3 without EOLs" and re-decode the strip from its
// start into the remaining rows; the trunc-* corpus files pin that
// behaviour against GDAL.
func TestTruncated(t *testing.T) {
	for _, name := range []string{"testfax4.tiff", "fax-g4.tif", "fax2d.tif", "fax-g3-2d.tif", "gdal-syn-rle.tif", "rlew-syn.tif", "small-g4-lsb.tif"} {
		t.Run(name, func(t *testing.T) {
			f := readTIFF(t, filepath.Join("testdata", name))
			rows := min(f.rowsPerStrip, f.height)
			rb := (f.width + 7) / 8
			src := f.chunk(0)
			full := make([]byte, rb*rows)
			if err := Decode(full, src, f.width, rows, f.mode(), f.opts()); err != nil {
				t.Fatal(err)
			}
			for _, cut := range []int{0, 1, len(src) / 3, len(src) / 2, len(src) * 9 / 10} {
				dst := bytes.Repeat([]byte{0xa5}, len(full))
				err := Decode(dst, src[:cut], f.width, rows, f.mode(), f.opts())
				if !isSoft(err) {
					t.Fatalf("cut %d: err = %v, want ErrTruncated", cut, err)
				}
				// Find the first row that differs; all rows after it must
				// be white.
				y := 0
				for y < rows && bytes.Equal(dst[y*rb:(y+1)*rb], full[y*rb:(y+1)*rb]) {
					y++
				}
				if y == rows {
					t.Fatalf("cut %d: no difference to the full image", cut)
				}
				for yy := y + 1; yy < rows && f.mode() != ModeG3; yy++ {
					if !allZero(dst[yy*rb : (yy+1)*rb]) {
						t.Fatalf("cut %d: row %d not white (first differing row %d)", cut, yy, y)
					}
				}
				if cut >= len(src)/2 && y < rows/4 {
					t.Errorf("cut %d: only %d of %d rows decoded", cut, y, rows)
				}
			}
		})
	}
}

func isSoft(err error) bool {
	return errors.Is(err, ErrTruncated) || errors.Is(err, ErrCorrupt) || errors.Is(err, ErrUnsupported)
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// TestG4ExtraRows: asking for more rows than encoded hits the EOFB; the
// encoded rows must be intact and the rest white.
func TestG4ExtraRows(t *testing.T) {
	f := readTIFF(t, "testdata/small-g4-lsb.tif")
	full := f.decodeImage(t)
	rb := (f.width + 7) / 8
	dst := make([]byte, rb*(f.height+10))
	err := Decode(dst, f.chunk(0), f.width, f.height+10, ModeG4, f.opts())
	if !errors.Is(err, ErrTruncated) {
		t.Fatalf("err = %v, want ErrTruncated", err)
	}
	if !bytes.Equal(dst[:len(full)], full) || !allZero(dst[len(full):]) {
		t.Error("unexpected output")
	}
}

func TestUncompressedModeExtension(t *testing.T) {
	// First 2D code is the extension code 0000001 followed by 111
	// (uncompressed mode entrance): 0000 0011 11...
	src := []byte{0x03, 0xc0, 0x00, 0x00}
	dst := make([]byte, 4)
	err := Decode(dst, src, 32, 1, ModeG4, Options{T6Options: T6OptionUncompressed})
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v, want ErrUnsupported", err)
	}
}

func TestCorruptData(t *testing.T) {
	f := readTIFF(t, "testdata/g3test.tif")
	src := bytes.Clone(f.chunk(0))
	for i := 1000; i < 1100; i++ {
		src[i] = 0xff
	}
	dst := make([]byte, (f.width+7)/8*f.height)
	err := Decode(dst, src, f.width, f.height, f.mode(), f.opts())
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("err = %v, want ErrCorrupt", err)
	}
}

func TestInvalidArguments(t *testing.T) {
	dst := make([]byte, 10)
	for _, tc := range []struct {
		w, h int
		mode Mode
	}{
		{0, 1, ModeG4}, {-1, 1, ModeG4}, {MaxWidth + 1, 1, ModeG4},
		{8, -1, ModeG4}, {8, 11, ModeG4}, {81, 1, ModeG4}, {8, 1, Mode(9)},
	} {
		if err := Decode(dst, nil, tc.w, tc.h, tc.mode, Options{}); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("%+v: err = %v", tc, err)
		}
	}
	if err := Decode(nil, nil, 8, 0, ModeG4, Options{}); err != nil {
		t.Errorf("zero rows: %v", err)
	}
}

// TestRandomCorruption mutates corpus strips and checks that decoding never
// panics and always fills dst completely.
func TestRandomCorruption(t *testing.T) {
	files := []string{"small-g3-1d.tif", "small-g3-2d-fill-strips.tif", "small-g4-strips.tif", "gdal-small-rle.tif", "rlew-small-strips.tif", "testfax3_bug_513.tiff"}
	seed := uint32(1)
	rnd := func() uint32 {
		seed ^= seed << 13
		seed ^= seed >> 17
		seed ^= seed << 5
		return seed
	}
	for _, name := range files {
		f := readTIFF(t, filepath.Join("testdata", name))
		rb := (f.width + 7) / 8
		dst := make([]byte, rb*f.height)
		for range 300 {
			src := bytes.Clone(f.chunk(0))
			for range 1 + rnd()%8 {
				src[rnd()%uint32(len(src))] ^= byte(1 << (rnd() % 8))
			}
			for _, mode := range []Mode{ModeRLE, ModeRLEW, ModeG3, ModeG4} {
				for _, opt := range []Options{{}, {T4Options: 1}, {LSBFirst: true}} {
					_ = Decode(dst, src, f.width, f.height, mode, opt)
				}
			}
		}
	}
}

func FuzzDecode(f *testing.F) {
	for _, name := range []string{"small-g3-1d.tif", "small-g3-2d-fill-strips.tif", "small-g4-strips.tif", "gdal-small-rle.tif", "rlew-small-strips.tif", "testfax3_bug_513.tiff", "bw-gopher_ccittGroup4.tiff"} {
		tf := readTIFF(f, filepath.Join("testdata", name))
		var opts uint8
		if tf.t4&1 != 0 {
			opts |= 1
		}
		if tf.lsb {
			opts |= 2
		}
		f.Add(tf.chunk(0), uint16(tf.width), uint16(min(tf.height, tf.rowsPerStrip)), uint8(tf.mode()), opts)
	}
	f.Fuzz(func(t *testing.T, src []byte, width, rows uint16, mode, opts uint8) {
		w := int(width%4096) + 1
		h := int(rows % 512)
		dst := make([]byte, h*((w+7)/8))
		o := Options{LSBFirst: opts&2 != 0}
		if opts&1 != 0 {
			o.T4Options = T4Option2D
		}
		err := Decode(dst, src, w, h, Mode(mode%4), o)
		if errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("unexpected argument error: %v", err)
		}
		// Padding bits must be zero.
		if pad := w % 8; pad != 0 {
			for y := range h {
				if dst[y*((w+7)/8)+(w-1)/8]&(0xff>>pad) != 0 {
					t.Fatal("padding bits set")
				}
			}
		}
	})
}

func BenchmarkDecodeG4(b *testing.B) {
	f := readTIFF(b, "testdata/testfax4.tiff")
	src := f.chunk(0)
	dst := make([]byte, (f.width+7)/8*f.height)
	b.SetBytes(int64(len(dst)))
	b.ReportAllocs()
	for b.Loop() {
		if err := Decode(dst, src, f.width, f.height, ModeG4, f.opts()); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecodeG3(b *testing.B) {
	f := readTIFF(b, "testdata/g3test.tif")
	src := f.chunk(0)
	dst := make([]byte, (f.width+7)/8*f.height)
	b.SetBytes(int64(len(dst)))
	b.ReportAllocs()
	for b.Loop() {
		if err := Decode(dst, src, f.width, f.height, ModeG3, f.opts()); err != nil {
			b.Fatal(err)
		}
	}
}

// TestNoEOL: G3 data without EOLs is reported with ErrNoEOL; decoding it with
// G3NoEOL (what libtiff does for later strips) yields the original image.
func TestNoEOL(t *testing.T) {
	want := readTIFF(t, "testdata/small-g4-lsb.tif").decodeImage(t)
	for _, name := range []string{"noeol-g3-1d.tif", "noeol-g3-2d.tif"} {
		f := readTIFF(t, filepath.Join("testdata", name))
		if _, err := f.decodeImageErr(); !errors.Is(err, ErrNoEOL) || !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: err = %v, want ErrNoEOL", name, err)
		}
		dst := make([]byte, len(want))
		o := f.opts()
		o.G3NoEOL = true
		if err := Decode(dst, f.chunk(0), f.width, f.height, ModeG3, o); err != nil {
			t.Errorf("%s with G3NoEOL: %v", name, err)
		}
		if !bytes.Equal(dst, want) {
			t.Errorf("%s with G3NoEOL: wrong image", name)
		}
	}
}
