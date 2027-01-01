package lerc

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// refBand is the output of the reference decoder (lerc_decode_4D) for one
// band, as recorded by testdata/gen.py.
type refBand struct {
	DataSha256 string  `json:"dataSha256"`
	MaskSha256 string  `json:"maskSha256"`
	AllValid   bool    `json:"allValid"`
	UsesNoData bool    `json:"usesNoData"`
	NoData     float64 `json:"noData"`
}

type refInfo struct {
	Version  int       `json:"version"`
	DataType int       `json:"dataType"`
	Depth    int       `json:"depth"`
	Width    int       `json:"width"`
	Height   int       `json:"height"`
	Bands    []refBand `json:"bands"`
}

// genCase mirrors one entry of testdata/gen/cases.json.
type genCase struct {
	Name        string   `json:"name"`
	File        string   `json:"file"`
	Version     int      `json:"version"`
	DataType    string   `json:"dataType"`
	Width       int      `json:"width"`
	Height      int      `json:"height"`
	Depth       int      `json:"depth"`
	Bands       int      `json:"bands"`
	Kind        string   `json:"kind"`
	Mask        string   `json:"mask"`
	MaskPerBand bool     `json:"maskPerBand"`
	MaxZError   float64  `json:"maxZError"`
	Seed        uint64   `json:"seed"`
	NaN         bool     `json:"nan"`
	NoData      *float64 `json:"noData"`
	Ref         refInfo  `json:"ref"`
}

func loadCases(t testing.TB) []genCase {
	t.Helper()
	b, err := os.ReadFile("testdata/gen/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cs []genCase
	if err := json.Unmarshal(b, &cs); err != nil {
		t.Fatal(err)
	}
	return cs
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// --- Go port of the integer-only image generator in testdata/gen.py ---

func mix(seed uint64, x, y, d int) uint64 {
	z := seed*1000003 + uint64(y)*7919 + uint64(x)*104729 + uint64(d)*15485863
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	return z ^ (z >> 31)
}

func genBase(kind string, seed uint64, x, y, d int) int64 {
	h := mix(seed, x, y, d)
	X, Y, D := int64(x), int64(y), int64(d)
	switch kind {
	case "smooth":
		return (X*X+2*X*Y+3*Y*Y)/4 + D*50 + int64(h%5)
	case "noisy":
		return int64(h % 1000003)
	case "segmented":
		return ((X/6 + Y/5 + D) % 4) * 4099
	case "const":
		return 77
	case "constdepth":
		return 10 + D*20
	case "geometric":
		tz := 0
		for tz < 40 && (h>>uint(tz))&1 == 0 {
			tz++
		}
		return int64(tz*3) + int64((h>>50)&1)
	case "cubic":
		return X*X*X*7 + Y*Y*Y*5 + X*Y*11
	case "offsetdepth":
		v := (X*X+2*X*Y+3*Y*Y)/4 + D*5
		if d == 0 {
			v += int64(h % 5)
		}
		return v
	case "corrdepth":
		v := (X*X+2*X*Y+3*Y*Y)/4 + D*3
		if d != 0 {
			v += int64(h % 3)
		}
		return v
	}
	panic(kind)
}

func genPixel(dt, kind string, seed uint64, x, y, d int) float64 {
	v := genBase(kind, seed, x, y, d)
	switch dt {
	case "int8":
		return float64(v%256 - 128)
	case "uint8":
		return float64(v % 256)
	case "int16":
		return float64((v*7)%65536 - 32768)
	case "uint16":
		return float64((v * 7) % 65536)
	case "int32":
		return float64((v*100003)%(1<<32) - (1 << 31))
	case "uint32":
		return float64((v * 100003) % (1 << 32))
	case "float32":
		return float64(float32(float64((v*3)%(1<<22)-1000) / 64.0))
	case "float64":
		return float64((v*1000003)%(1<<40)-123456) / 1024.0
	}
	panic(dt)
}

func genValid(mkind string, seed uint64, w, h, x, y int) bool {
	switch mkind {
	case "none":
		return true
	case "allinvalid":
		return false
	case "circle":
		cx, cy, r := w/3, h/2, min(w, h)/4
		if (x-cx)*(x-cx)+(y-cy)*(y-cy) < r*r {
			return false
		}
		return mix(seed+99, x, y, 0)%13 != 0
	case "sparse":
		return mix(seed+7, x, y, 0)%3 == 0
	}
	panic(mkind)
}

// sampleAt returns sample i of b as float64.
func sampleAt(b *Blob, i int) float64 {
	d := b.Data
	switch b.DataType {
	case DTChar:
		return float64(int8(d[i]))
	case DTByte:
		return float64(d[i])
	case DTShort:
		return float64(int16(binary.LittleEndian.Uint16(d[2*i:])))
	case DTUShort:
		return float64(binary.LittleEndian.Uint16(d[2*i:]))
	case DTInt:
		return float64(int32(binary.LittleEndian.Uint32(d[4*i:])))
	case DTUInt:
		return float64(binary.LittleEndian.Uint32(d[4*i:]))
	case DTFloat:
		return float64(math.Float32frombits(binary.LittleEndian.Uint32(d[4*i:])))
	case DTDouble:
		return math.Float64frombits(binary.LittleEndian.Uint64(d[8*i:]))
	}
	panic("bad type")
}

func TestReferenceBlobs(t *testing.T) {
	cases := loadCases(t)
	maxError := differentialTolerance(t, "lerc", "max_error")
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			buf, err := os.ReadFile(filepath.Join("testdata/gen", c.File))
			if err != nil {
				t.Fatal(err)
			}
			info, err := GetInfo(buf)
			if err != nil {
				t.Fatal(err)
			}
			if info.Version != c.Version || info.Width != c.Width || info.Height != c.Height ||
				info.Depth != c.Depth || info.DataType.String() != c.DataType {
				t.Fatalf("GetInfo mismatch: %+v", info)
			}
			blobs, err := Decode(buf)
			if err != nil {
				t.Fatal(err)
			}
			if len(blobs) != c.Bands || len(c.Ref.Bands) != c.Bands {
				t.Fatalf("got %d blobs, want %d", len(blobs), c.Bands)
			}
			for bi := range blobs {
				checkBand(t, &c, bi, &blobs[bi], maxError)
			}
		})
	}
}

// TestVersionCoverage makes sure the reference blobs cover all Lerc2 codec
// versions and the main encoding paths.
func TestVersionCoverage(t *testing.T) {
	seen := map[int]int{}
	for _, c := range loadCases(t) {
		buf, err := os.ReadFile(filepath.Join("testdata/gen", c.File))
		if err != nil {
			t.Fatal(err)
		}
		info, err := GetInfo(buf)
		if err != nil {
			t.Fatal(err)
		}
		seen[info.Version]++
	}
	for v := 1; v <= currentVersion; v++ {
		if seen[v] == 0 {
			t.Errorf("no test blob for Lerc2 version %d", v)
		}
	}
	t.Logf("blobs per version: %v", seen)
}

func checkBand(t *testing.T, c *genCase, bi int, b *Blob, maxError float64) {
	t.Helper()
	ref := c.Ref.Bands[bi]
	w, h, nd := c.Width, c.Height, c.Depth
	if b.Width != w || b.Height != h || b.Depth != nd || b.DataType.String() != c.DataType {
		t.Fatalf("band %d: header mismatch", bi)
	}
	if len(b.Data) != w*h*nd*b.DataType.Size() {
		t.Fatalf("band %d: data size %d", bi, len(b.Data))
	}
	mask := b.Mask
	if mask == nil {
		if !ref.AllValid {
			t.Fatalf("band %d: mask is nil but reference has invalid pixels", bi)
		}
		mask = bytes.Repeat([]byte{1}, w*h)
	} else if len(mask) != w*h {
		t.Fatalf("band %d: mask size %d", bi, len(mask))
	}
	if got := sha(mask); got != ref.MaskSha256 {
		t.Errorf("band %d: mask differs from reference decoder", bi)
	}
	// Lossy floating point data depends in the last bit on whether the
	// dequantization uses a fused multiply-add, which differs between
	// platforms even for the reference decoder. Such data is checked against
	// the original image within maxZError below instead.
	lossyFloat := c.MaxZError > 0 && (c.DataType == "float32" || c.DataType == "float64")
	if got := sha(b.Data); got != ref.DataSha256 && !lossyFloat {
		t.Errorf("band %d: data differs from reference decoder", bi)
	}
	if b.HasNoData != ref.UsesNoData || (ref.UsesNoData && b.NoData != ref.NoData) {
		t.Errorf("band %d: noData %v %v, want %v %v", bi, b.HasNoData, b.NoData, ref.UsesNoData, ref.NoData)
	}

	// Compare against the original image.
	seed := c.Seed + uint64(bi)*1000
	mseed := c.Seed
	if c.MaskPerBand {
		mseed = c.Seed + uint64(bi)*31
	}
	lossy := c.MaxZError > 0
	nBad := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			k := y*w + x
			wantValid := genValid(c.Mask, mseed, w, h, x, y)
			if (mask[k] != 0) != wantValid {
				t.Fatalf("band %d: pixel (%d,%d) validity %d, want %v", bi, x, y, mask[k], wantValid)
			}
			for d := 0; d < nd; d++ {
				got := sampleAt(b, k*nd+d)
				if !wantValid {
					if got != 0 {
						t.Fatalf("band %d: invalid pixel (%d,%d) not zero: %v", bi, x, y, got)
					}
					continue
				}
				want := genPixel(c.DataType, c.Kind, seed, x, y, d)
				if c.NoData != nil && d == 1 && mix(seed+5, x, y, 0)%9 == 0 {
					want = *c.NoData
					if got != want {
						t.Fatalf("band %d: noData sample (%d,%d) = %v, want %v", bi, x, y, got, want)
					}
					continue
				}
				if (!lossy && got != want) || (lossy && math.Abs(got-want) > tol(c, want, maxError)) {
					if nBad < 5 {
						t.Errorf("band %d: (%d,%d,%d) = %v, want %v (maxZError %v)", bi, x, y, d, got, want, c.MaxZError)
					}
					nBad++
				}
			}
		}
	}
	if nBad > 0 {
		t.Errorf("band %d: %d samples out of tolerance", bi, nBad)
	}
}

// tol returns the allowed absolute error for a lossy sample: maxError
// times maxZError (Lerc guarantees maxZError in double precision; maxError
// is the tolerance "lerc max_error" of differentialFile) plus the rounding
// of the final cast to the sample type.
func tol(c *genCase, want, maxError float64) float64 {
	t := maxError*c.MaxZError + 4*(math.Nextafter(math.Abs(want), math.Inf(1))-math.Abs(want))
	if c.DataType == "float32" {
		f := float32(math.Abs(want))
		t += float64(math.Nextafter32(f, float32(math.Inf(1))) - f)
	}
	return t
}

func TestEsriTestData(t *testing.T) {
	b, err := os.ReadFile("testdata/esri/expected.json")
	if err != nil {
		t.Fatal(err)
	}
	var exp []struct {
		File string  `json:"file"`
		Ref  refInfo `json:"ref"`
	}
	if err := json.Unmarshal(b, &exp); err != nil {
		t.Fatal(err)
	}
	if len(exp) == 0 {
		t.Fatal("no Esri test data")
	}
	for _, e := range exp {
		t.Run(e.File, func(t *testing.T) {
			buf, err := os.ReadFile(filepath.Join("testdata/esri", e.File))
			if err != nil {
				t.Fatal(err)
			}
			blobs, err := Decode(buf)
			if err != nil {
				t.Fatal(err)
			}
			if len(blobs) != len(e.Ref.Bands) {
				t.Fatalf("got %d blobs, want %d", len(blobs), len(e.Ref.Bands))
			}
			for i, bl := range blobs {
				if bl.Width != e.Ref.Width || bl.Height != e.Ref.Height || bl.Depth != e.Ref.Depth ||
					int(bl.DataType) != e.Ref.DataType {
					t.Fatalf("blob %d: header mismatch", i)
				}
				mask := bl.Mask
				if mask == nil {
					mask = bytes.Repeat([]byte{1}, bl.Width*bl.Height)
				}
				if sha(bl.Data) != e.Ref.Bands[i].DataSha256 {
					t.Errorf("blob %d: data differs from reference decoder", i)
				}
				if sha(mask) != e.Ref.Bands[i].MaskSha256 {
					t.Errorf("blob %d: mask differs from reference decoder", i)
				}
			}
			t.Logf("version %d, %d blob(s), %dx%dx%d %v", e.Ref.Version, len(blobs),
				e.Ref.Width, e.Ref.Height, e.Ref.Depth, blobs[0].DataType)
		})
	}
}

func TestErrors(t *testing.T) {
	if _, err := Decode([]byte("CntZImage ")); !errors.Is(err, ErrNotLerc2) {
		t.Errorf("Lerc1 input: got %v", err)
	}
	if _, err := Decode(nil); !errors.Is(err, ErrNotLerc2) {
		t.Errorf("empty input: got %v", err)
	}
	if _, err := GetInfo([]byte("Lerc2 ")); !errors.Is(err, ErrCorrupt) {
		t.Errorf("short header: got %v", err)
	}
	buf, err := os.ReadFile("testdata/gen/v6_float32_d1_circle_lossy.lerc2")
	if err != nil {
		t.Fatal(err)
	}
	bad := append([]byte(nil), buf...)
	bad[len(bad)-1] ^= 0x55
	if _, err := Decode(bad); !errors.Is(err, ErrChecksum) {
		t.Errorf("corrupted blob: got %v", err)
	}
	bad = append([]byte(nil), buf...)
	binary.LittleEndian.PutUint32(bad[6:], 7)
	if _, err := Decode(bad); !errors.Is(err, ErrUnsupported) {
		t.Errorf("future version: got %v", err)
	}
}

// TestTruncated decodes every prefix of a selection of blobs; each must fail
// with an error and must not panic.
func TestTruncated(t *testing.T) {
	cases := loadCases(t)
	for i, c := range cases {
		if i%7 != 0 && c.Version > 2 { // checksum catches most truncations
			continue
		}
		buf, err := os.ReadFile(filepath.Join("testdata/gen", c.File))
		if err != nil {
			t.Fatal(err)
		}
		// Blob boundaries: for Lerc2 <= v5 a prefix ending exactly after a
		// blob is a valid stream with fewer blobs.
		boundary := map[int]bool{}
		for off := 0; off < len(buf); {
			info, err := GetInfo(buf[off:])
			if err != nil {
				t.Fatal(err)
			}
			off += info.BlobSize
			boundary[off] = info.Version <= 5
		}
		for n := 0; n < len(buf); n++ {
			blobs, err := Decode(buf[:n])
			if err == nil && (!boundary[n] || len(blobs) >= c.Bands) {
				t.Fatalf("%s: prefix of %d bytes decoded without error", c.Name, n)
			}
		}
	}
}

// TestBitFlips flips single bits in pre-checksum (v1, v2) blobs, whose
// corruption is not caught by a checksum, to exercise error paths.
func TestBitFlips(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	defer func(v int64) { maxBlobBytes = v }(maxBlobBytes)
	maxBlobBytes = 1 << 22
	cases := loadCases(t)
	for _, c := range cases {
		if c.Version > 2 {
			continue
		}
		buf, err := os.ReadFile(filepath.Join("testdata/gen", c.File))
		if err != nil {
			t.Fatal(err)
		}
		mod := append([]byte(nil), buf...)
		for i := range mod {
			bit := byte(1) << uint(i%8)
			mod[i] ^= bit
			_, _ = Decode(mod)
			mod[i] ^= bit
		}
	}
}

func TestFletcher32(t *testing.T) {
	// Values computed with the reference implementation's algorithm.
	if got := fletcher32(nil); got != 0xffffffff {
		t.Errorf("empty: %08x", got)
	}
	data := make([]byte, 2000)
	for i := range data {
		data[i] = byte(i * 7)
	}
	// Splitting into the 359-word chunks must not change the result compared
	// to a straightforward modular implementation.
	var s1, s2 uint64 = 0xffff, 0xffff
	for i := 0; i+1 < len(data); i += 2 {
		s1 = (s1 + uint64(data[i])<<8 + uint64(data[i+1])) % 0xffff
		s2 = (s2 + s1) % 0xffff
	}
	got := fletcher32(data)
	if uint64(got>>16)%0xffff != s2 || uint64(got&0xffff)%0xffff != s1 {
		t.Errorf("fletcher32 mismatch: %08x vs %04x %04x", got, s2, s1)
	}
}

// --- GDAL autotest TIFF files ---

// gdalChecksum mirrors GDALChecksumImage for a full band given as float64
// values (integer bands are converted exactly).
func gdalChecksum(vals []float64, isFloat bool) int {
	primes := [11]int32{7, 11, 13, 17, 19, 23, 29, 31, 37, 41, 43}
	sum := int32(0)
	ip := 0
	for _, v := range vals {
		var n int32
		if isFloat {
			switch {
			case math.IsNaN(v) || math.IsInf(v, 0):
				n = math.MinInt32
			case v+0.5 < -2147483647.0:
				n = -2147483647
			case v+0.5 > 2147483647:
				n = 2147483647
			default:
				n = int32(math.Floor(v + 0.5))
			}
		} else {
			n = int32(max(min(v, math.MaxInt32), math.MinInt32))
		}
		sum += n % primes[ip]
		ip++
		if ip > 10 {
			ip = 0
		}
		sum &= 0xffff
	}
	return int(sum)
}

// tiffFile is a minimal classic TIFF reader sufficient for the GDAL LERC
// test files (first IFD only).
type tiffFile struct {
	bo   binary.ByteOrder
	data []byte
	tags map[uint16][]uint64
}

func readTIFF(t *testing.T, path string) *tiffFile {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tf := &tiffFile{data: b, tags: map[uint16][]uint64{}}
	switch string(b[:2]) {
	case "II":
		tf.bo = binary.LittleEndian
	case "MM":
		tf.bo = binary.BigEndian
	default:
		t.Fatal("not a TIFF")
	}
	if tf.bo.Uint16(b[2:]) != 42 {
		t.Fatal("not a classic TIFF")
	}
	off := int(tf.bo.Uint32(b[4:]))
	n := int(tf.bo.Uint16(b[off:]))
	for i := 0; i < n; i++ {
		e := b[off+2+12*i:]
		tag, typ, cnt := tf.bo.Uint16(e), tf.bo.Uint16(e[2:]), int(tf.bo.Uint32(e[4:]))
		size := map[uint16]int{1: 1, 3: 2, 4: 4, 16: 8}[typ]
		if size == 0 {
			continue
		}
		p := e[8:12]
		if size*cnt > 4 {
			p = b[tf.bo.Uint32(e[8:]):]
		}
		vals := make([]uint64, cnt)
		for j := range vals {
			switch size {
			case 1:
				vals[j] = uint64(p[j])
			case 2:
				vals[j] = uint64(tf.bo.Uint16(p[2*j:]))
			case 4:
				vals[j] = uint64(tf.bo.Uint32(p[4*j:]))
			case 8:
				vals[j] = tf.bo.Uint64(p[8*j:])
			}
		}
		tf.tags[tag] = vals
	}
	return tf
}

func (tf *tiffFile) tag(id uint16, def uint64) uint64 {
	if v, ok := tf.tags[id]; ok && len(v) > 0 {
		return v[0]
	}
	return def
}

func TestGDALTIFF(t *testing.T) {
	type want struct {
		checksums []int
		maskSum   int // checksum of the 0/255 mask, -1 if all valid
	}
	rgb := want{[]int{21212, 21053, 21349}, -1}
	byteW := want{[]int{4672}, -1}
	exp := map[string]want{
		// autotest/gcore/tiff_read.py, tiff_write.py, autotest/gdrivers/lerc.py
		"byte_lerc.tif":                            byteW,
		"gtiff_byte_LERC.tif":                      byteW, // gtiff/byte_LERC.tif
		"byte_LERC_tiled.tif":                      byteW,
		"byte_LERC_DEFLATE.tif":                    byteW,
		"byte_LERC_DEFLATE_tiled.tif":              byteW,
		"lerc_int8.tif":                            {[]int{4776}, -1},
		"lerc_uint16.tif":                          byteW,
		"lerc_int16.tif":                           byteW,
		"lerc_uint32.tif":                          byteW,
		"lerc_int32.tif":                           byteW,
		"lerc_float32_with_mask.tif":               {[]int{2755}, 4420},
		"lerc_float64_with_mask.tif":               {[]int{2755}, 4420},
		"rgbsmall_LERC.tif":                        rgb,
		"rgbsmall_LERC_tiled.tif":                  rgb,
		"rgbsmall_LERC_separate.tif":               rgb,
		"rgbsmall_LERC_tiled_separate.tif":         rgb,
		"rgbsmall_LERC_DEFLATE.tif":                rgb,
		"rgbsmall_LERC_DEFLATE_tiled.tif":          rgb,
		"rgbsmall_LERC_DEFLATE_separate.tif":       rgb,
		"rgbsmall_LERC_DEFLATE_tiled_separate.tif": rgb,
	}
	files, _ := filepath.Glob("testdata/gdal/*.tif")
	if len(files) != len(exp) {
		t.Fatalf("found %d GDAL test files, want %d", len(files), len(exp))
	}
	for _, f := range files {
		name := filepath.Base(f)
		w, ok := exp[name]
		if !ok {
			t.Fatalf("no expectation for %s", name)
		}
		t.Run(name, func(t *testing.T) {
			tf := readTIFF(t, f)
			if tf.tag(259, 1) != 34887 {
				t.Fatal("not LERC compressed")
			}
			params := tf.tags[50674]
			if len(params) < 2 {
				t.Fatal("missing LercParameters")
			}
			width, height := int(tf.tag(256, 0)), int(tf.tag(257, 0))
			spp := int(tf.tag(277, 1))
			planar := int(tf.tag(284, 1))
			sfmt := int(tf.tag(339, 1))
			bps := int(tf.tag(258, 8))
			isFloat := sfmt == 3
			var offs, cnts []uint64
			bw, bh := width, int(tf.tag(278, uint64(height)))
			if _, tiled := tf.tags[322]; tiled {
				bw, bh = int(tf.tag(322, 0)), int(tf.tag(323, 0))
				offs, cnts = tf.tags[324], tf.tags[325]
			} else {
				offs, cnts = tf.tags[273], tf.tags[279]
			}
			nbx, nby := (width+bw-1)/bw, (height+bh-1)/bh
			bands := make([][]float64, spp)
			for i := range bands {
				bands[i] = make([]float64, width*height)
			}
			mask := make([]float64, width*height)
			hasMask := false
			blocksPerPlane := nbx * nby
			for bi := range offs {
				raw := tf.data[offs[bi] : offs[bi]+cnts[bi]]
				switch params[1] {
				case 0:
				case 1:
					zr, err := zlib.NewReader(bytes.NewReader(raw))
					if err != nil {
						t.Fatal(err)
					}
					if raw, err = io.ReadAll(zr); err != nil {
						t.Fatal(err)
					}
				default:
					t.Fatalf("additional compression %d not handled by test", params[1])
				}
				info, err := GetInfo(raw)
				if err != nil {
					t.Fatal(err)
				}
				if bi == 0 {
					t.Logf("LercParameters %v, Lerc2 v%d, %v, blob %dx%dx%d", params, info.Version,
						info.DataType, info.Width, info.Height, info.Depth)
				}
				blobs, err := Decode(raw)
				if err != nil {
					t.Fatal(err)
				}
				plane := 0
				blk := bi
				if planar == 2 {
					plane, blk = bi/blocksPerPlane, bi%blocksPerPlane
				}
				bx, by := blk%nbx, blk/nbx
				if len(blobs) != 1 {
					t.Fatalf("%d blobs per block", len(blobs))
				}
				bl := blobs[0]
				if bl.Width != bw || bl.Height != bh || bl.DataType.Size()*8 != bps {
					t.Fatalf("blob %dx%d %v does not match block", bl.Width, bl.Height, bl.DataType)
				}
				wantDepth := 1
				if planar == 1 {
					wantDepth = spp
				}
				if bl.Depth != wantDepth {
					t.Fatalf("blob depth %d, want %d", bl.Depth, wantDepth)
				}
				for y := 0; y < bh; y++ {
					for x := 0; x < bw; x++ {
						gx, gy := bx*bw+x, by*bh+y
						if gx >= width || gy >= height {
							continue
						}
						k := y*bw + x
						valid := bl.Mask == nil || bl.Mask[k] != 0
						if !valid {
							hasMask = true
						}
						if valid {
							mask[gy*width+gx] = 255
						}
						for d := 0; d < bl.Depth; d++ {
							v := sampleAt(&bl, k*bl.Depth+d)
							if !valid && isFloat {
								v = math.NaN() // GDAL fills masked float pixels with NaN
							}
							bands[plane+d][gy*width+gx] = v
						}
					}
				}
			}
			for i, b := range bands {
				if got := gdalChecksum(b, isFloat); got != w.checksums[i] {
					t.Errorf("band %d checksum %d, want %d", i+1, got, w.checksums[i])
				}
			}
			if w.maskSum >= 0 {
				if !hasMask {
					t.Error("expected a mask")
				} else if got := gdalChecksum(mask, false); got != w.maskSum {
					t.Errorf("mask checksum %d, want %d", got, w.maskSum)
				}
			} else if hasMask {
				t.Error("unexpected mask")
			}
		})
	}
}

func BenchmarkDecode(b *testing.B) {
	for _, f := range []string{
		"testdata/esri/california_400_400_1_float.lerc2",
		"testdata/esri/bluemarble_256_256_3_byte.lerc2",
		"testdata/gen/v6_float64_d1_fpl_smooth.lerc2",
		"testdata/gen/v6_uint8_huff_geometric.lerc2",
	} {
		buf, err := os.ReadFile(f)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(filepath.Base(f), func(b *testing.B) {
			b.SetBytes(int64(len(buf)))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Decode(buf); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
