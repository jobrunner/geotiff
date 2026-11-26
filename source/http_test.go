package source

import (
	"bytes"
	"context"
	"errors"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testData(n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(1)).Read(b)
	return b
}

// rangeServer serves data with http.ServeContent (full Range support).
func rangeServer(t *testing.T, data []byte, etag *atomic.Value) (*httptest.Server, *atomic.Int64) {
	var reqs atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		if etag != nil {
			w.Header().Set("ETag", etag.Load().(string))
		}
		http.ServeContent(w, r, "f.tif", time.Unix(0, 0), bytes.NewReader(data))
	}))
	t.Cleanup(srv.Close)
	return srv, &reqs
}

func TestReadAtMatchesData(t *testing.T) {
	data := testData(1<<20 + 123)
	srv, _ := rangeServer(t, data, nil)
	h, err := NewHTTP(context.Background(), srv.URL, &HTTPOptions{BlockSize: 4096, CacheSize: 64 << 10})
	if err != nil {
		t.Fatal(err)
	}
	if h.Size() != int64(len(data)) {
		t.Fatalf("size %d, want %d", h.Size(), len(data))
	}
	rnd := rand.New(rand.NewSource(2))
	for i := 0; i < 300; i++ {
		off := rnd.Int63n(int64(len(data)))
		n := rnd.Intn(20000) + 1
		buf := make([]byte, n)
		got, err := h.ReadAt(buf, off)
		want := data[off:min(off+int64(n), int64(len(data)))]
		if got != len(want) || !bytes.Equal(buf[:got], want) {
			t.Fatalf("ReadAt(%d, %d) = %d bytes, err %v", n, off, got, err)
		}
		if got < n && err == nil {
			t.Fatalf("short read without error")
		}
	}
}

func TestCoalescingAndCaching(t *testing.T) {
	data := testData(1 << 20)
	srv, reqs := rangeServer(t, data, nil)
	h, err := NewHTTP(context.Background(), srv.URL, &HTTPOptions{BlockSize: 16 << 10, InitialSize: 16 << 10})
	if err != nil {
		t.Fatal(err)
	}
	if reqs.Load() != 1 {
		t.Fatalf("open used %d requests", reqs.Load())
	}
	// 10 consecutive missing blocks: a single request.
	buf := make([]byte, 160<<10)
	if _, err := h.ReadAt(buf, 100<<10); err != nil {
		t.Fatal(err)
	}
	if reqs.Load() != 2 {
		t.Fatalf("contiguous read used %d requests, want 1", reqs.Load()-1)
	}
	// Cached now.
	if _, err := h.ReadAt(buf[:1000], 120<<10); err != nil {
		t.Fatal(err)
	}
	if reqs.Load() != 2 {
		t.Fatalf("cached read issued a request")
	}
	// The header block fetched at open is cached too.
	if _, err := h.ReadAt(buf[:100], 0); err != nil || reqs.Load() != 2 {
		t.Fatalf("header block not cached")
	}
}

func TestConcurrentReadsShareRequests(t *testing.T) {
	data := testData(1 << 20)
	var reqs atomic.Int64
	gate := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reqs.Add(1) > 1 {
			<-gate // hold block requests until all readers are waiting
		}
		http.ServeContent(w, r, "f", time.Unix(0, 0), bytes.NewReader(data))
	}))
	defer srv.Close()
	h, err := NewHTTP(context.Background(), srv.URL, &HTTPOptions{BlockSize: 64 << 10, InitialSize: 64 << 10})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 100)
			if _, err := h.ReadAt(buf, 500<<10); err != nil || !bytes.Equal(buf, data[500<<10:500<<10+100]) {
				t.Error("concurrent read failed", err)
			}
		}()
	}
	time.Sleep(100 * time.Millisecond)
	close(gate)
	wg.Wait()
	if reqs.Load() != 2 {
		t.Fatalf("20 concurrent readers of one block caused %d requests, want 1", reqs.Load()-1)
	}
}

func TestServerWithoutRangeSupport(t *testing.T) {
	small := testData(5000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(small) // ignores Range: 200 with the whole body
	}))
	defer srv.Close()
	h, err := NewHTTP(context.Background(), srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 100)
	if _, err := h.ReadAt(buf, 4000); err != nil || !bytes.Equal(buf, small[4000:4100]) {
		t.Fatalf("whole-file fallback: %v", err)
	}
	if _, err := NewHTTP(context.Background(), srv.URL, &HTTPOptions{MaxWholeFile: 1000}); !errors.Is(err, ErrRangeUnsupported) {
		t.Fatalf("large file without range support: %v", err)
	}
}

func TestDetectsChangedFile(t *testing.T) {
	data := testData(1 << 20)
	var etag atomic.Value
	etag.Store(`"v1"`)
	srv, _ := rangeServer(t, data, &etag)
	h, err := NewHTTP(context.Background(), srv.URL, &HTTPOptions{BlockSize: 4096, InitialSize: 4096})
	if err != nil {
		t.Fatal(err)
	}
	etag.Store(`"v2"`)
	if _, err := h.ReadAt(make([]byte, 10), 500000); !errors.Is(err, ErrChanged) {
		t.Fatalf("changed ETag not detected: %v", err)
	}
}

func TestRetriesAndHeaders(t *testing.T) {
	data := testData(100000)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer x" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if calls.Add(1) == 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		http.ServeContent(w, r, "f", time.Unix(0, 0), bytes.NewReader(data))
	}))
	defer srv.Close()
	opt := &HTTPOptions{Header: http.Header{"Authorization": {"Bearer x"}}, BlockSize: 4096, InitialSize: 4096}
	h, err := NewHTTP(context.Background(), srv.URL, opt)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 10)
	if _, err := h.ReadAt(buf, 50000); err != nil || !bytes.Equal(buf, data[50000:50010]) {
		t.Fatalf("read after a 503: %v", err)
	}
	if st := h.Stats(); st.Requests != 3 {
		t.Fatalf("%d requests, want 3 (open, 503, retry)", st.Requests)
	}
	if _, err := NewHTTP(context.Background(), srv.URL, nil); err == nil {
		t.Fatal("missing Authorization header accepted")
	}
}

func TestContextCancel(t *testing.T) {
	data := testData(1 << 20)
	block := make(chan struct{})
	defer close(block)
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) > 1 {
			select {
			case <-block:
			case <-r.Context().Done():
			}
			return
		}
		http.ServeContent(w, r, "f", time.Unix(0, 0), bytes.NewReader(data))
	}))
	defer srv.Close()
	h, err := NewHTTP(context.Background(), srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := h.ReadAtContext(ctx, make([]byte, 10), 900000); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelled read: %v", err)
	}
}

func TestParseContentRange(t *testing.T) {
	for _, c := range []struct {
		in        string
		s, e, tot int64
		ok        bool
	}{
		{"bytes 0-99/1000", 0, 99, 1000, true},
		{"bytes 10-19/*", 10, 19, -1, true},
		{"bytes 5-1/10", 0, 0, 0, false},
		{"items 0-1/2", 0, 0, 0, false},
		{"bytes x-1/2", 0, 0, 0, false},
	} {
		s, e, tot, ok := parseContentRange(c.in)
		if ok != c.ok || (ok && (s != c.s || e != c.e || tot != c.tot)) {
			t.Errorf("%q: %d %d %d %v", c.in, s, e, tot, ok)
		}
	}
}
