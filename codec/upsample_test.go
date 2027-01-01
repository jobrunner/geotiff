package codec

import "testing"

// TestYCbCrToRGBClamp checks the YCbCr to RGB conversions of libjpeg
// (jdcolor.c) and libwebp (VP8YuvToRgb) at the extremes of the colour
// cube, where a component falls below 0 or above 255 and is clamped. The
// decoded fixtures reach these branches only for some inputs, so they are
// tested here directly. The expected values follow from the fixed point
// formulas of the two libraries.
func TestYCbCrToRGBClamp(t *testing.T) {
	type rgb struct{ r, g, b uint8 }
	tests := []struct {
		name      string
		y, cb, cr uint8
		jpeg      rgb
		webp      rgb
	}{
		{"grey", 128, 128, 128, rgb{128, 128, 128}, rgb{130, 130, 130}},
		{"red below 0", 0, 128, 0, rgb{0, 91, 0}, rgb{0, 85, 0}},
		{"blue below 0", 0, 0, 128, rgb{0, 44, 0}, rgb{0, 32, 0}},
		{"above 255", 255, 255, 255, rgb{255, 121, 255}, rgb{255, 125, 255}},
	}
	for _, tc := range tests {
		r, g, b := jpegToRGB(tc.y, tc.cb, tc.cr)
		if got := (rgb{r, g, b}); got != tc.jpeg {
			t.Errorf("%s: jpegToRGB(%d, %d, %d) = %v, want %v", tc.name, tc.y, tc.cb, tc.cr, got, tc.jpeg)
		}
		r, g, b = webpToRGB(tc.y, tc.cb, tc.cr)
		if got := (rgb{r, g, b}); got != tc.webp {
			t.Errorf("%s: webpToRGB(%d, %d, %d) = %v, want %v", tc.name, tc.y, tc.cb, tc.cr, got, tc.webp)
		}
	}
}
