package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	geotiff "github.com/jobrunner/gogeotiff"
)

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv, err := newServer(context.Background(), []string{
		"classes=../../testdata/gdal/userdefined_tmerc.tif,testdata/legend.json",
		"elevation=../../testdata/gdal/cog_uint16_deflate.tif",
		"masked=../../testdata/gdal/mask_internal.tif",
	}, geotiff.NewCache(32<<20))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	hs := httptest.NewServer(srv.routes())
	t.Cleanup(hs.Close)
	return hs
}

func get(t *testing.T, url string, v any) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode
}

type queryResponse struct {
	Results []result `json:"results"`
}

func TestQuery(t *testing.T) {
	hs := newTestServer(t)
	// Centre of pixel (7, 5) of the classes layer (see testdata/gen.py).
	var qr queryResponse
	if code := get(t, hs.URL+"/v1/query?lon=9.91118727745902&lat=48.7507951008162", &qr); code != 200 {
		t.Fatalf("status %d", code)
	}
	byName := map[string]result{}
	for _, r := range qr.Results {
		byName[r.Layer] = r
	}
	c := byName["classes"]
	if c.Status != "valid" || c.Pixel == nil || *c.Pixel != [2]int{7, 5} || c.Properties["class"] == nil {
		t.Errorf("classes: %+v", c)
	}
	// The other layers are in UTM 32N near 9°E: this point is not covered.
	if byName["elevation"].Status != "outside" {
		t.Errorf("elevation: %+v", byName["elevation"])
	}

	// Masked layer: pixel (5, 5) is masked out, (50, 5) holds data.
	ds, _ := geotiff.OpenFile("../../testdata/gdal/mask_internal.tif")
	defer ds.Close()
	for _, c := range []struct {
		col  float64
		want string
	}{{5, "nodata"}, {50, "valid"}} {
		x, y, _ := ds.ToMap(c.col+0.5, 5.5)
		lon, lat, _ := ds.ToLonLat(x, y)
		var qr queryResponse
		get(t, hs.URL+"/v1/query?layers=masked&lon="+ftoa(lon)+"&lat="+ftoa(lat), &qr)
		if qr.Results[0].Status != c.want {
			t.Errorf("masked pixel %v: %s, want %s", c.col, qr.Results[0].Status, c.want)
		}
	}

	var e map[string]string
	if code := get(t, hs.URL+"/v1/query?lon=200&lat=0", &e); code != 400 {
		t.Errorf("invalid lon accepted: %d", code)
	}
	if code := get(t, hs.URL+"/v1/query?lon=1&lat=1&layers=nope", &e); code != 400 {
		t.Errorf("unknown layer accepted: %d", code)
	}
}

func TestBatchAndZonal(t *testing.T) {
	hs := newTestServer(t)
	body, _ := json.Marshal(map[string]any{
		"points": [][2]float64{{9.91118727745902, 48.7507951008162}, {0, 0}},
		"layers": []string{"classes"},
	})
	resp, err := http.Post(hs.URL+"/v1/query", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var br struct{ Results [][]result }
	json.NewDecoder(resp.Body).Decode(&br)
	resp.Body.Close()
	if len(br.Results) != 2 || br.Results[0][0].Status != "valid" || br.Results[1][0].Status != "outside" {
		t.Fatalf("batch: %+v", br)
	}

	// A small polygon around the probe point.
	lon, lat := 9.91118727745902, 48.7507951008162
	d := 0.0006
	body, _ = json.Marshal(map[string]any{
		"layer":   "classes",
		"polygon": [][][2]float64{{{lon - d, lat - d}, {lon + d, lat - d}, {lon + d, lat + d}, {lon - d, lat + d}, {lon - d, lat - d}}},
	})
	resp, err = http.Post(hs.URL+"/v1/zonal", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var zr struct {
		Bands []struct {
			Count   int
			Classes []map[string]any
		}
	}
	json.NewDecoder(resp.Body).Decode(&zr)
	resp.Body.Close()
	if len(zr.Bands) != 1 || zr.Bands[0].Count < 4 || len(zr.Bands[0].Classes) == 0 {
		t.Fatalf("zonal: %+v", zr)
	}
}

func TestLayers(t *testing.T) {
	hs := newTestServer(t)
	var ls []layerInfo
	get(t, hs.URL+"/v1/layers", &ls)
	if len(ls) != 3 || ls[0].Name != "classes" || !ls[0].Mapped || ls[1].EPSG != 32632 {
		t.Fatalf("layers: %+v", ls)
	}
}

func ftoa(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
