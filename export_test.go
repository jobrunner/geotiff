package geotiff

import "context"

// Test-only access for the external test package (consistency_test.go).

// SampleLevelPixel classifies pixel (col, row) of overview level (0 = full
// resolution) with the rule SamplePixel applies to the full resolution
// image.
func (ds *Dataset) SampleLevelPixel(ctx context.Context, level, col, row int) (PixelValue, error) {
	img := ds.main
	if level > 0 {
		img = ds.overviews[level-1]
	}
	s := PixelValue{Col: col, Row: row, Values: make([]float64, img.spp)}
	st, err := ds.pixelInto(ctx, img, col, row, s.Values)
	s.Status = st
	return s, err
}

// PointBlockCost returns the memory SampleBatch holds for the blocks of one
// point: one block per plane of the full resolution image and one block of
// the internal mask.
func (ds *Dataset) PointBlockCost() uint64 {
	planes := 1
	if ds.main.planar == 2 {
		planes = ds.main.spp
	}
	c, _ := blockCost(ds.main, planes)
	if ds.mask != nil {
		mc, _ := blockCost(ds.mask, 1)
		c += mc
	}
	return c
}

// PinnedPeak returns the largest number of blocks one read held at once.
func (ds *Dataset) PinnedPeak() int64 { return ds.pinnedPeak.Load() }
