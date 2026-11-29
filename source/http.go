// Package source provides random access readers for remote files.
//
// HTTP implements io.ReaderAt over HTTP range requests. It is tuned for
// Cloud Optimized GeoTIFFs: the first request fetches the header area that
// holds all IFDs, reads are rounded to fixed size blocks that are kept in an
// LRU cache, adjacent missing blocks are fetched with a single request, and
// concurrent reads of the same block share one request.
package source

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrRangeUnsupported reports a server that ignores range requests for
	// a file too large to download completely.
	ErrRangeUnsupported = errors.New("source: server does not support range requests")
	// ErrChanged reports that the remote file changed while it was read
	// (its total size, ETag or Last-Modified header differs from the first response).
	ErrChanged = errors.New("source: remote file changed")
)

// HTTPOptions configures an HTTP source. The zero value is usable.
type HTTPOptions struct {
	// Client is the HTTP client; http.DefaultClient if nil.
	Client *http.Client
	// Header is added to every request (for example Authorization).
	Header http.Header
	// BlockSize is the unit of fetching and caching. Default 64 KiB.
	BlockSize int
	// CacheSize bounds the bytes kept in the block cache. Default 32 MiB.
	CacheSize int64
	// InitialSize is the number of bytes fetched by the first request,
	// which should cover the TIFF header and IFDs. Default 64 KiB.
	InitialSize int
	// MaxRetries is the number of retries for failed requests (network
	// errors, 429 and 5xx responses). Default 2; negative disables retries.
	MaxRetries int
	// MaxWholeFile is the largest file that is downloaded completely when
	// the server ignores range requests. Default 16 MiB.
	MaxWholeFile int64
}

// HTTPStats counts the work done by an HTTP source.
type HTTPStats struct {
	Requests     uint64 // HTTP requests sent (including retries)
	BytesFetched uint64 // response body bytes received
	BlockHits    uint64 // blocks served from the cache
	BlockMisses  uint64 // blocks that had to be fetched
}

// HTTP is a random access reader over HTTP range requests. It is safe for
// concurrent use.
type HTTP struct {
	url     string
	opt     HTTPOptions
	client  *http.Client
	size    int64
	etag    string
	lastMod string
	whole   []byte // complete file when the server ignores ranges

	mu       sync.Mutex
	used     int64
	ll       *list.List
	blocks   map[int64]*list.Element
	inflight map[int64]*fetch

	requests, fetched, hits, misses atomic.Uint64
}

type cachedBlock struct {
	idx  int64
	data []byte
}

type fetch struct {
	done chan struct{}
	data []byte
	err  error
}

// NewHTTP opens url, fetching the first InitialSize bytes to learn the file
// size and to warm the cache with the TIFF header.
func NewHTTP(ctx context.Context, url string, opt *HTTPOptions) (*HTTP, error) {
	h := &HTTP{url: url, ll: list.New(), blocks: map[int64]*list.Element{}, inflight: map[int64]*fetch{}}
	if opt != nil {
		h.opt = *opt
	}
	if h.opt.BlockSize <= 0 {
		h.opt.BlockSize = 64 << 10
	}
	if h.opt.CacheSize <= 0 {
		h.opt.CacheSize = 32 << 20
	}
	if h.opt.InitialSize <= 0 {
		h.opt.InitialSize = 64 << 10
	}
	if h.opt.MaxRetries == 0 {
		h.opt.MaxRetries = 2
	}
	if h.opt.MaxWholeFile <= 0 {
		h.opt.MaxWholeFile = 16 << 20
	}
	h.client = h.opt.Client
	if h.client == nil {
		h.client = http.DefaultClient
	}
	bs := int64(h.opt.BlockSize)
	initial := (int64(h.opt.InitialSize) + bs - 1) / bs * bs
	body, total, err := h.get(ctx, 0, initial-1, true)
	if err != nil {
		return nil, err
	}
	if h.whole != nil {
		return h, nil
	}
	h.size = total
	h.mu.Lock()
	for i := int64(0); i*bs < int64(len(body)); i++ {
		end := min((i+1)*bs, int64(len(body)))
		if end-i*bs == bs || end == h.size {
			h.add(i, body[i*bs:end])
		}
	}
	h.mu.Unlock()
	return h, nil
}

// Size returns the size of the remote file.
func (h *HTTP) Size() int64 { return h.size }

// URL returns the URL of the remote file.
func (h *HTTP) URL() string { return h.url }

// Stats returns request and cache counters.
func (h *HTTP) Stats() HTTPStats {
	return HTTPStats{Requests: h.requests.Load(), BytesFetched: h.fetched.Load(), BlockHits: h.hits.Load(), BlockMisses: h.misses.Load()}
}

// Close drops the cached blocks.
func (h *HTTP) Close() error {
	h.mu.Lock()
	h.ll.Init()
	h.blocks = map[int64]*list.Element{}
	h.used = 0
	h.mu.Unlock()
	return nil
}

// ReadAt implements io.ReaderAt.
func (h *HTTP) ReadAt(p []byte, off int64) (int, error) {
	return h.ReadAtContext(context.Background(), p, off)
}

// ReadAtContext is ReadAt with cancellation.
func (h *HTTP) ReadAtContext(ctx context.Context, p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("source: negative offset")
	}
	if off >= h.size {
		return 0, io.EOF
	}
	end := min(off+int64(len(p)), h.size)
	if h.whole != nil {
		n := copy(p, h.whole[off:end])
		if n < len(p) {
			return n, io.EOF
		}
		return n, nil
	}
	bs := int64(h.opt.BlockSize)
	first, last := off/bs, (end-1)/bs
	got := make(map[int64][]byte, last-first+1)
	var waits []*fetch
	var waitIdx []int64
	var missing []int64

	h.mu.Lock()
	for i := first; i <= last; i++ {
		if e, ok := h.blocks[i]; ok {
			h.ll.MoveToFront(e)
			got[i] = e.Value.(*cachedBlock).data
			h.hits.Add(1)
			continue
		}
		if f, ok := h.inflight[i]; ok {
			waits = append(waits, f)
			waitIdx = append(waitIdx, i)
			continue
		}
		f := &fetch{done: make(chan struct{})}
		h.inflight[i] = f
		missing = append(missing, i)
		h.misses.Add(1)
	}
	h.mu.Unlock()

	// Fetch runs of consecutive missing blocks, one request per run.
	if len(missing) > 0 {
		var runs [][2]int64
		start := missing[0]
		for k := 1; k <= len(missing); k++ {
			if k == len(missing) || missing[k] != missing[k-1]+1 {
				runs = append(runs, [2]int64{start, missing[k-1]})
				if k < len(missing) {
					start = missing[k]
				}
			}
		}
		var wg sync.WaitGroup
		errs := make([]error, len(runs))
		for ri, run := range runs {
			wg.Add(1)
			go func(ri int, a, b int64) {
				defer wg.Done()
				errs[ri] = h.fetchRun(ctx, a, b)
			}(ri, run[0], run[1])
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				return 0, err
			}
		}
		h.mu.Lock()
		for _, i := range missing {
			if e, ok := h.blocks[i]; ok {
				got[i] = e.Value.(*cachedBlock).data
			}
		}
		h.mu.Unlock()
	}
	for k, f := range waits {
		select {
		case <-f.done:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
		if f.err != nil {
			// Another reader's request failed (maybe its context was
			// cancelled): fetch the block ourselves.
			data, err := h.fetchOwn(ctx, waitIdx[k])
			if err != nil {
				return 0, err
			}
			got[waitIdx[k]] = data
		} else {
			got[waitIdx[k]] = f.data
		}
	}
	for i := first; i <= last; i++ {
		if _, ok := got[i]; !ok {
			// Evicted between fetch and copy (tiny cache): fetch again.
			data, err := h.fetchOwn(ctx, i)
			if err != nil {
				return 0, err
			}
			got[i] = data
		}
	}

	n := 0
	for i := first; i <= last; i++ {
		b := got[i]
		bStart := i * bs
		from := max(off, bStart) - bStart
		to := min(end, bStart+int64(len(b))) - bStart
		if from < to {
			n += copy(p[max(off, bStart)-off:], b[from:to])
		}
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// fetchOwn fetches a single block directly and caches it.
func (h *HTTP) fetchOwn(ctx context.Context, i int64) ([]byte, error) {
	bs := int64(h.opt.BlockSize)
	data, _, err := h.get(ctx, i*bs, min((i+1)*bs, h.size)-1, false)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	h.add(i, data)
	h.mu.Unlock()
	return data, nil
}

// fetchRun fetches blocks a..b (inclusive), all registered as in flight by
// the caller, stores them and wakes waiting readers.
func (h *HTTP) fetchRun(ctx context.Context, a, b int64) error {
	bs := int64(h.opt.BlockSize)
	body, _, err := h.get(ctx, a*bs, min((b+1)*bs, h.size)-1, false)
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := a; i <= b; i++ {
		f := h.inflight[i]
		delete(h.inflight, i)
		if err == nil {
			lo := (i - a) * bs
			hi := min(lo+bs, int64(len(body)))
			if lo < hi {
				data := body[lo:hi:hi]
				h.add(i, data)
				if f != nil {
					f.data = data
				}
			} else if f != nil {
				f.err = io.ErrUnexpectedEOF
			}
		} else if f != nil {
			f.err = err
		}
		if f != nil {
			close(f.done)
		}
	}
	return err
}

// add inserts a block; h.mu must be held.
func (h *HTTP) add(i int64, data []byte) {
	if _, ok := h.blocks[i]; ok {
		return
	}
	h.blocks[i] = h.ll.PushFront(&cachedBlock{idx: i, data: data})
	h.used += int64(len(data))
	for h.used > h.opt.CacheSize {
		e := h.ll.Back()
		if e == nil {
			break
		}
		cb := e.Value.(*cachedBlock)
		h.ll.Remove(e)
		delete(h.blocks, cb.idx)
		h.used -= int64(len(cb.data))
	}
}

// get performs a range request for bytes [start, end] with retries. On the
// first request it also returns the total file size and records validators.
func (h *HTTP) get(ctx context.Context, start, end int64, first bool) ([]byte, int64, error) {
	var lastErr error
	retries := max(h.opt.MaxRetries, 0)
	for attempt := 0; attempt <= retries; attempt++ {
		if attempt > 0 {
			t := time.NewTimer(time.Duration(100<<(attempt-1)) * time.Millisecond)
			select {
			case <-ctx.Done():
				t.Stop()
				return nil, 0, ctx.Err()
			case <-t.C:
			}
		}
		body, total, retry, err := h.do(ctx, start, end, first)
		if err == nil {
			return body, total, nil
		}
		lastErr = err
		if !retry || ctx.Err() != nil {
			break
		}
	}
	return nil, 0, lastErr
}

func (h *HTTP) do(ctx context.Context, start, end int64, first bool) (body []byte, total int64, retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.url, nil)
	if err != nil {
		return nil, 0, false, err
	}
	for k, vs := range h.opt.Header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	h.requests.Add(1)
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, 0, ctx.Err() == nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	switch {
	case resp.StatusCode == http.StatusPartialContent:
	case resp.StatusCode == http.StatusOK:
		// The server ignored the range: accept small files completely.
		if resp.ContentLength > h.opt.MaxWholeFile {
			return nil, 0, false, fmt.Errorf("%w (%s, %d bytes)", ErrRangeUnsupported, h.url, resp.ContentLength)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, h.opt.MaxWholeFile+1))
		if err != nil {
			return nil, 0, true, err
		}
		if int64(len(data)) > h.opt.MaxWholeFile {
			return nil, 0, false, fmt.Errorf("%w (%s)", ErrRangeUnsupported, h.url)
		}
		h.fetched.Add(uint64(len(data)))
		if first {
			h.whole, h.size = data, int64(len(data))
			h.etag, h.lastMod = resp.Header.Get("ETag"), resp.Header.Get("Last-Modified")
			return data, h.size, false, nil
		}
		if err := h.checkValidators(resp); err != nil {
			return nil, 0, false, err
		}
		if int64(len(data)) != h.size {
			return nil, 0, false, fmt.Errorf("%w: %s (size %d, was %d)", ErrChanged, h.url, len(data), h.size)
		}
		if start >= int64(len(data)) {
			return nil, 0, false, io.ErrUnexpectedEOF
		}
		return data[start:min(end+1, int64(len(data)))], int64(len(data)), false, nil
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		return nil, 0, false, fmt.Errorf("source: %s: range %d-%d not satisfiable", h.url, start, end)
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return nil, 0, true, fmt.Errorf("source: %s: %s", h.url, resp.Status)
	default:
		return nil, 0, false, fmt.Errorf("source: %s: %s", h.url, resp.Status)
	}

	rs, re, tot, ok := parseContentRange(resp.Header.Get("Content-Range"))
	if !ok || rs != start || tot < 0 || re >= tot {
		return nil, 0, false, fmt.Errorf("source: %s: unexpected Content-Range %q", h.url, resp.Header.Get("Content-Range"))
	}
	if !first && tot != h.size {
		return nil, 0, false, fmt.Errorf("%w: %s (size %d, was %d)", ErrChanged, h.url, tot, h.size)
	}
	// The server may answer fewer bytes than requested only at the end of
	// the file, and more bytes than requested (rounding up) is tolerated:
	// only the requested bytes are used.
	if re < end && re != tot-1 {
		return nil, 0, false, fmt.Errorf("source: %s: Content-Range %q ends before the requested byte %d", h.url, resp.Header.Get("Content-Range"), end)
	}
	want := min(re, end) - rs + 1
	data, err := io.ReadAll(io.LimitReader(resp.Body, want))
	if err != nil {
		return nil, 0, true, err
	}
	h.fetched.Add(uint64(len(data)))
	if int64(len(data)) != want {
		return nil, 0, false, fmt.Errorf("source: %s: short response body (%d of %d bytes): %w", h.url, len(data), want, io.ErrUnexpectedEOF)
	}
	if first {
		h.etag, h.lastMod = resp.Header.Get("ETag"), resp.Header.Get("Last-Modified")
	} else if err := h.checkValidators(resp); err != nil {
		return nil, 0, false, err
	}
	return data, tot, false, nil
}

func (h *HTTP) checkValidators(resp *http.Response) error {
	if et := resp.Header.Get("ETag"); h.etag != "" && et != "" && et != h.etag {
		return fmt.Errorf("%w: %s (ETag %s, was %s)", ErrChanged, h.url, et, h.etag)
	}
	if lm := resp.Header.Get("Last-Modified"); h.etag == "" && h.lastMod != "" && lm != "" && lm != h.lastMod {
		return fmt.Errorf("%w: %s (Last-Modified %s, was %s)", ErrChanged, h.url, lm, h.lastMod)
	}
	return nil
}

// parseContentRange parses "bytes start-end/total"; total is -1 for "*".
func parseContentRange(s string) (start, end, total int64, ok bool) {
	s, found := strings.CutPrefix(strings.TrimSpace(s), "bytes ")
	if !found {
		return 0, 0, 0, false
	}
	rng, tot, found := strings.Cut(s, "/")
	if !found {
		return 0, 0, 0, false
	}
	a, b, found := strings.Cut(rng, "-")
	if !found {
		return 0, 0, 0, false
	}
	var err error
	if start, err = strconv.ParseInt(a, 10, 64); err != nil {
		return 0, 0, 0, false
	}
	if end, err = strconv.ParseInt(b, 10, 64); err != nil || end < start {
		return 0, 0, 0, false
	}
	if tot == "*" {
		return start, end, -1, true
	}
	if total, err = strconv.ParseInt(tot, 10, 64); err != nil {
		return 0, 0, 0, false
	}
	return start, end, total, true
}
