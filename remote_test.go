package geotiff

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/jobrunner/geotiff/source"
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

// cogBudgetFile and cogBudgetWindow are the COG and the window of the
// remote budget tests: the window "crossing" of the manifest, 100 x 70
// pixels across six 64 x 64 tiles of the full resolution image.
const cogBudgetFile = "testdata/gdal/cog_uint16_deflate.tif"

var cogBudgetWindow = Window{Col: 40, Row: 30, Width: 100, Height: 70}

// openRemoteCOG serves cogBudgetFile over HTTP and opens it with OpenURL
// in 4 KiB blocks. The decoded block cache is disabled, so that every read
// reaches the HTTP source and its block cache. It returns the dataset and
// its source, whose HTTPStats the budget tests check.
func openRemoteCOG(t *testing.T, opts ...Option) (*Dataset, *source.HTTP) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, cogBudgetFile)
	}))
	t.Cleanup(srv.Close)
	opts = append([]Option{WithCache(NewCache(0)),
		WithHTTPOptions(source.HTTPOptions{BlockSize: 4096, InitialSize: 16 << 10})}, opts...)
	ds, err := OpenURL(bg, srv.URL, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	h, ok := ds.closer.(*source.HTTP)
	if !ok {
		t.Fatalf("OpenURL source is %T, want *source.HTTP", ds.closer)
	}
	return ds, h
}

// TestCOGWindowReadBudget bounds the requests and the bytes that a window
// read of a COG transfers, and checks that the same read again is served
// from the block cache of the HTTP source without a request (CI-008).
//
// The budgets were measured on 2027-01-02 in 220 runs of this read: 20
// with the default GOMAXPROCS, 20 with GOMAXPROCS 1, and 180 with -race
// at GOMAXPROCS 1, 2 and 8 (three times 20 runs each). Every run took 6
// requests and 57344 bytes, the compressed data of the six tiles rounded
// to 14 blocks of 4 KiB, one request per run of adjacent blocks; R and B
// are that maximum. The block hits of the first read varied from 16 to 18
// with the scheduling, as a block shared by two tiles counts as a hit or
// waits for the request in flight, so the second read is only required to
// hit the cache.
func TestCOGWindowReadBudget(t *testing.T) {
	const (
		maxRequests = 6
		maxBytes    = 57344
		runs        = 20
	)
	local := openTest(t, "cog_uint16_deflate.tif")
	want, err := local.ReadWindow(bg, cogBudgetWindow)
	if err != nil {
		t.Fatal(err)
	}
	for run := range runs {
		ds, h := openRemoteCOG(t)
		before := h.Stats()
		r, err := ds.ReadWindow(bg, cogBudgetWindow)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(r.Data, want.Data) {
			t.Fatalf("run %d: remote window differs from the local file", run)
		}
		first := h.Stats()
		if n := first.Requests - before.Requests; n > maxRequests {
			t.Errorf("run %d: window read took %d requests, budget %d", run, n, maxRequests)
		}
		if n := first.BytesFetched - before.BytesFetched; n > maxBytes {
			t.Errorf("run %d: window read transferred %d bytes, budget %d", run, n, maxBytes)
		}
		if _, err := ds.ReadWindow(bg, cogBudgetWindow); err != nil {
			t.Fatal(err)
		}
		second := h.Stats()
		if n := second.Requests - first.Requests; n != 0 {
			t.Errorf("run %d: repeated window read took %d requests, want 0", run, n)
		}
		if second.BytesFetched != first.BytesFetched {
			t.Errorf("run %d: repeated window read transferred %d bytes, want 0", run, second.BytesFetched-first.BytesFetched)
		}
		if second.BlockHits <= first.BlockHits {
			t.Errorf("run %d: repeated window read hit no cached block", run)
		}
	}
}

// TestRemoteOperationBudget reads the window with an operation budget
// below its need: ErrTooLarge without a request, and therefore without
// transferring a byte beyond the budget (CI-008). The window needs 14000
// bytes for its output, 22360 bytes with the source index arrays and the
// output mask, and 8768 bytes more for one 64 x 64 tile with its mask and
// bookkeeping (blockCost): 31128 bytes in all.
func TestRemoteOperationBudget(t *testing.T) {
	const need = 31128
	for _, budget := range []int64{1, 13999, 22360, need - 1} {
		ds, h := openRemoteCOG(t, WithMaxOperationBytes(budget))
		before := h.Stats()
		_, err := ds.ReadWindow(bg, cogBudgetWindow)
		if !errors.Is(err, ErrTooLarge) {
			t.Errorf("budget %d: error %v, want ErrTooLarge", budget, err)
		}
		after := h.Stats()
		if after.Requests != before.Requests || after.BytesFetched != before.BytesFetched {
			t.Errorf("budget %d: refused read took %d requests and %d bytes, want none", budget,
				after.Requests-before.Requests, after.BytesFetched-before.BytesFetched)
		}
	}
	// The exact need succeeds.
	ds, _ := openRemoteCOG(t, WithMaxOperationBytes(need))
	if _, err := ds.ReadWindow(bg, cogBudgetWindow); err != nil {
		t.Errorf("budget %d: %v", int64(need), err)
	}
}
