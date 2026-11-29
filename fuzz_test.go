package geotiff

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"
)

// FuzzOpen feeds arbitrary bytes through Open, metadata accessors, a point
// query and a window read. Nothing may panic or hang.
func FuzzOpen(f *testing.F) {
	for _, name := range []string{"int16_lzw_p2_tiled.tif", "rgb_byte_pixel_zstd_p1.tif", "float32_deflate_p3_strip.tif",
		"byte_nbits3.tif", "bigtiff_int16_lzw.tif", "mask_internal.tif", "userdefined_tmerc.tif", "rgb_jpeg_ycbcr.tif",
		"uint16_nbits12_bigendian.tif", "byte_packbits_p1_strip.tif", "int32_lzma_p2_tiled.tif"} {
		b, err := os.ReadFile("testdata/gdal/" + name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	// Synthetic file with SubIFDs: an overview and its mask.
	m := mainByte(8, 8, 10)
	m.subIFDs = []testIFD{ovrByte(4, 4, 20), maskIFD(4, 4, 1, 8, true)}
	f.Add(buildTIFF(f, m, ovrByte(4, 4, 30)))
	f.Fuzz(func(t *testing.T, data []byte) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		ds, err := Open(ctx, bytes.NewReader(data), int64(len(data)), WithCache(NewCache(1<<20)), WithMaxBlockBytes(4<<20))
		if err != nil {
			return
		}
		defer ds.Close()
		ds.Bounds()
		ds.EPSG()
		ds.Projection()
		ds.SamplePixel(ctx, ds.Width()/2, ds.Height()/2)
		if int64(ds.Width())*int64(ds.Height()) <= 1<<16 {
			ds.ReadWindow(ctx, Window{Width: ds.Width(), Height: ds.Height()})
		}
		for _, img := range ds.Images() {
			for _, tag := range img.Tags() {
				_ = tag.String()
			}
		}
	})
}
