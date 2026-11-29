package geotiff

import (
	"math/rand"
	"net/http"
	"net/http/httptest"
	"testing"
)

func benchPoints(b *testing.B, ds *Dataset, n int) []Point {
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
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p := pts[i%len(pts)]
		if _, err := ds.SampleInto(bg, p.X, p.Y, vals); err != nil {
			b.Fatal(err)
		}
	}
}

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
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p := ll[i%len(ll)]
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
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p := pts[i%len(pts)]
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
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		ds, err := OpenURL(bg, srv.URL)
		if err != nil {
			b.Fatal(err)
		}
		ds.Close()
	}
}

// benchSampleLERC decodes a LERC block for every point query (no cache).
func benchSampleLERC(b *testing.B, name string) {
	benchSampleLERCPath(b, "lerc/testdata/gdal/"+name)
}

func benchSampleLERCPath(b *testing.B, path string) {
	ds, err := OpenFile(path, WithCache(NewCache(0)))
	if err != nil {
		b.Fatal(err)
	}
	defer ds.Close()
	w, h := ds.Width(), ds.Height()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ds.SamplePixel(bg, i%w, (i/w)%h); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkSampleUncachedLERCMask decodes a Float32 LERC block with a
// validity mask for every query.
func BenchmarkSampleUncachedLERCMask(b *testing.B) {
	benchSampleLERC(b, "lerc_float32_with_mask.tif")
}

// BenchmarkSampleUncachedLERCAllValid decodes a LERC block without a mask
// for every query.
func BenchmarkSampleUncachedLERCAllValid(b *testing.B) {
	benchSampleLERC(b, "byte_LERC_tiled.tif")
}

// BenchmarkSampleUncachedLERCZSTD decodes a LERC block wrapped in
// Zstandard for every query.
func BenchmarkSampleUncachedLERCZSTD(b *testing.B) {
	benchSampleLERCPath(b, "lerc/testdata/gdal-zstd/byte_LERC_ZSTD_tiled.tif")
}

// BenchmarkReadWindowCached reads the full resolution image (16 DEFLATE
// blocks of 64x64) with a warm cache.
func BenchmarkReadWindowCached(b *testing.B) {
	ds := openTest(b, "cog_uint16_deflate.tif")
	win := Window{Width: ds.Width(), Height: ds.Height()}
	if _, err := ds.ReadWindow(bg, win); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ds.ReadWindow(bg, win); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkReadWindowUncached decodes every block of the window per call.
func BenchmarkReadWindowUncached(b *testing.B) {
	ds := openTest(b, "cog_uint16_deflate.tif", WithCache(NewCache(0)))
	win := Window{Width: ds.Width(), Height: ds.Height()}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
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
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ds.ReadWindow(bg, win); err != nil {
			b.Fatal(err)
		}
	}
}
