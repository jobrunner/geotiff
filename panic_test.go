package geotiff

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"image/png"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jobrunner/geotiff/internal/ccitt"
	"github.com/jobrunner/geotiff/lerc"
)

// seedDirs hold the seed files of the fuzz targets: the GDAL corpus of
// FuzzOpen, FuzzBudget, FuzzGeoKeys and FuzzWindow, the LERC files of
// FuzzBudget and lerc.FuzzDecode, and the CCITT files of
// internal/ccitt.FuzzDecode.
var seedDirs = []string{"testdata/gdal", "lerc/testdata", "internal/ccitt/testdata"}

// seedFloors is the least number of inputs per directory, the count when
// the test was written: a directory that is emptied or renamed fails the
// test instead of shrinking it unnoticed.
var seedFloors = map[string]int{
	"testdata/gdal":                  291,
	"lerc/testdata/gdal":             20,
	"lerc/testdata/gdal-zstd":        6,
	"lerc/testdata/gen":              507,
	"lerc/testdata/esri":             2,
	"internal/ccitt/testdata":        38,
	"internal/ccitt/testdata/ximage": 6,
}

const (
	// corpusFilesFloor is the least number of committed corpus files.
	corpusFilesFloor = 3
	// openedFloor is the least number of TIFF inputs that Open accepts, so
	// that the read paths after Open are reached.
	openedFloor = 300
)

// inputKind is the decoder an input goes to.
type inputKind int

const (
	kindTIFF  inputKind = iota // Open and the reads of the dataset
	kindLERC                   // lerc.GetInfo and lerc.Decode
	kindCCITT                  // ccitt.Decode in every mode
)

// panicInput is one input of TestNoPanicOnSeedCorpus: a seed file, or a
// byte slice or string value of a committed corpus file.
type panicInput struct {
	name string
	kind inputKind
	data []byte
}

// seedKind returns the decoder of a seed file by its extension; other
// files, such as generators, manifests and reference images, are no
// input of any fuzz target.
func seedKind(name string) (inputKind, bool) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".tif", ".tiff":
		return kindTIFF, true
	case ".lerc2":
		return kindLERC, true
	case ".ccitt_group3", ".ccitt_group4":
		return kindCCITT, true
	}
	return 0, false
}

// valueKind returns the decoder of a corpus value by its signature: a
// classic or BigTIFF header in either byte order, or a LERC blob. Other
// values, such as the GeoKey arrays of FuzzGeoKeys, are arguments that
// only their own target can use.
func valueKind(b []byte) (inputKind, bool) {
	for _, sig := range []string{"II*\x00", "MM\x00*", "II+\x00", "MM\x00+"} {
		if bytes.HasPrefix(b, []byte(sig)) {
			return kindTIFF, true
		}
	}
	if bytes.HasPrefix(b, []byte("Lerc2 ")) || bytes.HasPrefix(b, []byte("CntZImage ")) {
		return kindLERC, true
	}
	return 0, false
}

// TestNoPanicOnSeedCorpus runs the seed files of the fuzz targets and the
// committed corpus values below testdata/fuzz of all packages through the
// decoder they belong to: TIFF files through Open, ReadWindow, Sample and
// the overview reads, LERC blobs through package lerc and raw CCITT
// streams through package internal/ccitt. A panic is a test failure, and
// so is an input that does not finish within the deadline of
// fuzzContext. Each input logs its name first, so that with -v or -json
// a crash in another goroutine still shows the inputs in progress.
func TestNoPanicOnSeedCorpus(t *testing.T) {
	var inputs []panicInput
	perDir := map[string]int{}
	skipped := 0
	for _, dir := range seedDirs {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case d.IsDir() && d.Name() == "fuzz":
				return filepath.SkipDir // decoded by corpusInputs
			case !d.Type().IsRegular():
				return nil
			}
			kind, ok := seedKind(p)
			if !ok {
				skipped++
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			p = filepath.ToSlash(p)
			perDir[path.Dir(p)]++
			inputs = append(inputs, panicInput{p, kind, b})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for dir, floor := range seedFloors {
		if perDir[dir] < floor {
			t.Errorf("%s: %d inputs, want at least %d", dir, perDir[dir], floor)
		}
	}
	corpus, files, values, err := corpusInputs(".")
	if err != nil {
		t.Fatal(err)
	}
	if files < corpusFilesFloor {
		t.Errorf("%d corpus files, want at least %d", files, corpusFilesFloor)
	}
	inputs = append(inputs, corpus...)
	w, h := gopherSize(t)
	count := map[inputKind]int{}
	for _, in := range inputs {
		count[in.kind]++
	}
	var opened atomic.Int64
	t.Cleanup(func() {
		t.Logf("%d TIFF inputs (%d opened), %d LERC blobs, %d CCITT streams; %d of %d corpus values from %d files; %d other files skipped",
			count[kindTIFF], opened.Load(), count[kindLERC], count[kindCCITT], len(corpus), values, files, skipped)
		if opened.Load() < openedFloor {
			t.Errorf("Open accepted %d TIFF inputs, want at least %d", opened.Load(), openedFloor)
		}
	})
	for _, in := range inputs {
		t.Run(in.name, func(t *testing.T) {
			t.Parallel()
			t.Logf("input %s", in.name)
			switch in.kind {
			case kindTIFF:
				if exercise(t, in.data) {
					opened.Add(1)
				}
			case kindLERC:
				exerciseLERC(t, in.data)
			case kindCCITT:
				exerciseCCITT(t, in.data, w, h)
			}
		})
	}
}

// gopherSize returns the size of the image of the raw CCITT streams,
// which internal/ccitt/testdata/ximage holds as a PNG next to them.
func gopherSize(t *testing.T) (w, h int) {
	f, err := os.Open("internal/ccitt/testdata/ximage/bw-gopher.png")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	cfg, err := png.DecodeConfig(f)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Width, cfg.Height
}

// recoverPanic fails t when the deferred call recovers a panic in op.
func recoverPanic(t *testing.T, op *string) {
	if r := recover(); r != nil {
		t.Errorf("panic in %s: %v\n%s", *op, r, debug.Stack())
	}
}

// exerciseLERC decodes a LERC blob.
func exerciseLERC(t *testing.T, data []byte) {
	op := "lerc.GetInfo"
	defer recoverPanic(t, &op)
	_, _ = lerc.GetInfo(data)
	op = "lerc.Decode"
	_, _ = lerc.Decode(data)
}

// exerciseCCITT decodes a raw CCITT stream of a w by h image in every
// mode, with the option sets of internal/ccitt.FuzzDecode.
func exerciseCCITT(t *testing.T, data []byte, w, h int) {
	op := "ccitt.Decode"
	defer recoverPanic(t, &op)
	dst := make([]byte, h*((w+7)/8))
	for _, mode := range []ccitt.Mode{ccitt.ModeRLE, ccitt.ModeRLEW, ccitt.ModeG3, ccitt.ModeG4} {
		for _, opt := range []ccitt.Options{{}, {T4Options: ccitt.T4Option2D}, {LSBFirst: true}} {
			op = fmt.Sprintf("ccitt.Decode %v %+v", mode, opt)
			_ = ccitt.Decode(dst, data, w, h, mode, opt)
		}
	}
}

// exercise opens data and reads from it with small budgets; a panic in
// any call fails t with the call and the stack. It reports whether Open
// accepted the input.
func exercise(t *testing.T, data []byte) (opened bool) {
	ctx, done := fuzzContext(t)
	defer done()
	op := "Open"
	defer recoverPanic(t, &op)
	ds, err := Open(ctx, bytes.NewReader(data), int64(len(data)),
		WithCache(NewCache(1<<20)), WithMaxBlockBytes(4<<20), WithMaxOperationBytes(16<<20))
	if err != nil {
		return false
	}
	defer func() { _ = ds.Close() }()
	opened = true
	op = "ReadWindow"
	w, h := min(ds.Width(), 256), min(ds.Height(), 256)
	if w > 0 && h > 0 {
		_, _ = ds.ReadWindow(ctx, Window{Width: w, Height: h})
		_, _ = ds.ReadWindow(ctx, Window{Col: ds.Width() - w/2, Row: ds.Height() - h/2, Width: w, Height: h}, OutputSize(max(w/3, 1), max(h/3, 1)))
	}
	op = "SamplePixel"
	_, _ = ds.SamplePixel(ctx, ds.Width()/2, ds.Height()/2)
	op = "Sample"
	if b, err := ds.Bounds(); err == nil {
		_, _ = ds.Sample(ctx, (b.MinX+b.MaxX)/2, (b.MinY+b.MaxY)/2)
		_, _ = ds.Sample(ctx, b.MinX, b.MaxY)
	}
	op = "Overview"
	for level := 1; level <= min(len(ds.Overviews()), 8); level++ {
		ow, oh := ds.OverviewSize(level)
		if ow > 0 && oh > 0 {
			_, _ = ds.ReadOverviewWindow(ctx, level, Window{Width: min(ow, 64), Height: min(oh, 64)})
		}
		_, _ = ds.SampleLevelPixel(ctx, level, ow/2, oh/2)
	}
	return opened
}

// corpusInputs returns the byte slice and string values of the committed
// corpus files <dir>/**/testdata/fuzz/<Target>/<file> that valueKind
// routes to a decoder, with the number of corpus files and of all their
// byte slice and string values. It skips the nested module tools, hidden
// directories and the downloaded external corpus. A corpus file that
// decodeCorpus rejects is an error.
func corpusInputs(root string) (out []panicInput, files, values int, err error) {
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(p)
		if d.IsDir() {
			if p != root && (strings.HasPrefix(d.Name(), ".") || slash == "tools" || slash == "testdata/external") {
				return filepath.SkipDir
			}
			return nil
		}
		parts := strings.Split(slash, "/")
		if n := len(parts); n < 4 || parts[n-3] != "fuzz" || parts[n-4] != "testdata" || !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		vals, err := decodeCorpus(b)
		if err != nil {
			return fmt.Errorf("%s: %w", slash, err)
		}
		files++
		values += len(vals)
		for i, v := range vals {
			if kind, ok := valueKind(v); ok {
				out = append(out, panicInput{fmt.Sprintf("%s#%d", slash, i), kind, v})
			}
		}
		return nil
	})
	return out, files, values, err
}

// decodeCorpus returns the []byte and string values of a corpus file in
// the format "go test fuzz v1" of the go command, in their order; values
// of other types are skipped. A file without the header or with a line
// that is not a Go expression is an error.
func decodeCorpus(b []byte) ([][]byte, error) {
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) == 0 || lines[0] != "go test fuzz v1" {
		return nil, errors.New("not a go test fuzz v1 file")
	}
	var out [][]byte
	for i, l := range lines[1:] {
		if strings.TrimSpace(l) == "" {
			continue
		}
		e, err := parser.ParseExpr(l)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+2, err)
		}
		call, ok := e.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 {
			return nil, fmt.Errorf("line %d: not a typed value", i+2)
		}
		if !isBytesOrString(call.Fun) {
			continue
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return nil, fmt.Errorf("line %d: want a string literal", i+2)
		}
		s, err := strconv.Unquote(lit.Value)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+2, err)
		}
		out = append(out, []byte(s))
	}
	return out, nil
}

// isBytesOrString reports whether the type expression is []byte or string.
func isBytesOrString(e ast.Expr) bool {
	if id, ok := e.(*ast.Ident); ok {
		return id.Name == "string"
	}
	arr, ok := e.(*ast.ArrayType)
	if !ok || arr.Len != nil {
		return false
	}
	id, ok := arr.Elt.(*ast.Ident)
	return ok && id.Name == "byte"
}

func TestDecodeCorpus(t *testing.T) {
	got, err := decodeCorpus([]byte("go test fuzz v1\n[]byte(\"II*\\x00\")\nbyte('\\x00')\nint64(-3)\nstring(\"ab\")\n[]byte(\"\")\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := [][]byte{[]byte("II*\x00"), []byte("ab"), {}}; !slices.EqualFunc(got, want, bytes.Equal) {
		t.Errorf("got %q, want %q", got, want)
	}
	for name, in := range map[string]string{
		"no header":      "[]byte(\"a\")\n",
		"other version":  "go test fuzz v2\n",
		"not Go":         "go test fuzz v1\n[]byte(\n",
		"untyped value":  "go test fuzz v1\n\"a\"\n",
		"bytes from var": "go test fuzz v1\n[]byte(x)\n",
	} {
		if _, err := decodeCorpus([]byte(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSeedAndValueKind(t *testing.T) {
	for name, want := range map[string]inputKind{"a/b.tif": kindTIFF, "B.TIFF": kindTIFF, "x.lerc2": kindLERC, "g.ccitt_group3": kindCCITT, "g.ccitt_group4": kindCCITT} {
		if got, ok := seedKind(name); !ok || got != want {
			t.Errorf("seedKind(%s) = %v, %v; want %v", name, got, ok, want)
		}
	}
	for _, name := range []string{"manifest.json", "gen.py", "bw-gopher.png", "gray_jpeg.ref"} {
		if _, ok := seedKind(name); ok {
			t.Errorf("seedKind(%s) accepted", name)
		}
	}
	for v, want := range map[string]inputKind{"II*\x00rest": kindTIFF, "MM\x00*": kindTIFF, "II+\x00": kindTIFF, "MM\x00+": kindTIFF, "Lerc2 \x03": kindLERC, "CntZImage ": kindLERC} {
		if got, ok := valueKind([]byte(v)); !ok || got != want {
			t.Errorf("valueKind(%q) = %v, %v; want %v", v, got, ok, want)
		}
	}
	for _, v := range []string{"", "II*", "MM*\x00", "00000000\x00\x04", "Lerc"} {
		if _, ok := valueKind([]byte(v)); ok {
			t.Errorf("valueKind(%q) accepted", v)
		}
	}
}
