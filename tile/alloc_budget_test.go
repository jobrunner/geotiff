//go:build !race

// The race detector adds allocations, so the budget applies only without it.

package tile

import (
	"testing"

	"github.com/jobrunner/geotiff"
)

// TestAllocsRender pins the workload of BenchmarkRender. testing.AllocsPerRun
// runs Render once before measuring, so that the count does not depend on the
// iteration count. When a change lowers the count, lower the budget to the
// new value; a rise needs a reason.
func TestAllocsRender(t *testing.T) {
	ds, err := geotiff.OpenFile("../testdata/gdal/laea_europe.tif")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	cx, cy, _ := ds.ToMap(30, 23)
	lon, lat, _ := ds.ToLonLat(cx, cy)
	x, y := tileAt(13, lon, lat)
	r := &Renderer{DS: ds, Colors: greyLevels{}}
	const budget = 22 // measured 22
	got := testing.AllocsPerRun(100, func() { _, _, _ = r.Render(bg, 13, x, y) })
	if got > budget {
		t.Errorf("%v allocations per Render, budget %v: find the new allocation or, if it is intended, raise the budget to %v", got, budget, got)
	}
}
