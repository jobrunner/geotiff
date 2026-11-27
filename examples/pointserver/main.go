// Command pointserver is an example web service that answers "what is at
// this coordinate?" for a set of GeoTIFF layers and renders them as map
// tiles.
//
// Layers are local files or remote (Cloud Optimized) GeoTIFFs read with HTTP
// range requests. Categorical layers can map pixel values to properties with
// a legend file (see data/README.md); a "color" property per class is used
// to render map tiles.
//
//	pointserver -addr :8080 \
//	    -layer landcover=clc.tif,clc-legend.json \
//	    -layer dem=https://example.com/dem.cog.tif
//
// Endpoints:
//
//	GET  /v1/layers                         layer metadata
//	GET  /v1/query?lon=..&lat=..[&layers=a,b]  values of all (or some) layers
//	POST /v1/query  {"points": [[lon,lat], ...], "layers": [...]}
//	POST /v1/zonal  {"layer": "a", "polygon": [[[lon,lat], ...]], "histogram": true}
//	GET  /v1/tiles/{layer}/{z}/{x}/{y}.png  XYZ map tiles (Web Mercator)
//	GET  /                                  Leaflet map of all layers
//	GET  /healthz
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jobrunner/geotiff"
	"github.com/jobrunner/geotiff/tile"
)

type layerFlags []string

func (l *layerFlags) String() string     { return strings.Join(*l, " ") }
func (l *layerFlags) Set(s string) error { *l = append(*l, s); return nil }

func main() {
	var layers layerFlags
	addr := flag.String("addr", ":8080", "listen address")
	cacheMB := flag.Int64("cache", 512, "decoded block cache size in MiB, shared by all layers")
	flag.Var(&layers, "layer", "layer as `name=path-or-url[,mapping.json]` (repeatable)")
	flag.Parse()
	if len(layers) == 0 {
		fmt.Fprintln(os.Stderr, "at least one -layer is required")
		flag.Usage()
		os.Exit(2)
	}

	if err := run(*addr, *cacheMB, layers); err != nil {
		log.Fatal(err)
	}
}

func run(addr string, cacheMB int64, layers []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv, err := newServer(ctx, layers, geotiff.NewCache(cacheMB<<20))
	if err != nil {
		return err
	}
	defer srv.Close()

	hs := &http.Server{Addr: addr, Handler: srv.routes(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := hs.Shutdown(shutdown); err != nil {
			log.Printf("shutdown: %v", err)
		}
	}()
	log.Printf("serving %d layer(s) on %s", len(srv.layers), addr)
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// layer is one queryable raster.
type layer struct {
	Name        string
	Source      string
	Title       string
	Attribution string
	ds          *geotiff.Dataset
	mapping     map[string]map[string]any // pixel value -> properties
	renderer    *tile.Renderer
	bbox        [4]float64 // WGS 84 west, south, east, north
}

type server struct {
	layers map[string]*layer
	order  []string
}

func newServer(ctx context.Context, specs []string, cache *geotiff.Cache) (*server, error) {
	s := &server{layers: map[string]*layer{}}
	for _, spec := range specs {
		name, rest, ok := strings.Cut(spec, "=")
		if !ok || name == "" {
			return nil, fmt.Errorf("invalid layer %q, want name=path[,mapping.json]", spec)
		}
		src, mappingFile, _ := strings.Cut(rest, ",")
		l := &layer{Name: name, Source: src}
		var err error
		if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
			l.ds, err = geotiff.OpenURL(ctx, src, geotiff.WithCache(cache))
		} else {
			l.ds, err = geotiff.OpenFile(src, geotiff.WithCache(cache))
		}
		if err != nil {
			s.Close()
			return nil, fmt.Errorf("layer %s: %w", name, err)
		}
		if _, err := l.ds.Projection(); err != nil {
			s.Close()
			return nil, fmt.Errorf("layer %s: cannot convert WGS 84 coordinates: %w", name, err)
		}
		if mappingFile != "" {
			if err := l.loadLegend(mappingFile); err != nil {
				s.Close()
				return nil, fmt.Errorf("layer %s: mapping: %w", name, err)
			}
		}
		if err := l.setupTiles(ctx); err != nil {
			s.Close()
			return nil, fmt.Errorf("layer %s: %w", name, err)
		}
		s.layers[name] = l
		s.order = append(s.order, name)
	}
	sort.Strings(s.order)
	return s, nil
}

func (s *server) Close() {
	for _, l := range s.layers {
		_ = l.ds.Close()
	}
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /v1/layers", s.handleLayers)
	mux.HandleFunc("GET /v1/query", s.handleQuery)
	mux.HandleFunc("POST /v1/query", s.handleBatch)
	mux.HandleFunc("POST /v1/zonal", s.handleZonal)
	mux.HandleFunc("GET /v1/tiles/{layer}/{z}/{x}/{y}", s.handleTile)
	mux.Handle("GET /", webHandler())
	return mux
}

// ---- responses ----

type layerInfo struct {
	Name      string     `json:"name"`
	Width     int        `json:"width"`
	Height    int        `json:"height"`
	Bands     int        `json:"bands"`
	DataType  string     `json:"data_type"`
	EPSG      int        `json:"epsg,omitempty"`
	BoundsWGS [4]float64 `json:"bbox_wgs84"`
	NoData    *float64   `json:"nodata,omitempty"`
	Mapped    bool       `json:"categorical"`

	Title       string        `json:"title,omitempty"`
	Attribution string        `json:"attribution,omitempty"`
	Legend      []legendEntry `json:"legend,omitempty"`
	Tiles       string        `json:"tiles"` // XYZ URL template
}

// result is the answer of one layer at one point. Status distinguishes
// "no coverage" (outside) from "covered, but no data" (nodata).
type result struct {
	Layer      string         `json:"layer"`
	Status     string         `json:"status"`
	Pixel      *[2]int        `json:"pixel,omitempty"`
	Values     []*float64     `json:"values,omitempty"` // null for NaN
	Scaled     []*float64     `json:"scaled,omitempty"`
	Properties map[string]any `json:"properties,omitempty"`
	Error      string         `json:"error,omitempty"`
}

func (s *server) handleLayers(w http.ResponseWriter, _ *http.Request) {
	out := []layerInfo{}
	for _, name := range s.order {
		l := s.layers[name]
		info := layerInfo{Name: name, Width: l.ds.Width(), Height: l.ds.Height(), Bands: l.ds.BandCount(),
			DataType: l.ds.DataType().String(), EPSG: l.ds.EPSG(), Mapped: l.mapping != nil}
		if nd, ok := l.ds.NoData(); ok && !math.IsNaN(nd) {
			info.NoData = &nd
		}
		info.BoundsWGS = l.bbox
		info.Title, info.Attribution, info.Legend = l.Title, l.Attribution, l.legend()
		info.Tiles = "/v1/tiles/" + name + "/{z}/{x}/{y}.png"
		out = append(out, info)
	}
	writeJSON(w, http.StatusOK, out)
}

// wgs84Bounds approximates the layer extent in WGS 84 from its edges.
func wgs84Bounds(ds *geotiff.Dataset) [4]float64 {
	b := [4]float64{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
	const steps = 16
	for i := 0; i <= steps; i++ {
		f := float64(i) / steps
		for _, p := range [][2]float64{{f, 0}, {f, 1}, {0, f}, {1, f}} {
			x, y, err := ds.ToMap(p[0]*float64(ds.Width()), p[1]*float64(ds.Height()))
			if err != nil {
				continue
			}
			lon, lat, err := ds.ToLonLat(x, y)
			if err != nil {
				continue
			}
			b[0], b[1] = math.Min(b[0], lon), math.Min(b[1], lat)
			b[2], b[3] = math.Max(b[2], lon), math.Max(b[3], lat)
		}
	}
	return b
}

func (s *server) selected(names []string) ([]*layer, error) {
	if len(names) == 0 {
		names = s.order
	}
	var out []*layer
	for _, n := range names {
		l, ok := s.layers[n]
		if !ok {
			return nil, fmt.Errorf("unknown layer %q", n)
		}
		out = append(out, l)
	}
	return out, nil
}

func (s *server) handleQuery(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	lon, err1 := strconv.ParseFloat(q.Get("lon"), 64)
	lat, err2 := strconv.ParseFloat(q.Get("lat"), 64)
	if err1 != nil || err2 != nil || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "lon and lat must be valid WGS 84 degrees"})
		return
	}
	var names []string
	if v := q.Get("layers"); v != "" {
		names = strings.Split(v, ",")
	}
	layers, err := s.selected(names)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	out := make([]result, len(layers))
	for i, l := range layers {
		out[i] = l.query(ctx, lon, lat)
	}
	writeJSON(w, http.StatusOK, map[string]any{"lon": lon, "lat": lat, "results": out})
}

func (l *layer) query(ctx context.Context, lon, lat float64) result {
	res := result{Layer: l.Name}
	s, err := l.ds.SampleLonLat(ctx, lon, lat)
	if err != nil {
		res.Status, res.Error = "error", err.Error()
		return res
	}
	return l.describe(s)
}

func (l *layer) describe(s geotiff.PixelValue) result {
	res := result{Layer: l.Name, Status: s.Status.String()}
	if s.Status == geotiff.Outside {
		return res
	}
	res.Pixel = &[2]int{s.Col, s.Row}
	if s.Status == geotiff.NoData {
		return res
	}
	res.Values = jsonFloats(s.Values)
	for i, v := range s.Values {
		if b := l.ds.Band(i); b.HasScale {
			if res.Scaled == nil {
				res.Scaled = make([]*float64, len(s.Values))
			}
			res.Scaled[i] = jsonFloat(v*b.Scale + b.Offset)
		}
	}
	if l.mapping != nil {
		key := strconv.FormatFloat(s.Values[0], 'f', -1, 64)
		props, ok := l.mapping[key]
		if !ok {
			// An unmapped value is reported, not hidden: it is a data or
			// packaging problem the client should be able to see.
			res.Status, res.Error = "unmapped", "no mapping for value "+key
			return res
		}
		res.Properties = props
	}
	return res
}

func (s *server) handleBatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Points [][2]float64 `json:"points"`
		Layers []string     `json:"layers"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if len(req.Points) > 10000 {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "at most 10000 points"})
		return
	}
	layers, err := s.selected(req.Layers)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	out := make([][]result, len(req.Points))
	for i := range out {
		out[i] = make([]result, len(layers))
	}
	for li, l := range layers {
		// Project all points, then query them in one batch so that every
		// block is fetched and decoded once.
		pts := make([]geotiff.Point, len(req.Points))
		bad := make([]bool, len(req.Points))
		for i, p := range req.Points {
			x, y, err := l.ds.FromLonLat(p[0], p[1])
			if err != nil {
				bad[i] = true
				x, y = math.Inf(1), math.Inf(1)
			}
			pts[i] = geotiff.Point{X: x, Y: y}
		}
		samples, err := l.ds.SampleBatch(ctx, pts)
		if err != nil {
			for i := range out {
				out[i][li] = result{Layer: l.Name, Status: "error", Error: err.Error()}
			}
			continue
		}
		for i, sm := range samples {
			if bad[i] {
				sm = geotiff.PixelValue{Status: geotiff.Outside}
			}
			out[i][li] = l.describe(sm)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": out})
}

func (s *server) handleZonal(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Layer     string         `json:"layer"`
		Polygon   [][][2]float64 `json:"polygon"` // GeoJSON polygon coordinates (lon, lat)
		Histogram bool           `json:"histogram"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	l, ok := s.layers[req.Layer]
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown layer"})
		return
	}
	// Vertices are projected individually; edges are straight lines in the
	// raster CRS, which is fine for polygons that are small compared to the
	// projection's distortion.
	var poly geotiff.Polygon
	for _, ring := range req.Polygon {
		var pr []geotiff.Point
		for _, p := range ring {
			x, y, err := l.ds.FromLonLat(p[0], p[1])
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			pr = append(pr, geotiff.Point{X: x, Y: y})
		}
		poly = append(poly, pr)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	stats, err := l.ds.PolygonStats(ctx, poly, &geotiff.PolygonOptions{Histogram: req.Histogram || l.mapping != nil, MaxPixels: 20_000_000})
	if errors.Is(err, geotiff.ErrTooManyPixels) {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	type bandOut struct {
		Band      int            `json:"band"`
		Count     int            `json:"count"`
		NoData    int            `json:"nodata"`
		Min       *float64       `json:"min,omitempty"`
		Max       *float64       `json:"max,omitempty"`
		Mean      *float64       `json:"mean,omitempty"`
		Histogram map[string]int `json:"histogram,omitempty"`
		Classes   []any          `json:"classes,omitempty"`
	}
	var out []bandOut
	for _, st := range stats {
		b := bandOut{Band: st.Band + 1, Count: st.Count, NoData: st.NoDataCount}
		if st.Count > 0 {
			b.Min, b.Max, b.Mean = &st.Min, &st.Max, &st.Mean
		}
		if st.Histogram != nil {
			b.Histogram = map[string]int{}
			values := make([]float64, 0, len(st.Histogram))
			for v, n := range st.Histogram {
				b.Histogram[strconv.FormatFloat(v, 'f', -1, 64)] = n
				values = append(values, v)
			}
			sort.Float64s(values)
			for _, v := range values {
				if l.mapping != nil && st.Band == 0 {
					key := strconv.FormatFloat(v, 'f', -1, 64)
					b.Classes = append(b.Classes, map[string]any{"value": v, "pixels": st.Histogram[v], "properties": l.mapping[key]})
				}
			}
		}
		out = append(out, b)
	}
	writeJSON(w, http.StatusOK, map[string]any{"layer": l.Name, "bands": out})
}

func jsonFloat(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

func jsonFloats(vs []float64) []*float64 {
	out := make([]*float64, len(vs))
	for i, v := range vs {
		out[i] = jsonFloat(v)
	}
	return out
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v) // the client may have gone away; nothing to report
}
