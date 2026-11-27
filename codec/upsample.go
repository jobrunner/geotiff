// Copyright 2026 Jo Brunner
// SPDX-License-Identifier: Apache-2.0
//
// This file is based in part on the work of the Independent JPEG Group: it
// re-implements libjpeg's h2v1/h2v2 fancy upsampling (jdsample.c) and YCbCr
// to RGB conversion (jdcolor.c) in Go; see LICENSES/IJG-README.txt.
// It also re-implements libwebp's fancy upsampler (src/dsp/upsampling.c) and
// YUV to RGB conversion (src/dsp/yuv.h),
// Copyright (c) 2010, Google Inc. All rights reserved.
// Used under the BSD-3-Clause license, see LICENSES/libwebp.txt.

package codec

import "image"

// YCbCr to RGB conversion that reproduces the integer arithmetic of the C
// libraries GDAL uses, so that lossy blocks decode to (nearly) the same RGB
// values as with GDAL: libjpeg's "fancy" triangle-filter chroma upsampling
// and jdcolor.c tables for JPEG, and libwebp's fancy upsampler with the VP8
// (BT.601 limited range) matrix for WebP.

// upsampleChroma returns a full resolution plane for one chroma plane of m.
// webp selects libwebp's filter, otherwise libjpeg's is used.
func upsampleChroma(m *image.YCbCr, plane []uint8, webp bool) []uint8 {
	b := m.Rect
	w, h := b.Dx(), b.Dy()
	out := make([]uint8, w*h)
	cw := (w + 1) / 2
	switch m.SubsampleRatio {
	case image.YCbCrSubsampleRatio444:
		for y := 0; y < h; y++ {
			copy(out[y*w:(y+1)*w], plane[y*m.CStride:])
		}
		return out
	case image.YCbCrSubsampleRatio422:
		for y := 0; y < h; y++ {
			jpegH2V1(out[y*w:(y+1)*w], plane[y*m.CStride:y*m.CStride+cw])
		}
		return out
	case image.YCbCrSubsampleRatio420:
		ch := (h + 1) / 2
		row := func(i int) []uint8 {
			i = max(0, min(i, ch-1))
			return plane[i*m.CStride : i*m.CStride+cw]
		}
		if webp {
			webpFancy(out, w, h, row)
			return out
		}
		for y := 0; y < h; y++ {
			cy := y / 2
			near := cy - 1 // libjpeg blends with the row above for even rows
			if y%2 == 1 {
				near = cy + 1
			}
			jpegH2V2(out[y*w:(y+1)*w], row(cy), row(near))
		}
		return out
	}
	// Other ratios: nearest neighbour.
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			out[y*w+x] = plane[m.COffset(b.Min.X+x, b.Min.Y+y)-m.COffset(b.Min.X, b.Min.Y)]
		}
	}
	return out
}

// jpegH2V1 is libjpeg's h2v1_fancy_upsample for one row.
func jpegH2V1(out, in []uint8) {
	n := len(in)
	if n == 1 {
		out[0] = in[0]
		if len(out) > 1 {
			out[1] = in[0]
		}
		return
	}
	put := func(i int, v int) {
		if i < len(out) {
			out[i] = uint8(v)
		}
	}
	put(0, int(in[0]))
	put(1, (int(in[0])*3+int(in[1])+2)>>2)
	for c := 1; c < n-1; c++ {
		v := int(in[c]) * 3
		put(2*c, (v+int(in[c-1])+1)>>2)
		put(2*c+1, (v+int(in[c+1])+2)>>2)
	}
	c := n - 1
	put(2*c, (int(in[c])*3+int(in[c-1])+1)>>2)
	put(2*c+1, int(in[c]))
}

// jpegH2V2 is libjpeg's h2v2_fancy_upsample for one output row: cur is the
// chroma row containing the pixel, near the adjacent chroma row.
func jpegH2V2(out, cur, near []uint8) {
	n := len(cur)
	put := func(i int, v int) {
		if i < len(out) {
			out[i] = uint8(v)
		}
	}
	this := int(cur[0])*3 + int(near[0])
	if n == 1 {
		put(0, (this*4+8)>>4)
		put(1, (this*4+7)>>4)
		return
	}
	next := int(cur[1])*3 + int(near[1])
	put(0, (this*4+8)>>4)
	put(1, (this*3+next+7)>>4)
	last := this
	this = next
	for c := 1; c < n-1; c++ {
		next = int(cur[c+1])*3 + int(near[c+1])
		put(2*c, (this*3+last+8)>>4)
		put(2*c+1, (this*3+next+7)>>4)
		last, this = this, next
	}
	c := n - 1
	put(2*c, (this*3+last+8)>>4)
	put(2*c+1, (this*4+7)>>4)
}

// webpFancy is libwebp's UpsampleRgbLinePair applied to a whole plane.
func webpFancy(out []uint8, w, h int, row func(int) []uint8) {
	pair := func(dst []uint8, top, cur []uint8) {
		// Interpolates horizontally between chroma samples, weighting the
		// row closer to the output row 3:1 (done by the caller's choice of
		// top/cur), mirroring the uv0/uv1 arithmetic of libwebp.
		tl, l := int(top[0]), int(cur[0])
		dst[0] = uint8((3*tl + l + 2) >> 2)
		last := (w - 1) / 2
		for x := 1; x <= last; x++ {
			t, u := int(top[x]), int(cur[x])
			avg := tl + t + l + u + 8
			d12 := (avg + 2*(t+l)) >> 3
			d03 := (avg + 2*(tl+u)) >> 3
			dst[2*x-1] = uint8((d12 + tl) >> 1)
			dst[2*x] = uint8((d03 + t) >> 1)
			tl, l = t, u
		}
		if w&1 == 0 {
			dst[w-1] = uint8((3*tl + l + 2) >> 2)
		}
	}
	// Row 0 uses chroma row 0 only. Then output rows (2k-1, 2k) are
	// produced from chroma rows (k-1, k): the odd row weights k-1, the
	// even row weights k.
	pair(out[0:w], row(0), row(0))
	for y := 1; y < h; y++ {
		k := (y + 1) / 2
		if y%2 == 1 {
			pair(out[y*w:(y+1)*w], row(k-1), row(k))
		} else {
			pair(out[y*w:(y+1)*w], row(k), row(k-1))
		}
	}
}

// jpegToRGB converts with libjpeg's jdcolor.c fixed point tables.
func jpegToRGB(y, cb, cr uint8) (uint8, uint8, uint8) {
	const scale = 16
	const half = 1 << (scale - 1)
	x := int(cb) - 128
	z := int(cr) - 128
	r := int(y) + ((91881*z + half) >> scale)            // FIX(1.40200)
	g := int(y) + ((-22554*x - 46802*z + half) >> scale) // FIX(0.34414), FIX(0.71414)
	b := int(y) + ((116130*x + half) >> scale)           // FIX(1.77200)
	return clamp8(r), clamp8(g), clamp8(b)
}

// webpToRGB is libwebp's VP8YuvToRgb.
func webpToRGB(y, u, v uint8) (uint8, uint8, uint8) {
	mh := func(a, c int) int { return (a * c) >> 8 }
	clip := func(v int) uint8 {
		if v&^((256<<6)-1) == 0 {
			return uint8(v >> 6)
		}
		if v < 0 {
			return 0
		}
		return 255
	}
	yy, uu, vv := int(y), int(u), int(v)
	return clip(mh(yy, 19077) + mh(vv, 26149) - 14234),
		clip(mh(yy, 19077) - mh(uu, 6419) - mh(vv, 13320) + 8708),
		clip(mh(yy, 19077) + mh(uu, 33050) - 17685)
}

func clamp8(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// ycbcrToRGB writes m as interleaved RGB(A) samples using the conversion of
// the given library. alpha may be nil.
func ycbcrToRGB(dst []byte, m *image.YCbCr, alpha []uint8, alphaStride int, p *Params, webp bool) {
	b := m.Rect
	w, h := min(b.Dx(), p.Width), min(b.Dy(), p.Height)
	spp := p.SamplesPerPixel
	stride := p.Width * spp
	cbp := upsampleChroma(m, m.Cb, webp)
	crp := upsampleChroma(m, m.Cr, webp)
	full := b.Dx()
	conv := jpegToRGB
	if webp {
		conv = webpToRGB
	}
	for y := 0; y < h; y++ {
		o := y * stride
		for x := 0; x < w; x++ {
			r, g, bb := conv(m.Y[y*m.YStride+x], cbp[y*full+x], crp[y*full+x])
			dst[o], dst[o+1], dst[o+2] = r, g, bb
			if spp > 3 {
				if alpha != nil {
					dst[o+3] = alpha[y*alphaStride+x]
				} else {
					dst[o+3] = 255
				}
			}
			o += spp
		}
	}
}
