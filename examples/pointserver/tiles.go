package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jobrunner/geotiff"
	"github.com/jobrunner/geotiff/tile"
)

//go:embed web
var webFS embed.FS

func webHandler() http.Handler {
	sub, _ := fs.Sub(webFS, "web")
	return http.FileServerFS(sub)
}

// legendFile is the structured legend format; a plain value -> properties
// object is accepted as well.
type legendFile struct {
	Name        string                    `json:"name"`
	Attribution string                    `json:"attribution"`
	Classes     map[string]map[string]any `json:"classes"`
}

func (l *layer) loadLegend(path string) error {
	b, err := os.ReadFile(path) //nolint:gosec // G304: the legend path comes from the operator's command line
	if err != nil {
		return err
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(b, &probe); err != nil {
		return err
	}
	if _, structured := probe["classes"]; structured {
		var lf legendFile
		if err := json.Unmarshal(b, &lf); err != nil {
			return err
		}
		l.Title, l.Attribution, l.mapping = lf.Name, lf.Attribution, lf.Classes
		return nil
	}
	return json.Unmarshal(b, &l.mapping)
}

type legendEntry struct {
	Value float64 `json:"value"`
	Label string  `json:"label"`
	Color string  `json:"color"`
}

// legend lists the classes that have a colour, ordered by value.
func (l *layer) legend() []legendEntry {
	var out []legendEntry
	for k, props := range l.mapping {
		v, err := strconv.ParseFloat(k, 64)
		c, _ := props["color"].(string)
		if err != nil || c == "" {
			continue
		}
		label, _ := props["label"].(string)
		if label == "" {
			label, _ = props["name"].(string)
		}
		if label == "" {
			label = k
		}
		out = append(out, legendEntry{Value: v, Label: label, Color: c})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Value < out[j].Value })
	return out
}

// setupTiles chooses how the layer is coloured: legend colours, the TIFF
// palette, RGB(A) bands, or a colour ramp over the value range.
func (l *layer) setupTiles(ctx context.Context) error {
	l.bbox = wgs84Bounds(l.ds)
	var colors tile.Colorizer
	entries := l.legend()
	switch {
	case len(entries) > 0:
		cls := tile.Classes{}
		for _, e := range entries {
			c, err := tile.ParseHexColor(e.Color)
			if err != nil {
				return err
			}
			cls[e.Value] = c
		}
		colors = cls
	case l.ds.Image().Photometric() == geotiff.PhotometricPalette:
		cls, err := tile.FromColorMap(l.ds)
		if err != nil {
			return err
		}
		colors = cls
	case l.ds.BandCount() >= 3 && l.ds.DataType() == geotiff.Uint8:
		colors = tile.RGB{}
	default:
		ramp, err := tile.AutoRamp(ctx, l.ds)
		if err != nil {
			return fmt.Errorf("colour ramp: %w", err)
		}
		colors = ramp
	}
	l.renderer = &tile.Renderer{DS: l.ds, Colors: colors}
	return nil
}

func (s *server) handleTile(w http.ResponseWriter, r *http.Request) {
	l, ok := s.layers[r.PathValue("layer")]
	if !ok {
		http.Error(w, "unknown layer", http.StatusNotFound)
		return
	}
	z, err1 := strconv.Atoi(r.PathValue("z"))
	x, err2 := strconv.Atoi(r.PathValue("x"))
	y, err3 := strconv.Atoi(strings.TrimSuffix(r.PathValue("y"), ".png"))
	if err1 != nil || err2 != nil || err3 != nil || !tile.Valid(z, x, y) {
		http.Error(w, "invalid tile coordinates", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	// Tiles that do not touch the layer's extent need no rendering.
	west, south, east, north := tile.LonLatBounds(z, x, y)
	if east < l.bbox[0] || west > l.bbox[2] || north < l.bbox[1] || south > l.bbox[3] {
		_, _ = w.Write(tile.EmptyPNG())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	img, empty, err := l.renderer.Render(ctx, z, x, y)
	if err != nil {
		w.Header().Del("Cache-Control")
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if empty {
		_, _ = w.Write(tile.EmptyPNG())
		return
	}
	b, err := tile.EncodePNG(img)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(b)
}
