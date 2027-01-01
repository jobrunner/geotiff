//go:build !race

// The race detector adds allocations, so the budgets apply only without it.

package geotiff

import (
	"bytes"
	"runtime"
	"runtime/debug"
	"testing"
	"time"
)

// checkAllocs fails when f allocates more than budget times per call on
// average over 100 calls. testing.AllocsPerRun runs f once before measuring
// and sets GOMAXPROCS to 1 while it measures, so that the counts do not
// depend on the iteration count or on parallel scheduling.
//
// A budget pins the measured value. When a change lowers the count, lower
// the budget to the new value; a rise needs a reason.
func checkAllocs(t *testing.T, budget float64, f func()) {
	t.Helper()
	checkAllocsRuns(t, 100, budget, f)
}

// checkAllocsRuns is checkAllocs over the given number of calls, for slow
// workloads whose count does not vary.
//
// The garbage collector is stopped while f is measured. A collection empties
// sync.Pool (for example the zlib readers of package codec), and refilling
// the pool adds allocations whose number depends on when the collector
// runs: with GOGC=20 the uncached ReadWindow reported 189 instead of 188,
// and a CI runner did the same on 2026-12-05. Without collections the count
// is what a call allocates itself; an object that is no longer returned to
// its pool still shows up as an allocation per call.
func checkAllocsRuns(t *testing.T, runs int, budget float64, f func()) {
	t.Helper()
	runtime.GC()
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	if got := testing.AllocsPerRun(runs, f); got > budget {
		t.Errorf("%v allocations per call, budget %v: find the new allocation or, if it is intended, raise the budget to %v", got, budget, got)
	}
}

// TestAllocsSampleCached pins the cached point queries of
// BenchmarkSampleCached: SampleInto into a caller's slice allocates nothing,
// Sample and SamplePixel allocate once per call.
func TestAllocsSampleCached(t *testing.T) {
	ds := openTest(t, "cog_uint16_deflate.tif")
	p := benchPoints(t, ds, 1)[0]
	vals := make([]float64, 1)
	if _, err := ds.SampleInto(bg, p.X, p.Y, vals); err != nil {
		t.Fatal(err)
	}
	t.Run("SampleInto", func(t *testing.T) {
		checkAllocs(t, 0, func() { _, _ = ds.SampleInto(bg, p.X, p.Y, vals) }) // measured 0
	})
	t.Run("Sample", func(t *testing.T) {
		checkAllocs(t, 1, func() { _, _ = ds.Sample(bg, p.X, p.Y) }) // measured 1
	})
	t.Run("SamplePixel", func(t *testing.T) {
		checkAllocs(t, 1, func() { _, _ = ds.SamplePixel(bg, 3, 5) }) // measured 1
	})
}

// TestAllocsSampleUncachedLERCMask pins the workload of
// BenchmarkSampleUncachedLERCMask: every query decodes a Float32 LERC block
// with a validity mask. The count is the same for every pixel of the file.
func TestAllocsSampleUncachedLERCMask(t *testing.T) {
	ds := openUncached(t, "lerc/testdata/gdal/lerc_float32_with_mask.tif")
	checkAllocs(t, 21, func() { _, _ = ds.SamplePixel(bg, 0, 0) }) // measured 21
}

// TestAllocsReadWindowCached pins the workload of BenchmarkReadWindowCached:
// the full image of 16 cached DEFLATE blocks.
func TestAllocsReadWindowCached(t *testing.T) {
	ds := openTest(t, "cog_uint16_deflate.tif")
	win := Window{Width: ds.Width(), Height: ds.Height()}
	checkAllocs(t, 60, func() { _, _ = ds.ReadWindow(bg, win) }) // measured 60
}

// TestAllocsReadWindowUncached pins the workload of
// BenchmarkReadWindowUncached, which the benchmark gate excludes because
// parallel prefetch makes its allocs/op vary (267 to 288 locally, 207 to 215
// on the CI runner).
//
// The test loads one block at a time. GOMAXPROCS 1 alone does not serialise
// the block reads: the scheduler preempts a goroutine that has run for 10 ms,
// also in the middle of a DEFLATE decode, and the next block then takes a
// second zlib reader from the pool. The new reader and the Huffman link
// tables it grows for the blocks it has not decoded yet cost 20 to 120
// allocations, spread over the following calls in the random order in which
// prefetch ranges over the blocks. Such a preemption turned 188 into 189 in
// about 1 of 100 runs of a fresh test binary, more often on a loaded CI
// runner. With one block at a time, the single reader's tables are complete
// after the warm-up call; the same 200 fresh runs measured 18804 to 18833
// allocations per 100 calls, where 18900 would fail. The goroutine, channel
// and WaitGroup of the parallel path are still measured.
func TestAllocsReadWindowUncached(t *testing.T) {
	defer func(f func() int) { prefetchWorkers = f }(prefetchWorkers)
	prefetchWorkers = func() int { return 1 }
	ds := openTest(t, "cog_uint16_deflate.tif", WithCache(NewCache(0)))
	win := Window{Width: ds.Width(), Height: ds.Height()}
	checkAllocs(t, 188, func() { _, _ = ds.ReadWindow(bg, win) }) // measured 188
}

// TestAllocsReadWindowLatency pins the workload of
// BenchmarkReadWindowLatency: 16 block rows read in parallel from a source
// with 1 ms latency per block read. The benchmark reports 189 or 190
// allocs/op at low iteration counts, depending on scheduling. Under
// AllocsPerRun the count was 189 in each of 5 x 50 runs with Go 1.26.0,
// 1.26.11 and 1.27.4, in 20 repetitions each. Single calls occasionally
// allocate a few more (190 to 193, about once in 40 calls), which averages
// out over enough calls: over 5 calls the test failed in about 1 of 50
// repetitions, over 20 calls it passed 200 of 200 with Go 1.26.0 and 1.27.4
// and 100 of 100 under parallel load. Each call waits for the simulated
// latency, so the test measures 20 calls instead of 100.
func TestAllocsReadWindowLatency(t *testing.T) {
	data, end := tallTiled(t, 64, 16)
	g := &gatedReader{r: bytes.NewReader(data), lo: 8, hi: end, delay: time.Millisecond}
	ds, err := Open(bg, g, int64(len(data)), WithCache(NewCache(0)))
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	win := Window{Width: 64, Height: 64 * 16}
	checkAllocsRuns(t, 20, 189, func() { _, _ = ds.ReadWindow(bg, win) }) // measured 189
}
