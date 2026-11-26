package geotiff

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/jobrunner/gogeotiff/source"
)

// TestOpenURL reads a COG over HTTP range requests and checks that point
// queries return the same values as the local file while transferring only
// the blocks they need.
func TestOpenURL(t *testing.T) {
	var reqs atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		http.ServeFile(w, r, "testdata/gdal/cog_uint16_deflate.tif")
	}))
	defer srv.Close()

	local := openTest(t, "cog_uint16_deflate.tif")
	ds, err := OpenURL(bg, srv.URL, WithCache(NewCache(16<<20)),
		WithHTTPOptions(source.HTTPOptions{BlockSize: 4096, InitialSize: 16 << 10}))
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	if reqs.Load() != 1 {
		t.Errorf("opening used %d requests, want 1", reqs.Load())
	}
	if ds.Width() != local.Width() || len(ds.Overviews()) != len(local.Overviews()) {
		t.Fatalf("remote and local metadata differ")
	}
	before := reqs.Load()
	x, y, _ := local.ToMap(200.5, 150.5)
	s, err := ds.Sample(bg, x, y)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := local.Sample(bg, x, y)
	if s.Values[0] != want.Values[0] || s.Status != Valid {
		t.Fatalf("remote sample %v, local %v", s, want)
	}
	if n := reqs.Load() - before; n != 1 {
		t.Errorf("point query used %d requests, want 1", n)
	}
	// The same block again: served from the decoded block cache.
	before = reqs.Load()
	if _, err := ds.Sample(bg, x+30, y); err != nil {
		t.Fatal(err)
	}
	if reqs.Load() != before {
		t.Errorf("cached block caused a request")
	}
	r1 := readAll(t, ds)
	r2 := readAll(t, local)
	for i := range r1.Data {
		if r1.Data[i] != r2.Data[i] {
			t.Fatal("remote window differs from local file")
		}
	}
}
