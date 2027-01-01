package source

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// pipeListener is an in-memory net.Listener. FuzzRangeReader serves its
// httptest server over it, so that connections closed early by the client
// do not use up the ephemeral ports of the machine.
type pipeListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80} }

func (l *pipeListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.conns <- server:
		return client, nil
	case <-l.done:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// rangeScript is the behaviour of the fuzzed server for one input: each
// request takes the next operation of ops; honest answers serve file.
type rangeScript struct {
	mu   sync.Mutex
	file []byte
	ops  []byte
	next int
	cr   string // Content-Range of operation rangeRawCR
	// firstChanged records that the first request, which sets the ETag
	// the reader keeps, was answered with the changed file.
	firstChanged bool
}

// Server operations of FuzzRangeReader.
const (
	rangeHonest    = iota // 206 with the requested bytes
	rangeWhole            // 200 with the whole file
	rangeRawCR            // 206 with the fuzzed Content-Range and the requested bytes
	rangeShort            // 206 with a body shorter than the Content-Range says
	rangeLong             // 206 with a body longer than the Content-Range says
	rangeNotSat           // 416
	rangeServerErr        // 500
	rangeNotFound         // 404
	rangeNewETag          // 206 with the bytes of a changed file under another ETag
	rangeNewTotal         // 206 with another total size
	rangeNoCR             // 206 without Content-Range
	rangeStarTotal        // 206 with an unknown total size
	rangeOps
)

// extraByte fills the bytes that rangeLong sends beyond the requested
// range; no read may return it in place of file data.
const extraByte = 0xee

// op returns the operation and its argument for the next request, with the
// file and the Content-Range of rangeRawCR.
func (s *rangeScript) op() (op, arg int, file []byte, cr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op = rangeHonest
	if len(s.ops) > 0 {
		b := s.ops[s.next%len(s.ops)]
		op, arg = int(b)%rangeOps, int(b)/rangeOps
	}
	if s.next == 0 {
		s.firstChanged = op == rangeNewETag
	}
	s.next++
	return op, arg, s.file, s.cr
}

// changedFile returns the file that rangeNewETag serves: every byte of
// file inverted.
func changedFile(file []byte) []byte {
	out := make([]byte, len(file))
	for i, c := range file {
		out[i] = ^c
	}
	return out
}

func (s *rangeScript) serve(w http.ResponseWriter, r *http.Request) {
	op, arg, file, rawCR := s.op()
	size := len(file)
	w.Header().Set("ETag", `"a"`)
	if op == rangeWhole {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(file)
		return
	}
	a, b, ok := requestRange(r.Header.Get("Range"))
	switch {
	case op == rangeServerErr:
		w.WriteHeader(http.StatusInternalServerError)
		return
	case op == rangeNotFound:
		w.WriteHeader(http.StatusNotFound)
		return
	case op == rangeNotSat || !ok || a >= int64(size):
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	e := min(b, int64(size)-1)
	body := file[a : e+1]
	cr := fmt.Sprintf("bytes %d-%d/%d", a, e, size)
	switch op {
	case rangeRawCR:
		cr = rawCR
	case rangeShort:
		body = body[:max(0, len(body)-1-arg)]
	case rangeLong:
		body = append(append([]byte(nil), body...), bytes.Repeat([]byte{extraByte}, arg+1)...)
	case rangeNewETag:
		w.Header().Set("ETag", `"b"`)
		body = changedFile(file)[a : e+1]
	case rangeNewTotal:
		cr = fmt.Sprintf("bytes %d-%d/%d", a, e, size+1+arg)
	case rangeNoCR:
		cr = ""
	case rangeStarTotal:
		cr = fmt.Sprintf("bytes %d-%d/*", a, e)
	}
	if cr != "" {
		w.Header().Set("Content-Range", cr)
	}
	w.WriteHeader(http.StatusPartialContent)
	_, _ = w.Write(body)
}

// requestRange parses the "bytes=a-b" header the reader sends.
func requestRange(s string) (a, b int64, ok bool) {
	s, found := strings.CutPrefix(s, "bytes=")
	if !found {
		return 0, 0, false
	}
	from, to, found := strings.Cut(s, "-")
	if !found {
		return 0, 0, false
	}
	a, err1 := strconv.ParseInt(from, 10, 64)
	b, err2 := strconv.ParseInt(to, 10, 64)
	return a, b, err1 == nil && err2 == nil && a >= 0 && b >= a
}

const (
	// fuzzInputTimeout is the deadline of the reads of one fuzz input; an
	// input whose reads are still running when it expires fails.
	fuzzInputTimeout = 5 * time.Second
	// fuzzWatchdog ends the test process when one input runs that long
	// (see fuzzWatchdog in the root package).
	fuzzWatchdog = 20 * time.Second
)

// FuzzRangeReader runs the HTTP range reader against an httptest server
// whose answers follow a fuzzed script: correct ranges, the whole file,
// arbitrary Content-Range headers, short and long bodies, error statuses,
// changed validators and sizes. It reads at fuzzed offsets, twice at the
// same time to exercise shared requests. Nothing may panic or hang, a read
// without error must fill the buffer, and every byte a read returns must
// be the byte at that offset of the version of the file the reader opened:
// the changed file served under another ETag must never reach a read.
func FuzzRangeReader(f *testing.F) {
	var script rangeScript
	l := newPipeListener()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(script.serve))
	_ = srv.Listener.Close()
	srv.Listener = l
	srv.Start()
	f.Cleanup(srv.Close)
	client := &http.Client{Transport: &http.Transport{DialContext: l.dial, MaxIdleConnsPerHost: 8}}

	file := make([]byte, 3000)
	for i := range file {
		file[i] = byte(i * 13)
	}
	// file, script, Content-Range of rangeRawCR, block size, initial size,
	// offset, length, CacheSize small.
	f.Add(file, []byte{}, "", uint16(256), uint16(512), int64(700), uint16(1500), false)
	f.Add(file, []byte{rangeWhole}, "", uint16(256), uint16(512), int64(2900), uint16(200), false)
	f.Add(file, []byte{rangeHonest, rangeRawCR}, "bytes 512-767/3000", uint16(256), uint16(512), int64(600), uint16(100), true)
	f.Add(file, []byte{rangeRawCR}, "bytes 0-9/10", uint16(64), uint16(64), int64(5), uint16(10), false)
	f.Add(file, []byte{rangeHonest, rangeShort, rangeLong + rangeOps}, "", uint16(100), uint16(100), int64(150), uint16(300), true)
	f.Add(file, []byte{rangeHonest, rangeNewETag}, "", uint16(128), uint16(128), int64(1000), uint16(10), false)
	f.Add(file, []byte{rangeHonest, rangeNewTotal}, "", uint16(128), uint16(128), int64(1000), uint16(10), false)
	f.Add(file, []byte{rangeStarTotal}, "", uint16(128), uint16(128), int64(0), uint16(10), false)
	f.Add(file, []byte{rangeHonest, rangeServerErr, rangeNotSat, rangeNoCR, rangeNotFound}, "", uint16(16), uint16(16), int64(20), uint16(200), true)
	f.Add(file[:10], []byte{rangeRawCR}, "bytes 0-9223372036854775806/9223372036854775807", uint16(4), uint16(4), int64(9223372036854775000), uint16(8), false)
	f.Fuzz(func(t *testing.T, data, ops []byte, cr string, blockSize, initialSize uint16, off int64, n uint16, smallCache bool) {
		if len(data) > 1<<16 {
			data = data[:1<<16]
		}
		script.mu.Lock()
		script.file, script.ops, script.next, script.cr = data, ops, 0, cr
		script.mu.Unlock()
		opt := &HTTPOptions{Client: client, BlockSize: int(blockSize%1024) + 1, InitialSize: int(initialSize % 2048),
			MaxRetries: -1, MaxWholeFile: 1 << 16}
		if smallCache {
			opt.CacheSize = int64(opt.BlockSize)
		}
		ctx, cancel := context.WithTimeout(context.Background(), fuzzInputTimeout)
		defer cancel()
		// End the test process with a panic when a read hangs despite its
		// context, also in a go test run of the committed inputs.
		wd := time.AfterFunc(fuzzWatchdog, func() { panic(fmt.Sprintf("fuzz input exceeded %v", fuzzWatchdog)) })
		defer wd.Stop()
		defer func() {
			// Runs before cancel: an expired deadline is a hang.
			if ctx.Err() != nil {
				t.Fatalf("reads did not finish within %v", fuzzInputTimeout)
			}
		}()
		h, err := NewHTTP(ctx, srv.URL, opt)
		if err != nil {
			return
		}
		defer h.Close()
		offs := []int64{off, off / 2}
		bufs := [][]byte{make([]byte, int(n)%8192), make([]byte, int(n)%8192/2+1)}
		counts := make([]int, len(offs))
		errs := make([]error, len(offs))
		var wg sync.WaitGroup
		for i := range offs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				counts[i], errs[i] = h.ReadAtContext(ctx, bufs[i], offs[i])
			}()
		}
		wg.Wait()
		// The reader keeps the version of its first response and must
		// detect every later change of the ETag.
		want := data
		script.mu.Lock()
		if script.firstChanged {
			want = changedFile(data)
		}
		script.mu.Unlock()
		for i := range offs {
			n, p := counts[i], bufs[i]
			if n < 0 || n > len(p) {
				t.Fatalf("ReadAt(%d bytes, %d) = %d", len(p), offs[i], n)
			}
			if errs[i] == nil && n != len(p) {
				t.Fatalf("ReadAt(%d bytes, %d) = %d without error", len(p), offs[i], n)
			}
			if n == 0 {
				continue
			}
			if offs[i] < 0 || offs[i] > int64(len(data)) || int64(n) > int64(len(data))-offs[i] {
				t.Fatalf("ReadAt(%d bytes, %d) = %d beyond the file of %d bytes", len(p), offs[i], n, len(data))
			}
			if !bytes.Equal(p[:n], want[offs[i]:offs[i]+int64(n)]) {
				t.Fatalf("ReadAt(%d bytes, %d) returned bytes that differ from the file", len(p), offs[i])
			}
		}
	})
}
