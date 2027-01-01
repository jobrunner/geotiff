package geotiff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The corpus in testdata/gdal is written by GDAL (testdata/gen.py) and every
// file is decoded by GDAL as reference. The hashes cover the raw band
// sequential pixels, so they check bit-exact equality with GDAL.

type gdalCase struct {
	File            string       `json:"file"`
	SHA256          string       `json:"sha256"`
	Width           int          `json:"width"`
	Height          int          `json:"height"`
	Bands           int          `json:"bands"`
	Type            string       `json:"type"`
	GeoTransform    []float64    `json:"geotransform"`
	NoData          any          `json:"nodata"` // number or "nan"
	EPSG            int          `json:"epsg"`
	Overviews       [][]int      `json:"overviews"`
	Ref             string       `json:"ref"`
	Overview1SHA256 string       `json:"overview1_sha256"`
	Windows         []gdalWindow `json:"windows"`
	Probe           *struct {
		X, Y, Lon, Lat float64
	} `json:"probe"`
}

// gdalWindow is a window read of a COG case: SrcWin (x, y, width, height)
// in full resolution pixels, read from the full resolution image (Ovr nil)
// or from the overview that GDAL numbers Ovr, counting from 0 for the first
// overview. With an overview, GDAL reduces the output size by the overview
// factor.
type gdalWindow struct {
	Name   string `json:"name"`
	Ovr    *int   `json:"ovr"`
	SrcWin [4]int `json:"srcwin"`
	SHA256 string `json:"sha256"`
}

func loadManifest(t *testing.T) []gdalCase {
	t.Helper()
	b, err := os.ReadFile("testdata/gdal/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct{ Cases []gdalCase }
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m.Cases
}

// gdalType maps GDAL type names to the data type this package decodes into.
var gdalType = map[string]DataType{
	"Byte": Uint8, "Int8": Int8, "UInt16": Uint16, "Int16": Int16, "UInt32": Uint32, "Int32": Int32,
	"UInt64": Uint64, "Int64": Int64, "Float16": Float32, "Float32": Float32, "Float64": Float64,
	"CInt16": CInt16, "CInt32": CInt32, "CFloat32": CFloat32, "CFloat64": CFloat64,
}

// bandSequential converts a pixel interleaved raster to the band sequential
// layout of GDAL's ENVI output. Float16 data is narrowed back to halves.
func bandSequential(r *Raster, half bool) []byte {
	ss := r.DataType.Size()
	os := ss
	if half {
		os = 2
	}
	n := r.Width * r.Height
	out := make([]byte, n*r.Bands*os)
	for b := 0; b < r.Bands; b++ {
		for i := 0; i < n; i++ {
			src := r.Data[(i*r.Bands+b)*ss : (i*r.Bands+b+1)*ss]
			dst := out[(b*n+i)*os:]
			if half {
				le.PutUint16(dst, float32ToHalf(math.Float32frombits(le.Uint32(src))))
			} else {
				copy(dst, src)
			}
		}
	}
	return out
}

// widenForENVI converts types GDAL's ENVI driver cannot store to the type
// gen.py widened the reference to.
func widenForENVI(r *Raster, gdalType string) *Raster {
	var to DataType
	switch gdalType {
	case "CInt16", "CInt32":
		to = CFloat64
	case "Int8":
		out := *r
		out.DataType = Int16
		out.Data = make([]byte, 2*len(r.Data))
		for i, v := range r.Data {
			le.PutUint16(out.Data[2*i:], uint16(int16(int8(v))))
		}
		return &out
	default:
		return r
	}
	out := *r
	out.DataType = to
	n := r.Width * r.Height * r.Bands
	out.Data = make([]byte, n*to.Size())
	for i := 0; i < n; i++ {
		c := sampleComplex(r.Data, r.DataType, i)
		le.PutUint64(out.Data[16*i:], math.Float64bits(real(c)))
		le.PutUint64(out.Data[16*i+8:], math.Float64bits(imag(c)))
	}
	return &out
}

func float32ToHalf(f float32) uint16 {
	b := math.Float32bits(f)
	sign := uint16(b>>16) & 0x8000
	exp := int(b>>23&0xff) - 127 + 15
	mant := b & 0x7fffff
	switch {
	case b&0x7fffffff == 0:
		return sign
	case b>>23&0xff == 0xff:
		if mant != 0 {
			return sign | 0x7e00
		}
		return sign | 0x7c00
	case exp >= 0x1f:
		return sign | 0x7c00
	case exp <= 0:
		// subnormal half (exact for values that came from halves)
		mant |= 0x800000
		return sign | uint16(mant>>uint(14-exp))
	}
	return sign | uint16(exp)<<10 | uint16(mant>>13)
}

func readAll(t *testing.T, ds *Dataset, opts ...ReadOption) *Raster {
	t.Helper()
	r, err := ds.ReadWindow(context.Background(), Window{Width: ds.Width(), Height: ds.Height()}, opts...)
	if err != nil {
		t.Fatalf("ReadWindow: %v", err)
	}
	return r
}

func TestGDALConformance(t *testing.T) {
	for _, c := range loadManifest(t) {
		t.Run(strings.TrimSuffix(c.File, ".tif"), func(t *testing.T) {
			t.Parallel()
			ds, err := OpenFile(filepath.Join("testdata/gdal", c.File), WithCache(NewCache(8<<20)))
			if err != nil {
				t.Fatal(err)
			}
			defer ds.Close()
			if ds.Width() != c.Width || ds.Height() != c.Height || ds.BandCount() != c.Bands {
				t.Fatalf("size %dx%dx%d, want %dx%dx%d", ds.Width(), ds.Height(), ds.BandCount(), c.Width, c.Height, c.Bands)
			}
			if want := gdalType[c.Type]; ds.DataType() != want {
				t.Fatalf("data type %v, want %v (GDAL %s)", ds.DataType(), want, c.Type)
			}
			if gt, ok := ds.GeoTransform(); c.GeoTransform != nil && c.Ref == "" {
				if !ok {
					t.Fatalf("no geotransform, want %v", c.GeoTransform)
				}
				for i := range gt {
					if math.Abs(gt[i]-c.GeoTransform[i]) > 1e-9*math.Max(1, math.Abs(c.GeoTransform[i])) {
						t.Fatalf("geotransform %v, want %v", gt, c.GeoTransform)
					}
				}
			}
			if c.NoData != nil {
				want := math.NaN()
				if f, isNum := c.NoData.(float64); isNum {
					want = f
				}
				nd, ok := ds.NoData()
				if !ok || (nd != want && !(math.IsNaN(nd) && math.IsNaN(want))) {
					t.Fatalf("nodata %v %v, want %v", nd, ok, want)
				}
			}
			if c.EPSG != 0 {
				if got := ds.EPSG(); got != c.EPSG {
					t.Errorf("EPSG %d, want %d", got, c.EPSG)
				}
			}
			if len(c.Overviews) != len(ds.Overviews()) {
				t.Errorf("%d overviews, want %d", len(ds.Overviews()), len(c.Overviews))
			}

			r := readAll(t, ds)
			got := bandSequential(widenForENVI(r, c.Type), false)
			if c.Ref != "" {
				compareLossy(t, got, filepath.Join("testdata/gdal", c.Ref), lossyDomain(t, c.File))
				return
			}
			sum := sha256.Sum256(got)
			if hex.EncodeToString(sum[:]) != c.SHA256 {
				t.Fatalf("pixel hash mismatch")
			}
			if c.Overview1SHA256 != "" {
				r := readAll(t, ds, FromOverview(1), OutputSize(ds.Overviews()[0].Width(), ds.Overviews()[0].Height()))
				sum := sha256.Sum256(bandSequential(r, false))
				if hex.EncodeToString(sum[:]) != c.Overview1SHA256 {
					t.Fatalf("overview pixel hash mismatch")
				}
			}
		})
	}
}

// TestGDALConformanceWindows compares window reads of the COG cases with
// GDAL (gdal_translate -srcwin, with -ovr for an overview). A window of an
// overview is read twice: with FromOverview, and by its output size alone,
// which must select the same overview.
func TestGDALConformanceWindows(t *testing.T) {
	n := 0
	for _, c := range loadManifest(t) {
		for _, w := range c.Windows {
			n++
			t.Run(strings.TrimSuffix(c.File, ".tif")+"/"+w.Name, func(t *testing.T) {
				t.Parallel()
				ds, err := OpenFile(filepath.Join("testdata/gdal", c.File), WithCache(NewCache(8<<20)))
				if err != nil {
					t.Fatal(err)
				}
				defer ds.Close()
				win := Window{Col: w.SrcWin[0], Row: w.SrcWin[1], Width: w.SrcWin[2], Height: w.SrcWin[3]}
				check := func(how string, outW, outH int, opts ...ReadOption) {
					t.Helper()
					r, err := ds.ReadWindow(context.Background(), win, opts...)
					if err != nil {
						t.Fatalf("%s: ReadWindow: %v", how, err)
					}
					if r.Width != outW || r.Height != outH {
						t.Fatalf("%s: %dx%d pixels, want %dx%d", how, r.Width, r.Height, outW, outH)
					}
					sum := sha256.Sum256(bandSequential(r, false))
					if got := hex.EncodeToString(sum[:]); got != w.SHA256 {
						t.Errorf("%s: pixel hash %s, GDAL %s", how, got, w.SHA256)
					}
				}
				if w.Ovr == nil {
					check("full resolution", win.Width, win.Height)
					return
				}
				ovs := ds.Overviews()
				if *w.Ovr < 0 || *w.Ovr >= len(ovs) {
					t.Fatalf("overview %d of %d", *w.Ovr, len(ovs))
				}
				ov := ovs[*w.Ovr]
				// The test COGs reduce the size per overview by an integer
				// factor, which divides the window.
				sx, sy := ds.Width()/ov.Width(), ds.Height()/ov.Height()
				if sx*ov.Width() != ds.Width() || sy*ov.Height() != ds.Height() || win.Width%sx != 0 || win.Height%sy != 0 {
					t.Fatalf("window %+v is not aligned to overview %dx%d of %dx%d", win, ov.Width(), ov.Height(), ds.Width(), ds.Height())
				}
				outW, outH := win.Width/sx, win.Height/sy
				check("FromOverview", outW, outH, FromOverview(*w.Ovr+1), OutputSize(outW, outH))
				check("overview selection", outW, outH, OutputSize(outW, outH))
			})
		}
	}
	if n == 0 {
		t.Fatal("no window cases in testdata/gdal/manifest.json")
	}
}

// lossyDomain returns the domain of the tolerance in differentialFile
// that applies to the lossy case file: jpeg or webp, taken from its name.
func lossyDomain(t *testing.T, file string) string {
	t.Helper()
	switch {
	case strings.Contains(file, "_jpeg"):
		return "jpeg"
	case strings.Contains(file, "_webp"):
		return "webp"
	}
	t.Fatalf("%s: lossy case of unknown codec", file)
	return ""
}

// compareLossy compares lossy decoded 8-bit data against GDAL's decoding.
// libjpeg/libwebp and the Go decoders use different IDCT and upsampling
// implementations, so small differences are expected. The largest
// difference of a sample is the tolerance "<domain> max_sample_delta" of
// differentialFile.
func compareLossy(t *testing.T, got []byte, refPath, domain string) {
	t.Helper()
	maxDelta := differentialTolerance(t, domain, "max_sample_delta")
	want, err := os.ReadFile(refPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("decoded %d bytes, reference has %d", len(got), len(want))
	}
	var sum, maxDiff float64
	for i := range got {
		d := math.Abs(float64(got[i]) - float64(want[i]))
		sum += d
		maxDiff = math.Max(maxDiff, d)
	}
	mean := sum / float64(len(got))
	t.Logf("mean abs diff %.3f, max %v", mean, maxDiff)
	if mean > 0.1 || maxDiff > maxDelta {
		t.Fatalf("lossy decode differs too much from GDAL: mean %.3f (limit 0.1) max %v (%s max_sample_delta %v)",
			mean, maxDiff, domain, maxDelta)
	}
}
