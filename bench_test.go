package geotiff

import (
	"math/rand"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The benchmarks run their set-up before a b.Loop loop, which excludes it
// from the timing and from the allocation counts, so that allocs/op and B/op
// do not depend on the iteration count. tools/qa TestBenchmarksUseLoop
// enforces the use of b.Loop.

// warmUp runs op a few times before the timed loop. The first calls do
// one-off work that is not part of the operation: lazy initialisation in the
// standard library (net/http, decoder state) and the runtime's first
// goroutines for parallel block reads, which later calls reuse.
func warmUp(b testing.TB, op func() error) {
	b.Helper()
	for range 5 {
		if err := op(); err != nil {
			b.Fatalf("warm-up: %v", err)
		}
	}
}

func benchPoints(b testing.TB, ds *Dataset, n int) []Point {
	rnd := rand.New(rand.NewSource(1))
	pts := make([]Point, n)
	for i := range pts {
		x, y, _ := ds.ToMap(rnd.Float64()*float64(ds.Width()), rnd.Float64()*float64(ds.Height()))
		pts[i] = Point{x, y}
	}
	return pts
}

// BenchmarkSampleCached measures a point query whose block is cached: the
// steady state of a server with a warm cache.
func BenchmarkSampleCached(b *testing.B) {
	ds := openTest(b, "cog_uint16_deflate.tif")
	pts := benchPoints(b, ds, 1024)
	vals := make([]float64, 1)
	for _, p := range pts {
		ds.SampleInto(bg, p.X, p.Y, vals)
	}
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		p := pts[i%len(pts)]
		i++
		if _, err := ds.SampleInto(bg, p.X, p.Y, vals); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkSampleCachedParallel uses RunParallel, to which b.Loop does not
// apply; b.ResetTimer excludes the warm-up of the cache.
func BenchmarkSampleCachedParallel(b *testing.B) {
	ds := openTest(b, "cog_uint16_deflate.tif")
	pts := benchPoints(b, ds, 1024)
	for _, p := range pts {
		ds.Sample(bg, p.X, p.Y)
	}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		vals := make([]float64, 1)
		i := 0
		for pb.Next() {
			p := pts[i%len(pts)]
			i++
			if _, err := ds.SampleInto(bg, p.X, p.Y, vals); err != nil {
				b.Error(err)
				return
			}
		}
	})
}

// BenchmarkSampleLonLat adds the WGS 84 to UTM projection.
func BenchmarkSampleLonLat(b *testing.B) {
	ds := openTest(b, "cog_uint16_deflate.tif")
	pts := benchPoints(b, ds, 1024)
	ll := make([]Point, len(pts))
	for i, p := range pts {
		lon, lat, _ := ds.ToLonLat(p.X, p.Y)
		ll[i] = Point{lon, lat}
		ds.Sample(bg, p.X, p.Y)
	}
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		p := ll[i%len(ll)]
		i++
		if _, err := ds.SampleLonLat(bg, p.X, p.Y); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkSampleUncached decodes a block for every query (DEFLATE, 64x64).
func BenchmarkSampleUncached(b *testing.B) {
	ds := openTest(b, "cog_uint16_deflate.tif", WithCache(NewCache(0)))
	pts := benchPoints(b, ds, 1024)
	vals := make([]float64, 1)
	warmUp(b, func() error {
		_, err := ds.SampleInto(bg, pts[0].X, pts[0].Y, vals)
		return err
	})
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		p := pts[i%len(pts)]
		i++
		if _, err := ds.SampleInto(bg, p.X, p.Y, vals); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkOpenRemote opens a COG over HTTP (one range request).
func BenchmarkOpenRemote(b *testing.B) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "testdata/gdal/cog_uint16_deflate.tif")
	}))
	defer srv.Close()
	warmUp(b, func() error {
		ds, err := OpenURL(bg, srv.URL)
		if err == nil {
			ds.Close()
		}
		return err
	})
	b.ReportAllocs()
	for b.Loop() {
		ds, err := OpenURL(bg, srv.URL)
		if err != nil {
			b.Fatal(err)
		}
		ds.Close()
	}
}

// openUncached opens path without a block cache, so that every point query
// decodes its block, and warms up the decoder.
func openUncached(b testing.TB, path string) *Dataset {
	ds, err := OpenFile(path, WithCache(NewCache(0)))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { ds.Close() })
	warmUp(b, func() error {
		_, err := ds.SamplePixel(bg, 0, 0)
		return err
	})
	return ds
}

// samplePixelAt queries the i-th pixel of ds in row-major order, wrapping
// around at the end of the image.
func samplePixelAt(b testing.TB, ds *Dataset, i int) {
	w, h := ds.Width(), ds.Height()
	if _, err := ds.SamplePixel(bg, i%w, (i/w)%h); err != nil {
		b.Fatal(err)
	}
}

// BenchmarkSampleUncachedLERCMask decodes a Float32 LERC block with a
// validity mask for every query.
func BenchmarkSampleUncachedLERCMask(b *testing.B) {
	ds := openUncached(b, "lerc/testdata/gdal/lerc_float32_with_mask.tif")
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		samplePixelAt(b, ds, i)
		i++
	}
}

// BenchmarkSampleUncachedLERCAllValid decodes a LERC block without a mask
// for every query.
func BenchmarkSampleUncachedLERCAllValid(b *testing.B) {
	ds := openUncached(b, "lerc/testdata/gdal/byte_LERC_tiled.tif")
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		samplePixelAt(b, ds, i)
		i++
	}
}

// BenchmarkSampleUncachedLERCZSTD decodes a LERC block wrapped in
// Zstandard for every query.
func BenchmarkSampleUncachedLERCZSTD(b *testing.B) {
	ds := openUncached(b, "lerc/testdata/gdal-zstd/byte_LERC_ZSTD_tiled.tif")
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		samplePixelAt(b, ds, i)
		i++
	}
}

// BenchmarkReadWindowCached reads the full resolution image (16 DEFLATE
// blocks of 64x64) with a warm cache.
func BenchmarkReadWindowCached(b *testing.B) {
	ds := openTest(b, "cog_uint16_deflate.tif")
	win := Window{Width: ds.Width(), Height: ds.Height()}
	warmUp(b, func() error {
		_, err := ds.ReadWindow(bg, win)
		return err
	})
	b.ReportAllocs()
	for b.Loop() {
		if _, err := ds.ReadWindow(bg, win); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkReadWindowUncached decodes every block of the window per call.
func BenchmarkReadWindowUncached(b *testing.B) {
	ds := openTest(b, "cog_uint16_deflate.tif", WithCache(NewCache(0)))
	win := Window{Width: ds.Width(), Height: ds.Height()}
	warmUp(b, func() error {
		_, err := ds.ReadWindow(bg, win)
		return err
	})
	b.ReportAllocs()
	for b.Loop() {
		if _, err := ds.ReadWindow(bg, win); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkReadWindowLERCMask reads a LERC block with a validity mask, which
// makes ReadWindow build Raster.Mask from the codec bitmap.
func BenchmarkReadWindowLERCMask(b *testing.B) {
	ds, err := OpenFile("lerc/testdata/gdal/lerc_float32_with_mask.tif")
	if err != nil {
		b.Fatal(err)
	}
	defer ds.Close()
	win := Window{Width: ds.Width(), Height: ds.Height()}
	warmUp(b, func() error {
		_, err := ds.ReadWindow(bg, win)
		return err
	})
	b.ReportAllocs()
	for b.Loop() {
		if _, err := ds.ReadWindow(bg, win); err != nil {
			b.Fatal(err)
		}
	}
}
