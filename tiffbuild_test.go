package geotiff

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// testIFD describes one image of a synthetic little-endian classic TIFF:
// uncompressed, a single strip, every sample set to fill.
type testIFD struct {
	w, h, spp, bits int
	sampleFormat    uint16 // 0: tag omitted
	subfileType     uint32
	photometric     uint16
	fill            uint64
	subIFDs         []testIFD
	rawSubIFDs      []uint64 // offsets listed in the SubIFDs tag as they are
	nodata          string   // GDAL_NODATA tag, omitted when empty
	compression     uint16   // 0: uncompressed
	strip           []byte   // stored strip bytes instead of the fill pattern
}

type testEntry struct {
	id, typ uint16
	vals    []uint64
}

// buildTIFF writes the top-level IFDs in order, chained by their next
// pointers. SubIFDs are written before their parent and listed in its
// SubIFDs tag.
func buildTIFF(t testing.TB, ifds ...testIFD) []byte {
	t.Helper()
	buf := &bytes.Buffer{}
	buf.Write([]byte{'I', 'I', 42, 0, 0, 0, 0, 0})
	prevNext := 4
	for _, d := range ifds {
		off := writeTestIFD(t, buf, d)
		binary.LittleEndian.PutUint32(buf.Bytes()[prevNext:], uint32(off))
		prevNext = off + 2 + 12*testEntryCount(d)
	}
	return buf.Bytes()
}

func testEntryCount(d testIFD) int {
	n := 10
	if d.sampleFormat != 0 {
		n++
	}
	if len(d.subIFDs) > 0 || len(d.rawSubIFDs) > 0 {
		n++
	}
	if d.nodata != "" {
		n++
	}
	return n
}

// writeTestIFD appends the pixel data, the SubIFDs and the directory of d
// and returns the offset of the directory.
func writeTestIFD(t testing.TB, buf *bytes.Buffer, d testIFD) int {
	t.Helper()
	var subs []uint64
	for _, s := range d.subIFDs {
		off := writeTestIFD(t, buf, s)
		subs = append(subs, uint64(off))
	}
	subs = append(subs, d.rawSubIFDs...)
	align(buf)
	bps := (d.bits + 7) / 8
	rowBytes := (d.w*d.spp*d.bits + 7) / 8
	n := rowBytes * d.h
	dataOff := buf.Len()
	px := make([]byte, n)
	switch {
	case d.bits < 8:
		for i := range px {
			if d.fill != 0 {
				px[i] = 0xff
			}
		}
	default:
		for i := 0; i+bps <= n; i += bps {
			for k := 0; k < bps; k++ {
				px[i+k] = byte(d.fill >> (8 * k))
			}
		}
	}
	if d.strip != nil {
		px, n = d.strip, len(d.strip)
	}
	buf.Write(px)
	compression := uint64(1)
	if d.compression != 0 {
		compression = uint64(d.compression)
	}
	rep := func(v uint64) []uint64 {
		out := make([]uint64, d.spp)
		for i := range out {
			out[i] = v
		}
		return out
	}
	entries := []testEntry{
		{TagNewSubfileType, uint16(TypeLong), []uint64{uint64(d.subfileType)}},
		{TagImageWidth, uint16(TypeLong), []uint64{uint64(d.w)}},
		{TagImageLength, uint16(TypeLong), []uint64{uint64(d.h)}},
		{TagBitsPerSample, uint16(TypeShort), rep(uint64(d.bits))},
		{TagCompression, uint16(TypeShort), []uint64{compression}},
		{TagPhotometricInterpretation, uint16(TypeShort), []uint64{uint64(d.photometric)}},
		{TagStripOffsets, uint16(TypeLong), []uint64{uint64(dataOff)}},
		{TagSamplesPerPixel, uint16(TypeShort), []uint64{uint64(d.spp)}},
		{TagRowsPerStrip, uint16(TypeLong), []uint64{uint64(d.h)}},
		{TagStripByteCounts, uint16(TypeLong), []uint64{uint64(n)}},
	}
	if len(subs) > 0 {
		entries = append(entries, testEntry{TagSubIFDs, uint16(TypeLong), subs})
	}
	if d.sampleFormat != 0 {
		entries = append(entries, testEntry{TagSampleFormat, uint16(TypeShort), rep(uint64(d.sampleFormat))})
	}
	if d.nodata != "" {
		var vals []uint64
		for _, c := range []byte(d.nodata + "\x00") {
			vals = append(vals, uint64(c))
		}
		entries = append(entries, testEntry{TagGDALNoData, uint16(TypeASCII), vals})
	}
	// Out of line values first, then the directory.
	payload := make([][]byte, len(entries))
	extOff := make([]int, len(entries))
	for i, e := range entries {
		size := 2
		switch e.typ {
		case uint16(TypeLong):
			size = 4
		case uint16(TypeASCII):
			size = 1
		}
		b := make([]byte, size*len(e.vals))
		for k, v := range e.vals {
			switch size {
			case 1:
				b[k] = byte(v)
			case 2:
				binary.LittleEndian.PutUint16(b[2*k:], uint16(v))
			default:
				binary.LittleEndian.PutUint32(b[4*k:], uint32(v))
			}
		}
		payload[i] = b
		if len(b) > 4 {
			align(buf)
			extOff[i] = buf.Len()
			buf.Write(b)
		}
	}
	align(buf)
	off := buf.Len()
	var hdr [2]byte
	binary.LittleEndian.PutUint16(hdr[:], uint16(len(entries)))
	buf.Write(hdr[:])
	for i, e := range entries {
		var ent [12]byte
		binary.LittleEndian.PutUint16(ent[0:], e.id)
		binary.LittleEndian.PutUint16(ent[2:], e.typ)
		binary.LittleEndian.PutUint32(ent[4:], uint32(len(e.vals)))
		if len(payload[i]) > 4 {
			binary.LittleEndian.PutUint32(ent[8:], uint32(extOff[i]))
		} else {
			copy(ent[8:], payload[i])
		}
		buf.Write(ent[:])
	}
	buf.Write([]byte{0, 0, 0, 0}) // next IFD, patched by buildTIFF
	if len(entries) != testEntryCount(d) {
		t.Fatalf("entry count %d, expected %d", len(entries), testEntryCount(d))
	}
	return off
}

func align(buf *bytes.Buffer) {
	if buf.Len()%2 != 0 {
		buf.WriteByte(0)
	}
}

// openBuilt opens a synthetic TIFF from memory with a private cache.
func openBuilt(t testing.TB, data []byte, opts ...Option) *Dataset {
	t.Helper()
	opts = append([]Option{WithCache(NewCache(1 << 20))}, opts...)
	ds, err := Open(bg, bytes.NewReader(data), int64(len(data)), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	return ds
}
