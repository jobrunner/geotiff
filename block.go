// Copyright 2026 Jo Brunner
// SPDX-License-Identifier: Apache-2.0
//
// floatPredictorRow, newYCbCrTables/ycbcrTables and cmykToRGBA re-implement
// libtiff's fpAcc (tif_predict.c), TIFFYCbCrToRGBInit/TIFFYCbCrtoRGB
// (tif_color.c) and its CMYK conversion (tif_getimage.c).
// Copyright (c) 1988-1997 Sam Leffler
// Copyright (c) 1991-1997 Silicon Graphics, Inc.
// Used under the libtiff license, see LICENSES/libtiff.txt.

package geotiff

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/bits"

	"github.com/jobrunner/geotiff/codec"
)

const (
	// defaultMaxBlockBytes bounds the compressed and decoded size of a
	// single block unless WithMaxBlockBytes says otherwise.
	defaultMaxBlockBytes = 256 << 20
	// defaultMaxOperationBytes is the memory budget of one read operation
	// unless WithMaxOperationBytes says otherwise.
	defaultMaxOperationBytes = 512 << 20
)

// block is a decoded strip or tile. data holds little-endian samples of type
// dt, row-major with spp interleaved samples per pixel. A block always has
// the full block width; the last strip of an image may have fewer rows.
type block struct {
	data []byte
	// valid is the validity bitmap the codec reported (LERC masks): bit i
	// (word i/64, bit i%64) is set when pixel i, row-major, is valid. It
	// is nil when all pixels are valid. Invalid pixels keep the fill value
	// the codec wrote to data (NaN for floats), so Raster.Data is unchanged.
	valid []uint64
	w, h  int
	spp   int
	dt    DataType
	// vals holds a chunk of a lazily loaded block offset or byte count
	// array instead of pixels (see uintArray).
	vals []uint64
}

func (b *block) bytes() int { return len(b.data) + 8*len(b.valid) + 8*len(b.vals) + 64 }

// isValid reports whether the codec marked pixel (col, row) of the block
// valid. Blocks without a validity bitmap are valid everywhere.
func (b *block) isValid(col, row int) bool {
	if b.valid == nil {
		return true
	}
	i := row*b.w + col
	return b.valid[i>>6]&(1<<(i&63)) != 0
}

// at returns sample s of pixel (x, y) within the block.
func (b *block) at(x, y, s int) float64 {
	return sampleFloat64(b.data, b.dt, (y*b.w+x)*b.spp+s)
}

// decodeBlock reads and decodes block idx of the image. nodata, when set,
// fills sparse (unwritten) blocks and invalid LERC pixels. The block keeps
// the validity bitmap the codec reports (codec.Params.Valid). recovered
// describes the damage that was tolerated to produce the block: block data
// cut off by the end of the file and the codec's own recoveries
// (codec.Params.Recovered).
func (img *Image) decodeBlock(ctx context.Context, idx int, nodata noDataFill, maxBytes int) (*block, []string, error) {
	var recovered []string
	perPlane := img.across * img.down
	bi := idx % perPlane
	rows := img.blockRows(bi / img.across)
	spp := img.blockSamples()
	dt := img.dataType
	outSize := img.blockW * rows * spp * dt.Size()
	if outSize <= 0 || outSize > maxBytes || img.rawBlockBytes(rows) > maxBytes {
		return nil, nil, fmt.Errorf("%w (%w): block of %d bytes exceeds the limit of %d (see WithMaxBlockBytes and WithMaxOperationBytes)", ErrTooLarge, ErrUnsupported, outSize, maxBytes)
	}
	out := &block{w: img.blockW, h: rows, spp: spp, dt: dt, data: make([]byte, outSize)}

	off, cnt, err := img.BlockLocation(ctx, idx)
	if err != nil {
		return nil, nil, err
	}
	if off == 0 || cnt == 0 {
		// Sparse block: GDAL fills it with the nodata value, or zero.
		nodata.fill(out.data, dt, outSize/dt.Size())
		return out, nil, nil
	}
	if img.f.size >= 0 && off < uint64(img.f.size) && off+cnt > uint64(img.f.size) {
		// Truncated file: decode what is there.
		recovered = append(recovered, fmt.Sprintf("block data of %d bytes at offset %d extends beyond the end of the file, %d bytes read", cnt, off, uint64(img.f.size)-off))
		cnt = uint64(img.f.size) - off
	}
	if cnt > uint64(maxBytes) {
		return nil, nil, fmt.Errorf("%w (%w): compressed block of %d bytes exceeds the limit of %d", ErrTooLarge, ErrFormat, cnt, maxBytes)
	}
	src := make([]byte, cnt)
	if err := img.f.readAt(ctx, src, off); err != nil {
		return nil, nil, fmt.Errorf("reading block %d: %w", idx, err)
	}
	if img.fillOrder == 2 {
		for i, c := range src {
			src[i] = bits.Reverse8(c)
		}
	}

	raw := make([]byte, img.rawBlockBytes(rows))
	dec, ok := codec.Lookup(img.compression)
	if !ok {
		return nil, nil, fmt.Errorf("%w: compression %d (%s)", ErrUnsupported, img.compression, CompressionName(img.compression))
	}
	params := img.codecParams(rows, nodata.f)
	params.MaxBytes = maxBytes
	if err := dec(raw, src, params); err != nil {
		if errors.Is(err, codec.ErrTooLarge) {
			return nil, nil, fmt.Errorf("%w: decoding block %d: %v", ErrTooLarge, idx, err)
		}
		if errors.Is(err, codec.ErrUnsupported) {
			return nil, nil, fmt.Errorf("%w: decoding block %d: %v", ErrUnsupported, idx, err)
		}
		return nil, nil, fmt.Errorf("decoding block %d: %w", idx, err)
	}
	recovered = append(recovered, params.Recovered...)
	if params.Valid != nil {
		if want := (img.blockW*rows + 63) / 64; len(params.Valid) != want {
			return nil, nil, fmt.Errorf("%w: decoding block %d: validity bitmap of %d words, want %d", ErrFormat, idx, len(params.Valid), want)
		}
		out.valid = params.Valid
	}
	if err := img.postProcess(raw, out); err != nil {
		return nil, nil, err
	}
	if img.cmykRGBA {
		cmykToRGBA(out.data)
	}
	if img.ojpegYCbCr {
		t := newYCbCrTables(img.ycbcrCoeffs, img.refBW())
		d := out.data
		for i := 0; i+2 < len(d); i += 3 {
			d[i], d[i+1], d[i+2] = t.rgb(d[i], d[i+1], d[i+2])
		}
	}
	return out, recovered, nil
}

// postProcess undoes the predictor, normalizes byte order and widens odd bit
// depths, writing the result to out.
func (img *Image) postProcess(raw []byte, out *block) error {
	if img.ycbcrRaw {
		img.ycbcrToRGB(raw, out)
		return nil
	}
	n := out.w * out.h * out.spp // samples in block
	bitsPS := img.bits
	isFloat := img.sampleFormat == SampleFormatIEEEFP || img.sampleFormat == SampleFormatComplexIEEEFP
	// Size of one stored scalar (complex values consist of two scalars).
	scalarBits := bitsPS
	scalars := n
	if out.dt.IsComplex() {
		scalarBits /= 2
		scalars *= 2
	}

	switch img.predictor {
	case PredictorNone, 0:
	case PredictorHorizontal:
		if scalarBits%8 != 0 || scalarBits == 24 {
			return fmt.Errorf("%w: horizontal predictor with %d-bit samples", ErrUnsupported, bitsPS)
		}
	case PredictorFloatingPoint:
		if !isFloat || scalarBits%8 != 0 {
			return fmt.Errorf("%w: floating point predictor with %s", ErrUnsupported, out.dt)
		}
	default:
		return fmt.Errorf("%w: predictor %d", ErrUnsupported, img.predictor)
	}

	// Integer samples that are not 8, 16, 32 or 64 bits wide (including
	// 24 bits) are an MSB-first bit stream for GDAL, independent of the
	// file byte order.
	oddInt := !isFloat && scalarBits != 8 && scalarBits != 16 && scalarBits != 32 && scalarBits != 64
	if scalarBits%8 != 0 || oddInt || (scalarBits > 32 && scalarBits != 64) {
		unpackBits(raw, out, scalarBits, img.sampleFormat == SampleFormatInt)
		return nil
	}

	bps := scalarBits / 8
	rowScalars := out.w * out.spp
	if out.dt.IsComplex() {
		rowScalars *= 2
	}
	// Bring stored scalars into little-endian order in a buffer of the
	// stored width (which differs from the output width for half and
	// 24-bit floats).
	var native []byte
	if img.predictor == PredictorFloatingPoint {
		native = raw
		rowBytes := rowScalars * bps
		tmp := make([]byte, rowBytes)
		for y := 0; y < out.h; y++ {
			end := (y + 1) * rowBytes
			if end > len(raw) {
				break
			}
			floatPredictorRow(raw[y*rowBytes:end], tmp, bps, out.spp)
		}
	} else {
		native = raw
		if img.f.bo != le && bps > 1 {
			swapBytes(native, bps)
		}
		if img.predictor == PredictorHorizontal {
			horizontalAcc(native, bps, rowScalars, out.spp, out.h)
		}
	}

	switch {
	case isFloat && bps == 2: // half floats
		for i := 0; i < scalars && 2*i+1 < len(native); i++ {
			le.PutUint32(out.data[4*i:], math.Float32bits(halfToFloat32(le.Uint16(native[2*i:]))))
		}
	case bps == 3: // 24-bit floats
		for i := 0; i < scalars && 3*i+2 < len(native); i++ {
			v := uint32(native[3*i]) | uint32(native[3*i+1])<<8 | uint32(native[3*i+2])<<16
			le.PutUint32(out.data[4*i:], math.Float32bits(float24ToFloat32(v)))
		}
	default:
		copy(out.data, native)
	}
	return nil
}

// swapBytes reverses the byte order of each size-byte word in b.
func swapBytes(b []byte, size int) {
	switch size {
	case 2:
		for i := 0; i+1 < len(b); i += 2 {
			b[i], b[i+1] = b[i+1], b[i]
		}
	case 3:
		for i := 0; i+2 < len(b); i += 3 {
			b[i], b[i+2] = b[i+2], b[i]
		}
	case 4:
		for i := 0; i+3 < len(b); i += 4 {
			b[i], b[i+1], b[i+2], b[i+3] = b[i+3], b[i+2], b[i+1], b[i]
		}
	case 8:
		for i := 0; i+7 < len(b); i += 8 {
			b[i], b[i+1], b[i+2], b[i+3], b[i+4], b[i+5], b[i+6], b[i+7] =
				b[i+7], b[i+6], b[i+5], b[i+4], b[i+3], b[i+2], b[i+1], b[i]
		}
	}
}

// horizontalAcc undoes TIFF predictor 2 on little-endian words of size bps.
// Each row holds rowWords words; stride is the number of samples per pixel.
func horizontalAcc(b []byte, bps, rowWords, stride, rows int) {
	for y := 0; y < rows; y++ {
		base := y * rowWords
		if (base+rowWords)*bps > len(b) {
			return
		}
		switch bps {
		case 1:
			r := b[base : base+rowWords]
			for i := stride; i < len(r); i++ {
				r[i] += r[i-stride]
			}
		case 2:
			for i := stride; i < rowWords; i++ {
				p, q := 2*(base+i), 2*(base+i-stride)
				le.PutUint16(b[p:], le.Uint16(b[p:])+le.Uint16(b[q:]))
			}
		case 4:
			for i := stride; i < rowWords; i++ {
				p, q := 4*(base+i), 4*(base+i-stride)
				le.PutUint32(b[p:], le.Uint32(b[p:])+le.Uint32(b[q:]))
			}
		case 8:
			for i := stride; i < rowWords; i++ {
				p, q := 8*(base+i), 8*(base+i-stride)
				le.PutUint64(b[p:], le.Uint64(b[p:])+le.Uint64(b[q:]))
			}
		}
	}
}

// floatPredictorRow undoes TIFF predictor 3 on one row in place, following
// libtiff's fpAcc: bytes are accumulated with a stride of samples-per-pixel,
// then the byte planes (most significant first) are re-interleaved. The
// result is little-endian regardless of the file byte order.
func floatPredictorRow(row, tmp []byte, bps, stride int) {
	for i := stride; i < len(row); i++ {
		row[i] += row[i-stride]
	}
	copy(tmp, row)
	wc := len(row) / bps
	for c := 0; c < wc; c++ {
		for k := 0; k < bps; k++ {
			row[bps*c+k] = tmp[(bps-k-1)*wc+c]
		}
	}
}

// unpackBits widens MSB-first packed samples of arbitrary bit depth. Each
// block row starts on a byte boundary.
func unpackBits(raw []byte, out *block, nbits int, signed bool) {
	rowSamples := out.w * out.spp
	if out.dt.IsComplex() {
		rowSamples *= 2
	}
	rowBytes := (rowSamples*nbits + 7) / 8
	dt := out.dt.componentType()
	for y := 0; y < out.h; y++ {
		row := raw[min(y*rowBytes, len(raw)):min((y+1)*rowBytes, len(raw))]
		bitPos := 0
		for i := 0; i < rowSamples; i++ {
			var v uint64
			for k := 0; k < nbits; {
				byteIdx := bitPos >> 3
				if byteIdx >= len(row) {
					break
				}
				avail := 8 - bitPos&7
				take := min(avail, nbits-k)
				chunk := uint64(row[byteIdx]>>(avail-take)) & (1<<take - 1)
				v = v<<take | chunk
				k += take
				bitPos += take
			}
			if signed && nbits < 64 && v&(1<<(nbits-1)) != 0 {
				v |= ^uint64(0) << nbits
			}
			idx := y*rowSamples + i
			switch dt.Size() {
			case 1:
				out.data[idx] = byte(v)
			case 2:
				le.PutUint16(out.data[2*idx:], uint16(v))
			case 4:
				le.PutUint32(out.data[4*idx:], uint32(v))
			case 8:
				le.PutUint64(out.data[8*idx:], v)
			}
		}
	}
}

// ycbcrTables holds libtiff's TIFFYCbCrToRGB lookup tables.
type ycbcrTables struct {
	crR, cbB, crG, cbG, y [256]int32
}

// newYCbCrTables reproduces libtiff's TIFFYCbCrToRGBInit, which GDAL uses
// (through TIFFReadRGBA*) for YCbCr data that is not JPEG compressed.
func newYCbCrTables(coeffs [3]float64, rbw [6]float64) *ycbcrTables {
	const shift = 16
	fix := func(x float32) int32 { return int32(x*(1<<shift) + 0.5) }
	clampf := func(f, lo, hi float32) float32 { return max(lo, min(f, hi)) }
	code2v := func(c int32, rb, rw, cr float32) float32 {
		d := rw - rb
		if d == 0 {
			d = 1
		}
		return (float32(c) - rb) * cr / d
	}
	lr, lg, lb := float32(coeffs[0]), float32(coeffs[1]), float32(coeffs[2])
	f1 := 2 - 2*lr
	d1 := fix(clampf(f1, 0, 2))
	f2 := lr * f1 / lg
	d2 := -fix(clampf(f2, 0, 2))
	f3 := 2 - 2*lb
	d3 := fix(clampf(f3, 0, 2))
	f4 := lb * f3 / lg
	d4 := -fix(clampf(f4, 0, 2))
	t := &ycbcrTables{}
	for i, x := 0, int32(-128); i < 256; i, x = i+1, x+1 {
		cr := int32(clampf(code2v(x, float32(rbw[4])-128, float32(rbw[5])-128, 127), -128*32, 128*32))
		cb := int32(clampf(code2v(x, float32(rbw[2])-128, float32(rbw[3])-128, 127), -128*32, 128*32))
		t.crR[i] = (d1*cr + 1<<(shift-1)) >> shift
		t.cbB[i] = (d3*cb + 1<<(shift-1)) >> shift
		t.crG[i] = d2 * cr
		t.cbG[i] = d4*cb + 1<<(shift-1)
		t.y[i] = int32(clampf(code2v(x+128, float32(rbw[0]), float32(rbw[1]), 255), -128*32, 128*32))
	}
	return t
}

func (t *ycbcrTables) rgb(y, cb, cr byte) (byte, byte, byte) {
	c := func(v int32) byte { return byte(max(0, min(v, 255))) }
	yy := t.y[y]
	return c(yy + t.crR[cr]), c(yy + (t.cbG[cb]+t.crG[cr])>>16), c(yy + t.cbB[cb])
}

// ycbcrToRGB converts subsampled 8-bit YCbCr data units to RGB the way
// libtiff's RGBA interface does: each chroma pair applies to its whole data
// unit (no interpolation).
func (img *Image) ycbcrToRGB(raw []byte, out *block) {
	sh, sv := img.ycbcrSub[0], img.ycbcrSub[1]
	t := newYCbCrTables(img.ycbcrCoeffs, img.refBW())
	unitsX := (out.w + sh - 1) / sh
	unitSize := sh*sv + 2
	for uy := 0; uy*sv < out.h; uy++ {
		for ux := 0; ux < unitsX; ux++ {
			u := (uy*unitsX + ux) * unitSize
			if u+unitSize > len(raw) {
				return
			}
			cb, cr := raw[u+sh*sv], raw[u+sh*sv+1]
			for j := 0; j < sv; j++ {
				y := uy*sv + j
				if y >= out.h {
					break
				}
				for i := 0; i < sh; i++ {
					x := ux*sh + i
					if x >= out.w {
						break
					}
					o := (y*out.w + x) * 3
					out.data[o], out.data[o+1], out.data[o+2] = t.rgb(raw[u+j*sh+i], cb, cr)
				}
			}
		}
	}
}

// cmykToRGBA converts 8-bit CMYK pixels in place to RGBA like libtiff's
// RGBA interface, which GDAL uses for CMYK files by default.
func cmykToRGBA(d []byte) {
	for i := 0; i+3 < len(d); i += 4 {
		k := 255 - int(d[i+3])
		d[i] = byte(k * (255 - int(d[i])) / 255)
		d[i+1] = byte(k * (255 - int(d[i+1])) / 255)
		d[i+2] = byte(k * (255 - int(d[i+2])) / 255)
		d[i+3] = 255
	}
}

// refBW returns ReferenceBlackWhite with libtiff's default.
func (img *Image) refBW() [6]float64 {
	rbw := [6]float64{0, 255, 128, 255, 128, 255}
	if len(img.refBlackWhite) == 6 {
		copy(rbw[:], img.refBlackWhite)
	}
	return rbw
}
