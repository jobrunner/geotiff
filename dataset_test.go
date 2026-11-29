package geotiff

import "testing"

// Synthetic images for the overview and mask acceptance tests.
func mainByte(w, h int, fill uint64) testIFD {
	return testIFD{w: w, h: h, spp: 1, bits: 8, photometric: PhotometricMinIsBlack, fill: fill}
}

func ovrByte(w, h int, fill uint64) testIFD {
	d := mainByte(w, h, fill)
	d.subfileType = SubfileReducedImage
	return d
}

func maskIFD(w, h, spp, bits int, reduced bool) testIFD {
	d := testIFD{w: w, h: h, spp: spp, bits: bits, photometric: PhotometricMask, subfileType: SubfileMask}
	if reduced {
		d.subfileType |= SubfileReducedImage
	}
	return d
}

// readFirst reads the whole raster resampled to w x h and returns the
// first sample.
func readFirst(t *testing.T, ds *Dataset, w, h int) float64 {
	t.Helper()
	r, err := ds.ReadWindow(bg, Window{Width: ds.Width(), Height: ds.Height()}, OutputSize(w, h))
	if err != nil {
		t.Fatal(err)
	}
	return r.At(0, 0, 0)
}

func TestOverviewAccepted(t *testing.T) {
	for _, c := range []struct {
		name       string
		main, ovr  testIFD
		wantW      int
		readW      int
		readH      int
		wantSample float64
	}{
		{"half", mainByte(64, 64, 10), ovrByte(32, 32, 20), 32, 32, 32, 20},
		// GDAL rounds up: (65+1)/2 = 33, (33+1)/2 = 17.
		{"odd", mainByte(65, 33, 10), ovrByte(33, 17, 20), 33, 20, 10, 20},
		{"quarter", mainByte(100, 60, 10), ovrByte(25, 15, 20), 25, 25, 15, 20},
	} {
		t.Run(c.name, func(t *testing.T) {
			ds := openBuilt(t, buildTIFF(t, c.main, c.ovr))
			if len(ds.Overviews()) != 1 || ds.Overviews()[0].Width() != c.wantW {
				t.Fatalf("overviews %d, want one of width %d", len(ds.Overviews()), c.wantW)
			}
			if v := readFirst(t, ds, c.readW, c.readH); v != c.wantSample {
				t.Fatalf("sample %v, want %v from the overview", v, c.wantSample)
			}
		})
	}
}

func TestOverviewWrongHeight(t *testing.T) {
	ds := openBuilt(t, buildTIFF(t, mainByte(64, 64, 10), ovrByte(32, 64, 20)))
	if n := len(ds.Overviews()); n != 0 {
		t.Fatalf("%d overviews, want 0: the reduced IFD has the full height", n)
	}
	if v := readFirst(t, ds, 32, 32); v != 10 {
		t.Fatalf("sample %v, want 10 from the full resolution image", v)
	}
}

func TestOverviewWrongDataType(t *testing.T) {
	ovr := testIFD{w: 32, h: 32, spp: 1, bits: 16, photometric: PhotometricMinIsBlack,
		subfileType: SubfileReducedImage, fill: 0x1234}
	ds := openBuilt(t, buildTIFF(t, mainByte(64, 64, 10), ovr))
	if n := len(ds.Overviews()); n != 0 {
		t.Fatalf("%d overviews, want 0: UInt16 reduced IFD under a Byte image", n)
	}
	if v := readFirst(t, ds, 32, 32); v != 10 {
		t.Fatalf("sample %v, want 10 from the full resolution image", v)
	}

	// Same bit depth, different sample format.
	ovr = testIFD{w: 32, h: 32, spp: 1, bits: 8, sampleFormat: SampleFormatInt, photometric: PhotometricMinIsBlack,
		subfileType: SubfileReducedImage, fill: 0xff}
	ds = openBuilt(t, buildTIFF(t, mainByte(64, 64, 10), ovr))
	if n := len(ds.Overviews()); n != 0 {
		t.Fatalf("%d overviews, want 0: Int8 reduced IFD under a Byte image", n)
	}
}

func TestOverviewWrongBandCount(t *testing.T) {
	ovr := testIFD{w: 32, h: 32, spp: 3, bits: 8, photometric: PhotometricRGB, subfileType: SubfileReducedImage}
	ds := openBuilt(t, buildTIFF(t, mainByte(64, 64, 10), ovr))
	if n := len(ds.Overviews()); n != 0 {
		t.Fatalf("%d overviews, want 0", n)
	}
}

func TestOverviewOtherPage(t *testing.T) {
	// Page 1 (64x64) with its overview, page 2 (128x128) with an overview
	// whose size would also fit page 1 (factor 4).
	ds := openBuilt(t, buildTIFF(t,
		mainByte(64, 64, 10), ovrByte(32, 32, 20),
		mainByte(128, 128, 30), ovrByte(16, 16, 40)))
	if n := len(ds.Overviews()); n != 1 {
		t.Fatalf("%d overviews, want 1: the 16x16 level belongs to page 2", n)
	}
	if v := readFirst(t, ds, 16, 16); v != 20 {
		t.Fatalf("sample %v, want 20 from page 1's own overview", v)
	}

	// Page 1 without overviews: nothing from page 2 may be used.
	ds = openBuilt(t, buildTIFF(t, mainByte(64, 64, 10), mainByte(128, 128, 30), ovrByte(32, 32, 40)))
	if n := len(ds.Overviews()); n != 0 {
		t.Fatalf("%d overviews, want 0", n)
	}
	if v := readFirst(t, ds, 32, 32); v != 10 {
		t.Fatalf("sample %v, want 10", v)
	}
}

func TestOverviewSubIFD(t *testing.T) {
	m := mainByte(64, 64, 10)
	m.subIFDs = []testIFD{ovrByte(32, 32, 20), maskIFD(32, 32, 1, 8, true)}
	p2 := mainByte(128, 128, 30)
	p2.subIFDs = []testIFD{ovrByte(16, 16, 40)}
	ds := openBuilt(t, buildTIFF(t, m, p2))
	if n := len(ds.Overviews()); n != 1 || ds.Overviews()[0].Width() != 32 {
		t.Fatalf("%d overviews, want the 32x32 SubIFD of the main image", n)
	}
	if ds.maskOvr[ds.Overviews()[0]] == nil {
		t.Fatal("mask SubIFD of the overview not used")
	}
	r, err := ds.ReadWindow(bg, Window{Width: 64, Height: 64}, OutputSize(32, 32))
	if err != nil {
		t.Fatal(err)
	}
	if r.At(0, 0, 0) != 20 {
		t.Fatalf("sample %v, want 20 from the SubIFD", r.At(0, 0, 0))
	}
	if r.Mask == nil || r.Mask[0] != 0 {
		t.Fatal("pixel not masked by the overview's mask SubIFD (all zero)")
	}
	if got := len(ds.Images()); got != 5 {
		t.Fatalf("%d images, want 5 (2 pages, 3 SubIFDs)", got)
	}
}

func TestMaskWrongLayout(t *testing.T) {
	for _, c := range []struct {
		name      string
		spp, bits int
		want      bool
	}{
		{"8 samples", 8, 8, false},
		{"16 bit", 1, 16, false},
		{"1 bit", 1, 1, true},
		{"8 bit", 1, 8, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ds := openBuilt(t, buildTIFF(t, mainByte(64, 64, 10), maskIFD(64, 64, c.spp, c.bits, false)))
			if got := ds.Mask() != nil; got != c.want {
				t.Fatalf("mask used: %v, want %v", got, c.want)
			}
		})
	}
}

func TestMaskOtherPage(t *testing.T) {
	// The mask follows page 2, not page 1 (same size).
	ds := openBuilt(t, buildTIFF(t, mainByte(64, 64, 10), mainByte(64, 64, 30), maskIFD(64, 64, 1, 8, false)))
	if ds.Mask() != nil {
		t.Fatal("mask of page 2 used for page 1")
	}
	// The overview mask of page 2 must not attach to page 1's overview.
	ds = openBuilt(t, buildTIFF(t, mainByte(64, 64, 10), ovrByte(32, 32, 20),
		mainByte(128, 128, 30), maskIFD(32, 32, 1, 8, true)))
	if len(ds.Overviews()) != 1 {
		t.Fatalf("%d overviews, want 1", len(ds.Overviews()))
	}
	if ds.maskOvr[ds.Overviews()[0]] != nil {
		t.Fatal("overview mask of page 2 used for page 1's overview")
	}
}
