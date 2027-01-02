package source

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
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

// TestCancelDuringRange cancels a read while the server is in the middle of
// a response body: the read returns context.Canceled within one second and
// the server sees its connection closed (CI-008).
func TestCancelDuringRange(t *testing.T) {
	data := testData(1 << 20)
	midBody := make(chan struct{})
	closed := make(chan struct{})
	stop := make(chan struct{})
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) != 2 {
			http.ServeContent(w, r, "f", time.Unix(0, 0), bytes.NewReader(data))
			return
		}
		// Announce the whole range, send half of it and wait.
		start, end, _, _ := parseContentRange("bytes " + strings.TrimPrefix(r.Header.Get("Range"), "bytes=") + "/*")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(data[start : start+(end-start+1)/2])
		w.(http.Flusher).Flush()
		close(midBody)
		select {
		case <-r.Context().Done():
			close(closed)
		case <-stop: // the test gave up; let srv.Close return
		}
	}))
	defer srv.Close()
	defer close(stop)
	h, err := NewHTTP(context.Background(), srv.URL, &HTTPOptions{BlockSize: 64 << 10, InitialSize: 64 << 10})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := h.ReadAtContext(ctx, make([]byte, 100<<10), 512<<10)
		done <- err
	}()
	select {
	case <-midBody:
	case <-time.After(5 * time.Second):
		t.Fatal("the server never sent half of the body")
	}
	cancelled := time.Now()
	cancel()
	select {
	case err := <-done:
		if d := time.Since(cancelled); d > time.Second {
			t.Errorf("cancelled read returned after %v, want within 1s", d)
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled read: error %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled read did not return within 5s")
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Error("the server did not see the connection closed")
	}
	if got := n.Load(); got != 2 {
		t.Errorf("%d requests, want 2 (no retry after the cancellation)", got)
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

// scriptedTransport answers each request with the next scripted response
// and counts requests.
type scriptedTransport struct {
	mu    sync.Mutex
	resps []func(*http.Request) *http.Response
	calls int
}

func (s *scriptedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := min(s.calls, len(s.resps)-1)
	s.calls++
	return s.resps[i](r), nil
}

func partial(contentRange string, body []byte, hdr ...string) func(*http.Request) *http.Response {
	return func(*http.Request) *http.Response {
		h := http.Header{"Content-Range": {contentRange}}
		for i := 0; i+1 < len(hdr); i += 2 {
			h.Set(hdr[i], hdr[i+1])
		}
		return &http.Response{
			StatusCode: http.StatusPartialContent, Status: "206 Partial Content", Header: h,
			Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body)),
		}
	}
}

func scriptedHTTP(t *testing.T, bs int, resps ...func(*http.Request) *http.Response) (*HTTP, *scriptedTransport, error) {
	t.Helper()
	tr := &scriptedTransport{resps: resps}
	h, err := NewHTTP(context.Background(), "http://example.invalid/f.tif", &HTTPOptions{
		Client: &http.Client{Transport: tr}, BlockSize: bs, InitialSize: bs, MaxRetries: -1,
	})
	return h, tr, err
}

func TestHTTPSizeChange(t *testing.T) {
	h, _, err := scriptedHTTP(t, 4,
		partial("bytes 0-3/8", []byte{0, 1, 2, 3}),
		partial("bytes 4-7/12", []byte{4, 5, 6, 7}),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReadAt(make([]byte, 4), 4); !errors.Is(err, ErrChanged) {
		t.Fatalf("size change not detected: %v", err)
	}
}

func TestHTTPShortBody(t *testing.T) {
	h, _, err := scriptedHTTP(t, 100,
		partial("bytes 0-99/1000", make([]byte, 100)),
		partial("bytes 100-199/1000", make([]byte, 50)),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ReadAt(make([]byte, 10), 100); err == nil {
		t.Fatal("short body accepted")
	}
	h.mu.Lock()
	_, cached := h.blocks[1]
	h.mu.Unlock()
	if cached {
		t.Fatal("rejected response was cached")
	}
}

func TestHTTPRangeEndMismatch(t *testing.T) {
	// Requested 0-99 of a 1000 byte file, server answers 0-49.
	if _, _, err := scriptedHTTP(t, 100, partial("bytes 0-49/1000", make([]byte, 50))); err == nil {
		t.Fatal("range ending before the requested end accepted")
	}
	// The same shortfall is fine when it reaches the end of the file.
	if _, _, err := scriptedHTTP(t, 100, partial("bytes 0-49/50", make([]byte, 50))); err != nil {
		t.Fatalf("short range at end of file rejected: %v", err)
	}
}

func TestHTTPRangeEndBeyondRequest(t *testing.T) {
	data := testData(16)
	h, _, err := scriptedHTTP(t, 4,
		partial("bytes 0-3/16", data[:4]),
		partial("bytes 4-11/16", data[4:12]), // asked for 4-7
	)
	if err != nil {
		t.Fatal(err)
	}
	p := make([]byte, 4)
	if _, err := h.ReadAt(p, 4); err != nil || !bytes.Equal(p, data[4:8]) {
		t.Fatalf("got %v, %v", p, err)
	}
}

func TestHTTPNoValidatorsUnchanged(t *testing.T) {
	data := testData(16)
	h, _, err := scriptedHTTP(t, 4,
		partial("bytes 0-3/16", data[:4]),
		partial("bytes 4-11/16", data[4:12]),
	)
	if err != nil {
		t.Fatal(err)
	}
	p := make([]byte, 8)
	if _, err := h.ReadAt(p, 4); err != nil || !bytes.Equal(p, data[4:12]) {
		t.Fatalf("read failed: %v", err)
	}
}

func TestHTTPWholeFileLengthChange(t *testing.T) {
	whole := func(*http.Request) *http.Response {
		return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(make([]byte, 12))), ContentLength: 12}
	}
	h := &HTTP{url: "http://example.invalid/", size: 8, opt: HTTPOptions{MaxWholeFile: 1 << 20},
		client: &http.Client{Transport: &scriptedTransport{resps: []func(*http.Request) *http.Response{whole}}}}
	if _, _, _, err := h.do(context.Background(), 4, 7, false); !errors.Is(err, ErrChanged) {
		t.Fatalf("whole-file length change not detected: %v", err)
	}
}

// TestEvictedBlocksRefetched reads through a cache smaller than one block:
// every fetched block is evicted at once, so ReadAt fetches each block
// again on its own, including the short last block of the file. The bytes
// and the exact number of requests and fetched bytes are checked.
func TestEvictedBlocksRefetched(t *testing.T) {
	data := testData(950)
	srv, reqs := rangeServer(t, data, nil)
	h, err := NewHTTP(context.Background(), srv.URL, &HTTPOptions{BlockSize: 100, CacheSize: 1, InitialSize: 100, MaxRetries: -1})
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(data))
	if n, err := h.ReadAt(buf, 0); n != len(data) || err != nil || !bytes.Equal(buf, data) {
		t.Fatalf("ReadAt = %d, %v, equal %v", n, err, bytes.Equal(buf, data))
	}
	// The first request (100 bytes), one request for the whole file, then
	// one request per block: 9 full blocks and the last 50 bytes.
	st := h.Stats()
	if st.Requests != 12 || reqs.Load() != 12 || st.BytesFetched != 100+950+950 {
		t.Fatalf("requests %d (server %d), bytes fetched %d; want 12 and 2000", st.Requests, reqs.Load(), st.BytesFetched)
	}
}
