package codec

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"

	"golang.org/x/image/webp"
)

// decodeJPEG decodes a TIFF "new-style" JPEG block (Technical Note 2).
//
// The abbreviated table stream from the JPEGTables tag is spliced in front of
// the block's entropy-coded data. YCbCr encoded data is converted to RGB,
// which matches GDAL's default JPEGCOLORMODE=RGB behaviour.
func decodeJPEG(dst, src []byte, p *Params) error {
	if p.BitsPerSample != 8 {
		return unsupported("jpeg", "%d-bit JPEG", p.BitsPerSample)
	}
	stream := src
	if t := p.JPEGTables; len(t) > 4 && len(src) > 2 {
		// tables = SOI ... EOI, block = SOI ... EOI: drop the table EOI and
		// the block SOI.
		tables := t
		if tables[len(tables)-2] == 0xFF && tables[len(tables)-1] == 0xD9 {
			tables = tables[:len(tables)-2]
		}
		stream = make([]byte, 0, len(tables)+len(src))
		stream = append(stream, tables...)
		stream = append(stream, src[2:]...)
	}
	cfg := jpegConfig(stream)
	if err := checkImageSize(cfg, jpegBytesPerPixel(stream, cfg), p, "jpeg"); err != nil {
		return err
	}
	img, err := jpeg.Decode(bytes.NewReader(stream))
	if err != nil {
		if _, ok := err.(jpeg.UnsupportedError); ok {
			return unsupported("jpeg", "%v", err)
		}
		return corrupt("jpeg", "%v", err)
	}
	return copyImage(dst, img, p, "jpeg")
}

// jpegConfig returns the dimensions of a JPEG stream, or a zero config
// when they cannot be read (Decode then reports the error).
func jpegConfig(stream []byte) image.Config {
	cfg, _ := jpeg.DecodeConfig(bytes.NewReader(stream))
	return cfg
}

// jpegBytesPerPixel estimates what image/jpeg allocates per pixel: one
// byte per component for the image planes, plus a [64]int32 coefficient
// block per 8x8 pixels and component (4 bytes per pixel and component)
// for progressive JPEG.
func jpegBytesPerPixel(stream []byte, cfg image.Config) uint64 {
	n := uint64(4)
	switch cfg.ColorModel {
	case color.GrayModel:
		n = 1
	case color.YCbCrModel:
		n = 3
	}
	// SOF2 introduces a progressive frame. Entropy-coded data cannot hold
	// the marker (0xFF is followed by 0x00 or a restart marker there); a
	// match inside table data only makes the estimate stricter.
	if bytes.Contains(stream, []byte{0xFF, 0xC2}) {
		return 5 * n
	}
	return n
}

// webpBytesPerPixel bounds what x/image/webp allocates per pixel: the
// NRGBA image and, for lossless images, the uint32 pixel buffer it
// decodes into.
const webpBytesPerPixel = 8

// checkImageSize rejects images larger than the block and, as a second
// guard, images whose decoder buffers of perPixel bytes per pixel would
// exceed p.MaxBytes, before the decoder allocates them. A last strip may
// hold an image of the nominal block height (libtiff and GDAL read the
// rows that belong to the image).
func checkImageSize(cfg image.Config, perPixel uint64, p *Params, name string) error {
	if h := max(p.Height, p.BlockHeight); p.Width > 0 && h > 0 && (cfg.Width > p.Width || cfg.Height > h) {
		return corrupt(name, "image of %dx%d pixels is larger than the %dx%d block", cfg.Width, cfg.Height, p.Width, h)
	}
	if p.MaxBytes <= 0 {
		return nil
	}
	if n := uint64(cfg.Width) * uint64(cfg.Height) * perPixel; n > uint64(p.MaxBytes) {
		return tooLarge(name, "image of %dx%d pixels exceeds the block memory limit of %d bytes", cfg.Width, cfg.Height, p.MaxBytes)
	}
	return nil
}

func decodeWebP(dst, src []byte, p *Params) error {
	cfg, _ := webp.DecodeConfig(bytes.NewReader(src))
	if err := checkImageSize(cfg, webpBytesPerPixel, p, "webp"); err != nil {
		return err
	}
	img, err := webp.Decode(bytes.NewReader(src))
	if err != nil {
		return corrupt("webp", "%v", err)
	}
	return copyImage(dst, img, p, "webp")
}

// copyImage writes a decoded image into dst as interleaved 8-bit samples.
// An image with fewer columns or rows than the block leaves the rest of
// dst zero and is reported in p.Recovered (libtiff warns about such JPEG
// data).
func copyImage(dst []byte, img image.Image, p *Params, name string) error {
	spp := p.SamplesPerPixel
	b := img.Bounds()
	w, h := min(b.Dx(), p.Width), min(b.Dy(), p.Height)
	stride := p.Width * spp
	if len(dst) < stride*p.Height {
		return corrupt(name, "destination too small")
	}
	if w < p.Width || h < p.Height {
		p.recovered("%s image of %dx%d pixels is smaller than the %dx%d block, rest filled with zeros",
			name, b.Dx(), b.Dy(), p.Width, p.Height)
	}
	switch m := img.(type) {
	case *image.Gray:
		for y := 0; y < h; y++ {
			row := m.Pix[y*m.Stride : y*m.Stride+w]
			if spp == 1 {
				copy(dst[y*stride:], row)
				continue
			}
			for x, v := range row {
				for s := 0; s < spp; s++ {
					dst[y*stride+x*spp+s] = v
				}
			}
		}
		return nil
	case *image.YCbCr:
		if p.RawYCbCr && spp >= 3 {
			for y := 0; y < h; y++ {
				o := y * stride
				for x := 0; x < w; x++ {
					ci := m.COffset(x+b.Min.X, y+b.Min.Y)
					dst[o], dst[o+1], dst[o+2] = m.Y[m.YOffset(x+b.Min.X, y+b.Min.Y)], m.Cb[ci], m.Cr[ci]
					o += spp
				}
			}
			return nil
		}
		if spp < 3 {
			// Single-band data stored as YCbCr: use the luma plane.
			for y := 0; y < h; y++ {
				copy(dst[y*stride:y*stride+w], m.Y[y*m.YStride:])
			}
			return nil
		}
		ycbcrToRGB(dst, m, nil, 0, p, name == "webp")
		return nil
	case *image.NYCbCrA:
		ycbcrToRGB(dst, &m.YCbCr, m.A, m.AStride, p, name == "webp")
		return nil
	case *image.RGBA:
		copyRGBA(dst, m.Pix, m.Stride, w, h, stride, spp)
		return nil
	case *image.NRGBA:
		copyRGBA(dst, m.Pix, m.Stride, w, h, stride, spp)
		return nil
	case *image.CMYK:
		for y := 0; y < h; y++ {
			src := m.Pix[y*m.Stride:]
			for x := 0; x < w; x++ {
				for s := 0; s < min(spp, 4); s++ {
					dst[y*stride+x*spp+s] = src[x*4+s]
				}
			}
		}
		return nil
	}
	// Generic fallback.
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			v := [4]byte{c.R, c.G, c.B, c.A}
			for s := 0; s < min(spp, 4); s++ {
				dst[y*stride+x*spp+s] = v[s]
			}
		}
	}
	return nil
}

func copyRGBA(dst, pix []byte, srcStride, w, h, stride, spp int) {
	for y := 0; y < h; y++ {
		src := pix[y*srcStride:]
		o := y * stride
		if spp == 4 {
			copy(dst[o:o+4*w], src[:4*w])
			continue
		}
		for x := 0; x < w; x++ {
			for s := 0; s < min(spp, 3); s++ {
				dst[o+s] = src[x*4+s]
			}
			o += spp
		}
	}
}
