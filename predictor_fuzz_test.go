package geotiff

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"
)

// predictorSampleFormats are the SampleFormat values FuzzPredictor picks
// from: unsigned and signed integers, IEEE floats and the complex types.
var predictorSampleFormats = []uint16{SampleFormatUint, SampleFormatInt, SampleFormatIEEEFP, SampleFormatComplexInt, SampleFormatComplexIEEEFP}

// appendByteOrder is a byte order that can also append values.
type appendByteOrder interface {
	binary.ByteOrder
	binary.AppendByteOrder
}

// predictorTIFF writes an uncompressed classic TIFF in byte order bo with
// one strip per plane. strips holds the stored bytes of each strip as they
// are, so a strip may be shorter or longer than the image needs.
func predictorTIFF(bo appendByteOrder, w, h, spp, bits int, sampleFormat, predictor, planar uint16, strips [][]byte) []byte {
	buf := &bytes.Buffer{}
	if bo == appendByteOrder(binary.BigEndian) {
		buf.Write([]byte{'M', 'M', 0, 42, 0, 0, 0, 0})
	} else {
		buf.Write([]byte{'I', 'I', 42, 0, 0, 0, 0, 0})
	}
	var offs, cnts []uint64
	for _, s := range strips {
		align(buf)
		offs = append(offs, uint64(buf.Len()))
		cnts = append(cnts, uint64(len(s)))
		buf.Write(s)
	}
	rep := func(v uint64) []uint64 {
		out := make([]uint64, spp)
		for i := range out {
			out[i] = v
		}
		return out
	}
	entries := []testEntry{
		{TagImageWidth, uint16(TypeLong), []uint64{uint64(w)}},
		{TagImageLength, uint16(TypeLong), []uint64{uint64(h)}},
		{TagBitsPerSample, uint16(TypeShort), rep(uint64(bits))},
		{TagCompression, uint16(TypeShort), []uint64{1}},
		{TagPhotometricInterpretation, uint16(TypeShort), []uint64{1}},
		{TagStripOffsets, uint16(TypeLong), offs},
		{TagSamplesPerPixel, uint16(TypeShort), []uint64{uint64(spp)}},
		{TagRowsPerStrip, uint16(TypeLong), []uint64{uint64(h)}},
		{TagStripByteCounts, uint16(TypeLong), cnts},
		{TagPlanarConfiguration, uint16(TypeShort), []uint64{uint64(planar)}},
		{TagPredictor, uint16(TypeShort), []uint64{uint64(predictor)}},
		{TagSampleFormat, uint16(TypeShort), rep(uint64(sampleFormat))},
	}
	vals := make([][]byte, len(entries))
	ext := make([]uint32, len(entries))
	for i, e := range entries {
		var b []byte
		for _, v := range e.vals {
			if e.typ == uint16(TypeShort) {
				b = bo.AppendUint16(b, uint16(v))
			} else {
				b = bo.AppendUint32(b, uint32(v))
			}
		}
		vals[i] = b
		if len(b) > 4 {
			align(buf)
			ext[i] = uint32(buf.Len())
			buf.Write(b)
		}
	}
	align(buf)
	ifdOff := buf.Len()
	buf.Write(bo.AppendUint16(nil, uint16(len(entries))))
	for i, e := range entries {
		var ent [12]byte
		bo.PutUint16(ent[0:], e.id)
		bo.PutUint16(ent[2:], e.typ)
		bo.PutUint32(ent[4:], uint32(len(e.vals)))
		if len(vals[i]) > 4 {
			bo.PutUint32(ent[8:], ext[i])
		} else {
			copy(ent[8:], vals[i])
		}
		buf.Write(ent[:])
	}
	buf.Write([]byte{0, 0, 0, 0})
	data := buf.Bytes()
	bo.PutUint32(data[4:], uint32(ifdOff))
	return data
}

// FuzzPredictor decodes uncompressed strips with arbitrary predictor,
// sample format, bit depth, samples per pixel, planar configuration and
// byte order, and strips that may be too short or too long. The horizontal
// and floating point predictors run after every codec, so the strip bytes
// stand for the output of any decompressor. Nothing may panic, and a read
// without error must return a raster of the requested size.
func FuzzPredictor(f *testing.F) {
	ramp := make([]byte, 4096)
	for i := range ramp {
		ramp[i] = byte(i * 7)
	}
	// flags: bit 0 big-endian, bit 1 planar separate.
	for _, s := range []struct {
		w, h, spp, bits, sf, pred, flags uint8
	}{
		{15, 3, 0, 8, 0, 2, 0},  // 16 x 4 Byte, horizontal
		{15, 3, 2, 16, 1, 2, 1}, // 3 band Int16 big-endian, horizontal
		{15, 3, 0, 32, 2, 3, 0}, // Float32, floating point
		{15, 3, 1, 64, 2, 3, 3}, // 2 band Float64 big-endian planar, floating point
		{15, 3, 0, 16, 2, 3, 0}, // Float16, floating point
		{15, 3, 0, 24, 2, 3, 1}, // Float24 big-endian, floating point
		{15, 3, 0, 32, 3, 2, 0}, // CInt16, horizontal
		{15, 3, 3, 64, 0, 2, 2}, // 4 band UInt64 planar, horizontal
		{15, 3, 0, 12, 0, 2, 0}, // 12 bit, horizontal (unsupported)
	} {
		rowBytes := (int(s.w+1)*int(s.spp+1)*int(s.bits) + 7) / 8
		f.Add(ramp[:rowBytes*int(s.h+1)], s.w, s.h, s.spp, s.bits, s.sf, s.pred, s.flags)
	}
	f.Fuzz(func(t *testing.T, data []byte, w, h, spp, bits, sf, pred, flags uint8) {
		width, height, samples := int(w)%64+1, int(h)%16+1, int(spp)%4+1
		var bo appendByteOrder = binary.LittleEndian
		if flags&1 != 0 {
			bo = binary.BigEndian
		}
		planar := uint16(1)
		strips := [][]byte{data}
		if flags&2 != 0 {
			planar = 2
			strips = strips[:0]
			n := len(data) / samples
			for i := range samples {
				strips = append(strips, data[i*n:(i+1)*n])
			}
		}
		file := predictorTIFF(bo, width, height, samples, int(bits)%65,
			predictorSampleFormats[int(sf)%len(predictorSampleFormats)], uint16(pred%4), planar, strips)
		ctx, done := fuzzContext(t)
		defer done()
		checkPredictorRoundTrip(ctx, t, data, bo, width, height, samples, int(bits)%65,
			predictorSampleFormats[int(sf)%len(predictorSampleFormats)], uint16(pred%4))
		ds, err := Open(ctx, bytes.NewReader(file), int64(len(file)), WithCache(NewCache(1<<20)), WithMaxOperationBytes(1<<20))
		if err != nil {
			return
		}
		defer ds.Close()
		ds.SamplePixel(ctx, width-1, height-1)
		r, err := ds.ReadWindow(ctx, Window{Width: width, Height: height})
		if err != nil {
			return
		}
		if r.Width != width || r.Height != height || r.Bands != samples {
			t.Fatalf("raster %d x %d x %d, want %d x %d x %d", r.Width, r.Height, r.Bands, width, height, samples)
		}
		if len(r.Data) != width*height*samples*r.DataType.Size() {
			t.Fatalf("raster data of %d bytes for %d x %d x %d %s", len(r.Data), width, height, samples, r.DataType)
		}
	})
}

// checkPredictorRoundTrip takes the first bytes of data as little-endian
// samples of a pixel interleaved image, applies the predictor forward as
// libtiff's horizontal differencing and fpDiff do, and checks that
// decoding the encoded strip gives the samples back. It covers the
// horizontal predictor on 8, 16, 32 and 64-bit integers and the
// floating point predictor on 32 and 64-bit floats; other combinations
// return without a check.
func checkPredictorRoundTrip(ctx context.Context, t *testing.T, data []byte, bo appendByteOrder, w, h, spp, bits int, sampleFormat, predictor uint16) {
	t.Helper()
	switch {
	case predictor == PredictorHorizontal && (sampleFormat == SampleFormatUint || sampleFormat == SampleFormatInt) && (bits == 8 || bits == 16 || bits == 32 || bits == 64):
	case predictor == PredictorFloatingPoint && sampleFormat == SampleFormatIEEEFP && (bits == 32 || bits == 64):
	default:
		return
	}
	bps := bits / 8
	rowWords := w * spp
	rowBytes := rowWords * bps
	if len(data) < rowBytes*h {
		return
	}
	orig := data[:rowBytes*h]
	enc := make([]byte, len(orig))
	for y := range h {
		src, dst := orig[y*rowBytes:(y+1)*rowBytes], enc[y*rowBytes:(y+1)*rowBytes]
		if predictor == PredictorHorizontal {
			le := binary.LittleEndian
			word := func(i int) uint64 {
				switch bps {
				case 1:
					return uint64(src[i])
				case 2:
					return uint64(le.Uint16(src[2*i:]))
				case 4:
					return uint64(le.Uint32(src[4*i:]))
				}
				return le.Uint64(src[8*i:])
			}
			for i := range rowWords {
				d := word(i)
				if i >= spp {
					d -= word(i - spp)
				}
				switch bps {
				case 1:
					dst[i] = byte(d)
				case 2:
					bo.PutUint16(dst[2*i:], uint16(d))
				case 4:
					bo.PutUint32(dst[4*i:], uint32(d))
				default:
					bo.PutUint64(dst[8*i:], d)
				}
			}
			continue
		}
		// fpDiff: byte planes, most significant first, then bytes
		// differenced with a stride of samples per pixel.
		for c := range rowWords {
			for k := range bps {
				dst[k*rowWords+c] = src[c*bps+bps-1-k]
			}
		}
		for i := len(dst) - 1; i >= spp; i-- {
			dst[i] -= dst[i-spp]
		}
	}
	file := predictorTIFF(bo, w, h, spp, bits, sampleFormat, predictor, 1, [][]byte{enc})
	ds, err := Open(ctx, bytes.NewReader(file), int64(len(file)), WithCache(NewCache(1<<20)), WithMaxOperationBytes(1<<20))
	if err != nil {
		t.Fatalf("open of an encoded %d x %d x %d image of %d bits, predictor %d: %v", w, h, spp, bits, predictor, err)
	}
	defer ds.Close()
	r, err := ds.ReadWindow(ctx, Window{Width: w, Height: h})
	if err != nil {
		t.Fatalf("read of an encoded %d x %d x %d image of %d bits, predictor %d: %v", w, h, spp, bits, predictor, err)
	}
	if !bytes.Equal(r.Data, orig) {
		t.Fatalf("%d x %d x %d image of %d bits, predictor %d, byte order %v: decoded samples differ from the original", w, h, spp, bits, predictor, bo)
	}
}
