// Command geotiffinfo prints the structure and georeferencing of a GeoTIFF,
// similar to gdalinfo, and optionally queries locations.
//
//	geotiffinfo [-tags] [-geokeys] [-lonlat lon,lat]... [-xy x,y]... file-or-url
//
// Remote files (http:// or https://) are read with range requests; the
// number of requests is reported at the end.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jobrunner/geotiff"
	"github.com/jobrunner/geotiff/source"
)

type points [][2]float64

func (p *points) String() string { return fmt.Sprint(*p) }

func (p *points) Set(s string) error {
	a, b, ok := strings.Cut(s, ",")
	if !ok {
		return fmt.Errorf("want x,y")
	}
	x, err1 := strconv.ParseFloat(strings.TrimSpace(a), 64)
	y, err2 := strconv.ParseFloat(strings.TrimSpace(b), 64)
	if err1 != nil || err2 != nil {
		return fmt.Errorf("invalid coordinate %q", s)
	}
	*p = append(*p, [2]float64{x, y})
	return nil
}

func main() {
	var lonlat, xy points
	tags := flag.Bool("tags", false, "list the TIFF tags of every image")
	keys := flag.Bool("geokeys", false, "list the GeoKeys")
	flag.Var(&lonlat, "lonlat", "query a WGS 84 `lon,lat` (repeatable)")
	flag.Var(&xy, "xy", "query a coordinate `x,y` in the raster CRS (repeatable)")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: geotiffinfo [flags] file-or-url")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(flag.Arg(0), *tags, *keys, lonlat, xy); err != nil {
		fmt.Fprintln(os.Stderr, "geotiffinfo:", err)
		os.Exit(1)
	}
}

func run(name string, tags, keys bool, lonlat, xy points) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var (
		ds  *geotiff.Dataset
		src *source.HTTP
		err error
	)
	if strings.HasPrefix(name, "http://") || strings.HasPrefix(name, "https://") {
		if src, err = source.NewHTTP(ctx, name, nil); err != nil {
			return err
		}
		ds, err = geotiff.Open(ctx, src, src.Size())
	} else {
		ds, err = geotiff.OpenFile(name)
	}
	if err != nil {
		return err
	}
	defer func() { _ = ds.Close() }()

	img := ds.Image()
	format := "TIFF"
	if ds.BigTIFF() {
		format = "BigTIFF"
	}
	fmt.Printf("File: %s (%s)\n", name, format)
	fmt.Printf("Size: %d x %d, %d band(s) of %v\n", ds.Width(), ds.Height(), ds.BandCount(), ds.DataType())
	bw, bh := img.BlockSize()
	layout := "strips"
	if img.Tiled() {
		layout = "tiles"
	}
	interleave := "pixel"
	if img.PlanarConfiguration() == 2 {
		interleave = "band"
	}
	fmt.Printf("Layout: %d x %d %s, %s interleaved, %s compression, predictor %d\n",
		bw, bh, layout, interleave, geotiff.CompressionName(img.Compression()), img.Predictor())
	if code := ds.EPSG(); code != 0 {
		fmt.Printf("CRS: EPSG:%d\n", code)
	}
	if p, err := ds.Projection(); err == nil {
		fmt.Printf("Projection: %s\n", p)
	} else {
		fmt.Printf("Projection: %v\n", err)
	}
	if gt, ok := ds.GeoTransform(); ok {
		fmt.Printf("GeoTransform: %v\n", [6]float64(gt))
		if ds.PixelIsPoint() {
			fmt.Println("Raster type: PixelIsPoint (transform shifted to pixel corners)")
		}
		b, _ := ds.Bounds()
		fmt.Printf("Bounds: x %.6f .. %.6f, y %.6f .. %.6f\n", b.MinX, b.MaxX, b.MinY, b.MaxY)
	} else if g := ds.GCPs(); len(g) > 0 {
		fmt.Printf("GCPs: %d\n", len(g))
	}
	if nd, ok := ds.NoData(); ok {
		fmt.Printf("NoData: %v\n", nd)
	}
	for i := 0; i < ds.BandCount(); i++ {
		b := ds.Band(i)
		if b.HasScale || b.Description != "" || b.Unit != "" {
			fmt.Printf("Band %d: scale %v offset %v unit %q description %q\n", i+1, b.Scale, b.Offset, b.Unit, b.Description)
		}
	}
	for i, ov := range ds.Overviews() {
		fmt.Printf("Overview %d: %d x %d\n", i+1, ov.Width(), ov.Height())
	}
	if m := ds.Mask(); m != nil {
		fmt.Printf("Internal mask: %d x %d\n", m.Width(), m.Height())
	}
	if keys && ds.GeoKeys() != nil {
		fmt.Println("GeoKeys:")
		for _, k := range ds.GeoKeys().Keys() {
			fmt.Printf("  %v\n", k)
		}
	}
	if tags {
		for _, im := range ds.Images() {
			fmt.Printf("IFD %d:\n", im.Index())
			for _, t := range im.Tags() {
				fmt.Printf("  %v\n", t)
			}
		}
	}
	for _, p := range xy {
		s, err := ds.Sample(ctx, p[0], p[1])
		if err != nil {
			return err
		}
		fmt.Printf("x=%v y=%v -> pixel (%d,%d) %v %v\n", p[0], p[1], s.Col, s.Row, s.Status, s.Values)
	}
	for _, p := range lonlat {
		s, err := ds.SampleLonLat(ctx, p[0], p[1])
		if err != nil {
			return err
		}
		fmt.Printf("lon=%v lat=%v -> pixel (%d,%d) %v %v\n", p[0], p[1], s.Col, s.Row, s.Status, s.Values)
	}
	if src != nil {
		st := src.Stats()
		fmt.Printf("HTTP: %d requests, %d bytes fetched\n", st.Requests, st.BytesFetched)
	}
	return nil
}
