package geotiff

import (
	"path/filepath"
	"testing"
)

// TestLERCFiles reads the LERC TIFFs of GDAL's autotest suite (copied to
// lerc/testdata/gdal) through the full Dataset API and compares the
// checksums GDAL's own tests expect.
func TestLERCFiles(t *testing.T) {
	byteW := []int{4672}
	rgb := []int{21212, 21053, 21349}
	want := map[string][]int{
		"byte_lerc.tif": byteW, "gtiff_byte_LERC.tif": byteW, "byte_LERC_tiled.tif": byteW,
		"byte_LERC_DEFLATE.tif": byteW, "byte_LERC_DEFLATE_tiled.tif": byteW,
		"lerc_int8.tif": {4776}, "lerc_uint16.tif": byteW, "lerc_int16.tif": byteW,
		"lerc_uint32.tif": byteW, "lerc_int32.tif": byteW,
		"lerc_float32_with_mask.tif": {2755}, "lerc_float64_with_mask.tif": {2755},
		"rgbsmall_LERC.tif": rgb, "rgbsmall_LERC_tiled.tif": rgb, "rgbsmall_LERC_separate.tif": rgb,
		"rgbsmall_LERC_tiled_separate.tif": rgb, "rgbsmall_LERC_DEFLATE.tif": rgb,
		"rgbsmall_LERC_DEFLATE_tiled.tif": rgb, "rgbsmall_LERC_DEFLATE_separate.tif": rgb,
		"rgbsmall_LERC_DEFLATE_tiled_separate.tif": rgb,
	}
	for name, sums := range want {
		t.Run(name, func(t *testing.T) {
			ds, err := OpenFile(filepath.Join("lerc/testdata/gdal", name))
			if err != nil {
				t.Fatal(err)
			}
			defer ds.Close()
			r := readAll(t, ds)
			for b, w := range sums {
				if got := gdalChecksum(r.Float64s(b), r.DataType.IsFloat()); got != w {
					t.Errorf("band %d checksum %d, want %d", b+1, got, w)
				}
			}
		})
	}
}
