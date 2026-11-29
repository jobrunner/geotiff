package geotiff

import (
	"bytes"
	"errors"
	"sync/atomic"
	"testing"
)

// atomicReader counts ReadAt calls; unlike countingReader it is safe for
// the parallel block loads of SampleBatch.
type atomicReader struct {
	r     *bytes.Reader
	calls atomic.Int64
}

func (a *atomicReader) ReadAt(p []byte, off int64) (int, error) {
	a.calls.Add(1)
	return a.r.ReadAt(p, off)
}

// openGridCounting opens a 1:1 georeferenced tiled raster (map x is the
// column, map y the row) behind a counting reader with the cache disabled.
func openGridCounting(t *testing.T, s tiledSpec, opts ...Option) (*Dataset, *atomicReader) {
	t.Helper()
	data := buildTiled(t, s)
	cr := &atomicReader{r: bytes.NewReader(data)}
	opts = append([]Option{WithCache(NewCache(0))}, opts...)
	ds, err := Open(bg, cr, int64(len(data)), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	ds.geo = georef{gt: GeoTransform{0, 1, 0, 0, 0, 1}, ok: true}
	ds.inv, _ = ds.geo.gt.Invert()
	return ds, cr
}

// TestSampleBatchNoCache evaluates three points of one block with the cache
// disabled: the block is read once, not once per point.
func TestSampleBatchNoCache(t *testing.T) {
	ds, cr := openGridCounting(t, tiledSpec{w: 16, h: 16, tw: 16, th: 16, spp: 1, planar: 1, pix: tiledPix})
	before := cr.calls.Load()
	got, err := ds.SampleBatch(bg, []Point{{1.5, 1.5}, {7.5, 3.5}, {14.5, 12.5}})
	if err != nil {
		t.Fatal(err)
	}
	if n := int(cr.calls.Load() - before); n != 1 {
		t.Errorf("%d ReadAt calls for 3 points in one block, want 1", n)
	}
	for i, c := range [][2]int{{1, 1}, {7, 3}, {14, 12}} {
		if want := float64(tiledPix(c[0], c[1], 0)); got[i].Status != Valid || got[i].Values[0] != want {
			t.Errorf("point %d = %+v, want value %v", i, got[i], want)
		}
	}
}

// TestSampleBatchBudget spreads points over more blocks than the operation
// budget holds. The batch is processed in chunks: every block is read once,
// no more than the budget is held at a time, and results keep input order.
func TestSampleBatchBudget(t *testing.T) {
	const tiles = 8
	spec := tiledSpec{w: 16 * tiles, h: 16, tw: 16, th: 16, spp: 1, planar: 1, pix: tiledPix}
	probe, _ := openGridCounting(t, spec)
	cost, _ := blockCost(probe.Image(), 1)
	ds, cr := openGridCounting(t, spec, WithMaxOperationBytes(int64(3*cost)))
	var pts []Point
	var cols []int
	for _, tile := range []int{5, 0, 7, 2, 6, 1, 4, 3, 5, 0} {
		c := tile*16 + tile
		cols = append(cols, c)
		pts = append(pts, Point{float64(c) + 0.5, 4.5})
	}
	pts = append(pts, Point{-5, 4.5})
	before := cr.calls.Load()
	got, err := ds.SampleBatch(bg, pts)
	if err != nil {
		t.Fatal(err)
	}
	if n := int(cr.calls.Load() - before); n != tiles {
		t.Errorf("%d ReadAt calls for %d distinct blocks, want one each", n, tiles)
	}
	if p := ds.pinnedPeak.Load(); p < 1 || p > 3 {
		t.Errorf("peak of %d pinned blocks, want 1 to 3", p)
	}
	for i, c := range cols {
		if want := float64(tiledPix(c, 4, 0)); got[i].Status != Valid || got[i].Values[0] != want {
			t.Errorf("point %d = %+v, want value %v", i, got[i], want)
		}
	}
	if last := got[len(cols)]; last.Status != Outside {
		t.Errorf("outside point = %+v", last)
	}
}

// TestSampleBatchBudgetOnePoint fails with ErrTooLarge, and without partial
// results, when the blocks of one single point (one per plane) exceed the
// budget.
func TestSampleBatchBudgetOnePoint(t *testing.T) {
	spec := tiledSpec{w: 32, h: 16, tw: 16, th: 16, spp: 4, planar: 2, pix: tiledPix}
	probe, _ := openGridCounting(t, spec)
	cost, _ := blockCost(probe.Image(), 1)
	ds, _ := openGridCounting(t, spec, WithMaxOperationBytes(int64(3*cost)))
	got, err := ds.SampleBatch(bg, []Point{{1.5, 1.5}, {20.5, 1.5}})
	if !errors.Is(err, ErrTooLarge) || got != nil {
		t.Errorf("got %v, %v; want nil and ErrTooLarge", got, err)
	}
}
