package geotiff_test

import (
	"context"
	"fmt"
	"log"

	"github.com/jobrunner/geotiff"
)

func ExampleOpenFile() {
	ds, err := geotiff.OpenFile("testdata/gdal/cog_uint16_deflate.tif")
	if err != nil {
		log.Fatal(err)
	}
	defer ds.Close()
	fmt.Println(ds.Width(), ds.Height(), ds.BandCount(), ds.DataType())
	fmt.Println("EPSG:", ds.EPSG(), "overviews:", len(ds.Overviews()))
	// Output:
	// 256 200 1 Uint16
	// EPSG: 32632 overviews: 2
}

// A point query with WGS 84 coordinates, as a REST handler would run it.
func ExampleDataset_SampleLonLat() {
	ds, err := geotiff.OpenFile("testdata/gdal/userdefined_tmerc.tif")
	if err != nil {
		log.Fatal(err)
	}
	defer ds.Close()
	s, err := ds.SampleLonLat(context.Background(), 9.9111873, 48.7507951)
	if err != nil {
		log.Print(err)
		return
	}
	fmt.Println(s.Status, s.Col, s.Row, len(s.Values))

	s, _ = ds.SampleLonLat(context.Background(), 13.4, 52.5) // Berlin: not covered
	fmt.Println(s.Status)
	// Output:
	// valid 7 5 1
	// outside
}

// Pixels hidden by the internal mask are reported as NoData, distinct from
// locations outside the raster.
func ExampleDataset_SamplePixel() {
	ds, err := geotiff.OpenFile("testdata/gdal/mask_internal.tif")
	if err != nil {
		log.Fatal(err)
	}
	defer ds.Close()
	for _, col := range []int{5, 50, 500} {
		s, err := ds.SamplePixel(context.Background(), col, 5)
		if err != nil {
			log.Print(err)
			return
		}
		fmt.Println(col, s.Status)
	}
	// Output:
	// 5 nodata
	// 50 valid
	// 500 outside
}

// Reading a downsampled overview of the whole raster.
func ExampleDataset_ReadWindow() {
	ds, err := geotiff.OpenFile("testdata/gdal/cog_uint16_lzw.tif")
	if err != nil {
		log.Fatal(err)
	}
	defer ds.Close()
	r, err := ds.ReadWindow(context.Background(),
		geotiff.Window{Width: ds.Width(), Height: ds.Height()},
		geotiff.OutputSize(64, 50))
	if err != nil {
		log.Print(err)
		return
	}
	fmt.Println(r.Width, r.Height, r.GeoTransform[1])
	// Output:
	// 64 50 28.59375
}

// Zonal statistics of a polygon given in the raster's CRS.
func ExampleDataset_PolygonStats() {
	ds, err := geotiff.OpenFile("testdata/gdal/byte_none_p1_tiled.tif")
	if err != nil {
		log.Fatal(err)
	}
	defer ds.Close()
	poly := geotiff.Polygon{{
		{X: 500000, Y: 5400000}, {X: 500300, Y: 5400000},
		{X: 500300, Y: 5399700}, {X: 500000, Y: 5399700},
	}}
	st, err := ds.PolygonStats(context.Background(), poly, nil)
	if err != nil {
		log.Print(err)
		return
	}
	fmt.Println(st[0].Count, "pixels")
	// Output:
	// 100 pixels
}

// Opening a remote Cloud Optimized GeoTIFF with a shared block cache.
func ExampleOpenURL() {
	cache := geotiff.NewCache(512 << 20) // share one cache between all datasets
	ds, err := geotiff.OpenURL(context.Background(), "https://example.com/dem.cog.tif",
		geotiff.WithCache(cache))
	if err != nil {
		log.Print(err)
		return
	}
	defer ds.Close()
	s, err := ds.SampleLonLat(context.Background(), 11.57, 48.14)
	if err == nil && s.Status == geotiff.Valid {
		fmt.Println("elevation:", s.Values[0])
	}
}
