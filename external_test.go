package geotiff

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestExternalCorpus decodes every TIFF downloaded by testdata/fetch.sh (GDAL
// autotest data, libtiff test images, OSGeo GeoTIFF samples) and compares
// the per-band checksums with what the installed GDAL computes. It is
// skipped when the corpus or GDAL is missing.
//
// Files GDAL cannot read are ignored. Files using features this package
// reports as ErrUnsupported are listed but do not fail the test, nor do
// checksum differences for lossy JPEG data (different IDCT implementations).
func TestExternalCorpus(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	if _, err := exec.LookPath("gdalinfo"); err != nil {
		t.Skip("gdalinfo not installed")
	}
	var files []string
	filepath.WalkDir("testdata/external", func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			ext := strings.ToLower(filepath.Ext(p))
			if ext == ".tif" || ext == ".tiff" {
				files = append(files, p)
			}
		}
		return nil
	})
	if len(files) == 0 {
		t.Skip("no external corpus; run testdata/fetch.sh")
	}
	sort.Strings(files)

	var (
		mu                                  sync.Mutex
		matched, unsupported, lossy, gdalNo int
		unsupportedList                     []string
	)
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, f := range files {
		wg.Add(1)
		sem <- struct{}{}
		go func(f string) {
			defer wg.Done()
			defer func() { <-sem }()
			res, msg := checkAgainstGDAL(f)
			mu.Lock()
			defer mu.Unlock()
			switch res {
			case resMatch:
				matched++
			case resGDALFail:
				gdalNo++
			case resUnsupported:
				unsupported++
				unsupportedList = append(unsupportedList, filepath.Base(f)+": "+msg)
			case resLossy:
				lossy++
			default:
				t.Errorf("%s: %s", f, msg)
			}
		}(f)
	}
	wg.Wait()
	sort.Strings(unsupportedList)
	for _, u := range unsupportedList {
		t.Logf("unsupported: %s", u)
	}
	t.Logf("%d files: %d identical to GDAL, %d lossy JPEG (not compared), %d unsupported, %d skipped (too large or unreadable by GDAL)",
		len(files), matched, lossy, unsupported, gdalNo)
}

type checkResult int

const (
	resMatch checkResult = iota
	resMismatch
	resUnsupported
	resLossy
	resGDALFail
)

func checkAgainstGDAL(path string) (checkResult, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// Skip huge rasters (GDAL's autotest has sparse files of billions of
	// pixels) before asking GDAL for checksums.
	if out, err := exec.CommandContext(ctx, "gdalinfo", "-json", "-nomd", path).Output(); err == nil {
		var sz struct {
			Size  []int `json:"size"`
			Bands []any `json:"bands"`
		}
		if json.Unmarshal(out, &sz) != nil || len(sz.Size) != 2 ||
			int64(sz.Size[0])*int64(sz.Size[1])*int64(len(sz.Bands)) > 60_000_000 {
			return resGDALFail, ""
		}
	} else {
		return resGDALFail, ""
	}
	cmd := exec.CommandContext(ctx, "gdalinfo", "-json", "-checksum", "-nomd", path)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return resGDALFail, ""
	}
	if strings.Contains(stderr.String(), "ERROR") {
		// A deliberately damaged file that GDAL cannot read either. Decode
		// it anyway: it must fail or succeed cleanly, without hanging or
		// panicking.
		if ds, err := OpenFile(path, WithCache(NewCache(8<<20))); err == nil {
			ds.ReadWindow(ctx, Window{Width: ds.Width(), Height: ds.Height()}, FromOverview(0))
			ds.Close()
		}
		return resGDALFail, ""
	}
	var info struct {
		Driver string `json:"driverShortName"`
		Size   []int  `json:"size"`
		Bands  []struct {
			Checksum int    `json:"checksum"`
			Type     string `json:"type"`
		} `json:"bands"`
	}
	if json.Unmarshal(out, &info) != nil || info.Driver != "GTiff" || len(info.Bands) == 0 {
		return resGDALFail, ""
	}
	ds, err := OpenFile(path, WithCache(NewCache(64<<20)))
	if err != nil {
		if errors.Is(err, ErrUnsupported) {
			return resUnsupported, err.Error()
		}
		return resMismatch, "open: " + err.Error()
	}
	defer ds.Close()
	if ds.Width() != info.Size[0] || ds.Height() != info.Size[1] {
		return resMismatch, "size differs from GDAL"
	}
	if ds.BandCount() != len(info.Bands) {
		switch ds.Image().Photometric() {
		case PhotometricYCbCr, PhotometricPalette, PhotometricCIELab, PhotometricICCLab, PhotometricITULab:
			return resUnsupported, "band count differs (colour model expansion)"
		}
		return resMismatch, "band count differs from GDAL"
	}
	if int64(ds.Width())*int64(ds.Height())*int64(ds.BandCount()) > 60_000_000 {
		return resGDALFail, ""
	}
	rctx, rcancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer rcancel()
	r, err := ds.ReadWindow(rctx, Window{Width: ds.Width(), Height: ds.Height()}, FromOverview(0))
	if err != nil {
		if errors.Is(err, ErrUnsupported) {
			return resUnsupported, err.Error()
		}
		return resMismatch, "read: " + err.Error()
	}
	lossyJPEG := ds.Image().Compression() == CompressionJPEG || ds.Image().Compression() == CompressionOJPEG
	for b, band := range info.Bands {
		var got int
		if r.DataType.IsComplex() {
			vals := make([]float64, 0, 2*r.Width*r.Height)
			for y := 0; y < r.Height; y++ {
				for x := 0; x < r.Width; x++ {
					c := r.ComplexAt(x, y, b)
					vals = append(vals, real(c), imag(c))
				}
			}
			got = gdalChecksum(vals, r.DataType.IsFloat())
		} else {
			got = gdalChecksum(r.Float64s(b), r.DataType.IsFloat())
		}
		if got != band.Checksum {
			if lossyJPEG {
				return resLossy, ""
			}
			return resMismatch, "checksum mismatch"
		}
	}
	return resMatch, ""
}
