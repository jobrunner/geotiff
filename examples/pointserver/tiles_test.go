package main

import (
	"bytes"
	"context"
	"image/png"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jobrunner/geotiff"
)

func tileOf(z int, lon, lat float64) (int, int) {
	n := float64(int(1) << z)
	r := lat * math.Pi / 180
	return int((lon + 180) / 360 * n), int((1 - math.Log(math.Tan(r)+1/math.Cos(r))/math.Pi) / 2 * n)
}

func getBody(t *testing.T, url string) (*http.Response, []byte) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, b
}

func TestTiles(t *testing.T) {
	hs := newTestServer(t)
	x, y := tileOf(14, 9.91118727745902, 48.7507951008162)
	resp, body := getBody(t, hs.URL+"/v1/tiles/classes/14/"+strconv.Itoa(x)+"/"+strconv.Itoa(y)+".png")
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("tile: %d %s", resp.StatusCode, body)
	}
	img, err := png.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	opaque := 0
	for py := 0; py < 256; py++ {
		for px := 0; px < 256; px++ {
			if _, _, _, a := img.At(px, py).RGBA(); a != 0 {
				opaque++
			}
		}
	}
	if img.Bounds().Dx() != 256 || opaque == 0 {
		t.Fatalf("tile has %d opaque pixels", opaque)
	}

	// Outside the layer: a fully transparent tile.
	resp, body = getBody(t, hs.URL+"/v1/tiles/classes/14/0/0.png")
	if resp.StatusCode != 200 {
		t.Fatalf("empty tile: status %d", resp.StatusCode)
	}
	empty, err := png.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for py := 0; py < 256; py++ {
		for px := 0; px < 256; px++ {
			if _, _, _, a := empty.At(px, py).RGBA(); a != 0 {
				t.Fatalf("empty tile has an opaque pixel at %d,%d", px, py)
			}
		}
	}
	for _, bad := range []string{"/v1/tiles/classes/2/9/0.png", "/v1/tiles/classes/x/0/0.png", "/v1/tiles/classes/-1/0/0.png"} {
		if resp, _ := getBody(t, hs.URL+bad); resp.StatusCode != 400 {
			t.Errorf("%s: %d, want 400", bad, resp.StatusCode)
		}
	}
	if resp, _ := getBody(t, hs.URL+"/v1/tiles/nope/1/0/0.png"); resp.StatusCode != 404 {
		t.Errorf("unknown layer: %d", resp.StatusCode)
	}
}

func TestWebPage(t *testing.T) {
	hs := newTestServer(t)
	resp, body := getBody(t, hs.URL+"/")
	if resp.StatusCode != 200 || !strings.Contains(string(body), "tile.openstreetmap.org") {
		t.Fatalf("index page: %d", resp.StatusCode)
	}
	var ls []layerInfo
	get(t, hs.URL+"/v1/layers", &ls)
	if ls[0].Tiles != "/v1/tiles/classes/{z}/{x}/{y}.png" || len(ls[0].Legend) != 3 || ls[0].Legend[0].Color == "" {
		t.Fatalf("layer info: %+v", ls[0])
	}
}

// TestTreeSpecies runs against the Thünen tree species map when it has been
// fetched with "make data".
func TestTreeSpecies(t *testing.T) {
	const cog = "data/dominantTreeSpeciesGER2022_CC_COG.tif"
	if _, err := os.Stat(cog); err != nil {
		t.Skip("tree species map not present; run make data")
	}
	srv, err := newServer(context.Background(), []string{"trees=" + cog + ",data/dominant-tree-species-2022.legend.json"},
		geotiff.NewCache(64<<20))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	l := srv.layers["trees"]
	if !l.ds.BigTIFF() || l.ds.EPSG() != 3035 || len(l.legend()) != 11 {
		t.Fatalf("unexpected dataset: bigtiff %v epsg %d legend %d", l.ds.BigTIFF(), l.ds.EPSG(), len(l.legend()))
	}
	// Overview tile of Germany and a detail tile in the Harz.
	for _, c := range [][3]int{{6, 33, 21}, {12, 2168, 1356}} {
		img, empty, err := l.renderer.Render(context.Background(), c[0], c[1], c[2])
		if err != nil || empty || img == nil {
			t.Fatalf("tile %v: empty %v err %v", c, empty, err)
		}
	}
	// North Sea: covered by the raster's extent, but nodata.
	if r := l.query(context.Background(), 7.0, 54.5); r.Status != "nodata" && r.Status != "outside" {
		t.Errorf("North Sea: %+v", r)
	}
}
