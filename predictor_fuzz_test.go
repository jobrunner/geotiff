package geotiff

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"
	"time"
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
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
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
