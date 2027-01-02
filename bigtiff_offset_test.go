package geotiff

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// sparseRecipe is testdata/gdal/bigtiff_offset_4gib.json, which
// testdata/gen.py writes: how to turn each committed template into a
// BigTIFF whose last tile lies beyond 4 GiB, and GDAL's pixel hash of
// that file.
type sparseRecipe struct {
	Shift int64 `json:"shift"`
	Cases []struct {
		Template  string `json:"template"`
		ByteOrder string `json:"byte_order"`
		Split     int64  `json:"split"`
		Size      int64  `json:"size"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		Type      string `json:"type"`
		SHA256    string `json:"sha256"`
	} `json:"cases"`
}

// sparseBigTIFF is the file of gen.py --sparse-bigtiff as an io.ReaderAt,
// without writing 4 GiB to a file system that has no sparse files: the
// template up to split at offset 0, zeros up to split + shift, then the
// rest of the template (the data of the last tile). holeReads counts the
// reads that start inside the zeros.
type sparseBigTIFF struct {
	template           []byte
	split, shift, size int64
	holeReads          atomic.Int64
}

func (s *sparseBigTIFF) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("sparseBigTIFF: negative offset")
	}
	if off >= s.split && off < s.split+s.shift {
		s.holeReads.Add(1)
	}
	n := 0
	for n < len(p) && off+int64(n) < s.size {
		o := off + int64(n)
		switch {
		case o < s.split:
			n += copy(p[n:], s.template[o:s.split])
		case o < s.split+s.shift:
			k := int(min(int64(len(p)-n), s.split+s.shift-o))
			clear(p[n : n+k])
			n += k
		default:
			n += copy(p[n:], s.template[s.split+o-s.split-s.shift:])
		}
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// TestBigTIFFOffsetAbove4GiB reads BigTIFFs in both byte orders whose
// second tile starts beyond 4 GiB and compares the pixels with GDAL's
// decoding of the same files (CI-008). A reader that cuts offsets to 32
// bits reads the zeros at split instead of the tile, so no read may start
// inside them.
func TestBigTIFFOffsetAbove4GiB(t *testing.T) {
	b, err := os.ReadFile("testdata/gdal/bigtiff_offset_4gib.json")
	if err != nil {
		t.Fatal(err)
	}
	var recipe sparseRecipe
	if err := json.Unmarshal(b, &recipe); err != nil {
		t.Fatal(err)
	}
	if recipe.Shift != 1<<32 || len(recipe.Cases) != 2 {
		t.Fatalf("recipe with shift %d and %d cases, want 1 << 32 and 2", recipe.Shift, len(recipe.Cases))
	}
	for _, c := range recipe.Cases {
		t.Run(c.ByteOrder, func(t *testing.T) {
			template, err := os.ReadFile(filepath.Join("testdata/gdal", c.Template))
			if err != nil {
				t.Fatal(err)
			}
			if c.Split < 0 || c.Split > int64(len(template)) || c.Size != recipe.Shift+int64(len(template)) {
				t.Fatalf("inconsistent recipe: split %d, size %d for a template of %d bytes", c.Split, c.Size, len(template))
			}
			f := &sparseBigTIFF{template: template, split: c.Split, shift: recipe.Shift, size: c.Size}
			ds, err := Open(bg, f, c.Size)
			if err != nil {
				t.Fatal(err)
			}
			defer ds.Close()
			// GDAL's UInt16 is Uint16 here.
			if ds.Width() != c.Width || ds.Height() != c.Height || c.Type != "UInt16" || ds.Image().DataType() != Uint16 {
				t.Fatalf("%d x %d %s, want %d x %d %s", ds.Width(), ds.Height(), ds.Image().DataType(), c.Width, c.Height, c.Type)
			}
			across, down := ds.Image().BlockCount()
			off, _, err := ds.Image().BlockLocation(bg, across*down-1)
			if err != nil {
				t.Fatal(err)
			}
			if want := uint64(c.Split + recipe.Shift); off != want || off <= 1<<32 {
				t.Fatalf("last tile at offset %d, want %d beyond 4 GiB", off, want)
			}
			sum := sha256.Sum256(bandSequential(readAll(t, ds), false))
			if got := hex.EncodeToString(sum[:]); got != c.SHA256 {
				t.Errorf("pixel sha256 %s, want %s (GDAL)", got, c.SHA256)
			}
			if n := f.holeReads.Load(); n != 0 {
				t.Errorf("%d reads started inside the zeros between split and split + 4 GiB, want none", n)
			}
		})
	}
}
