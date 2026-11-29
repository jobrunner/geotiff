package tile

import (
	"bytes"
	"encoding/binary"
	"math"
	"sort"
	"testing"

	"github.com/jobrunner/geotiff"
)

// synth describes a small uncompressed GeoTIFF built in memory: every
// pixel carries the same sample values.
type synth struct {
	w, h        int
	bits        int     // bits per sample, 0 means 8
	format      uint16  // SampleFormat tag, omitted when 0
	pixel       []byte  // one pixel, len = samples per pixel * bits / 8
	alpha       bool    // last sample is unassociated alpha
	nodata      string  // GDAL_NODATA text, empty for none
	west, north float64 // tie point of the upper left corner, degrees
	res         float64 // pixel size in degrees
	geographic  bool    // add a GeoKeyDirectory for EPSG:4326
	photometric uint16
	data        []byte // all pixels, row by row; replaces pixel when set
}

type synthEntry struct {
	tag, typ uint16
	count    int
	data     []byte
}

func (s synth) build(t testing.TB) []byte {
	t.Helper()
	bits := s.bits
	if bits == 0 {
		bits = 8
	}
	spp := len(s.pixel) * 8 / bits
	px := bytes.Repeat(s.pixel, s.w*s.h)
	if s.data != nil {
		px = s.data
	}
	shorts := func(v ...uint16) []byte {
		b := make([]byte, 2*len(v))
		for i, x := range v {
			binary.LittleEndian.PutUint16(b[2*i:], x)
		}
		return b
	}
	longs := func(v ...uint32) []byte {
		b := make([]byte, 4*len(v))
		for i, x := range v {
			binary.LittleEndian.PutUint32(b[4*i:], x)
		}
		return b
	}
	doubles := func(v ...float64) []byte {
		b := make([]byte, 8*len(v))
		for i, x := range v {
			binary.LittleEndian.PutUint64(b[8*i:], math.Float64bits(x))
		}
		return b
	}
	bps := make([]uint16, spp)
	for i := range bps {
		bps[i] = uint16(bits)
	}
	photo := s.photometric
	if photo == 0 {
		photo = 1
	}
	var buf bytes.Buffer
	buf.Write([]byte{'I', 'I', 42, 0, 8, 0, 0, 0})
	buf.Write(px)
	if buf.Len()%2 != 0 {
		buf.WriteByte(0)
	}
	dataOff := uint32(8)
	es := []synthEntry{
		{256, 4, 1, longs(uint32(s.w))},
		{257, 4, 1, longs(uint32(s.h))},
		{258, 3, spp, shorts(bps...)},
		{259, 3, 1, shorts(1)},
		{262, 3, 1, shorts(photo)},
		{273, 4, 1, longs(dataOff)},
		{277, 3, 1, shorts(uint16(spp))},
		{278, 4, 1, longs(uint32(s.h))},
		{279, 4, 1, longs(uint32(len(px)))},
		{33550, 12, 3, doubles(s.res, s.res, 0)},
		{33922, 12, 6, doubles(0, 0, 0, s.west, s.north, 0)},
	}
	if s.alpha {
		es = append(es, synthEntry{338, 3, 1, shorts(2)})
	}
	if s.format != 0 {
		f := make([]uint16, spp)
		for i := range f {
			f[i] = s.format
		}
		es = append(es, synthEntry{339, 3, spp, shorts(f...)})
	}
	if s.geographic {
		es = append(es, synthEntry{34735, 3, 12, shorts(1, 1, 0, 3, 1024, 0, 1, 2, 1025, 0, 1, 1, 2048, 0, 1, 4326)})
	}
	if s.nodata != "" {
		es = append(es, synthEntry{42113, 2, len(s.nodata) + 1, append([]byte(s.nodata), 0)})
	}
	sort.Slice(es, func(i, j int) bool { return es[i].tag < es[j].tag })
	ext := make([]uint32, len(es))
	for i, e := range es {
		if len(e.data) > 4 {
			ext[i] = uint32(buf.Len())
			buf.Write(e.data)
			if buf.Len()%2 != 0 {
				buf.WriteByte(0)
			}
		}
	}
	ifd := uint32(buf.Len())
	buf.Write(shorts(uint16(len(es))))
	for i, e := range es {
		var ent [12]byte
		binary.LittleEndian.PutUint16(ent[0:], e.tag)
		binary.LittleEndian.PutUint16(ent[2:], e.typ)
		binary.LittleEndian.PutUint32(ent[4:], uint32(e.count))
		if len(e.data) > 4 {
			binary.LittleEndian.PutUint32(ent[8:], ext[i])
		} else {
			copy(ent[8:], e.data)
		}
		buf.Write(ent[:])
	}
	buf.Write([]byte{0, 0, 0, 0})
	out := buf.Bytes()
	binary.LittleEndian.PutUint32(out[4:], ifd)
	return out
}

func (s synth) open(t testing.TB) *geotiff.Dataset {
	t.Helper()
	data := s.build(t)
	ds, err := geotiff.Open(bg, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	return ds
}

// TestAutoRampExactNoData checks that AutoRamp compares UInt64 samples with
// the nodata value as integers: MaxUint64 is valid next to the nodata value
// MaxUint64-1, although both are 2^64 as float64.
func TestAutoRampExactNoData(t *testing.T) {
	px := binary.LittleEndian.AppendUint64(nil, math.MaxUint64)
	ds := synth{w: 4, h: 4, bits: 64, format: 1, pixel: px, nodata: "18446744073709551614",
		west: 10, north: 50, res: 0.01, geographic: true}.open(t)
	r, err := AutoRamp(bg, ds)
	if err != nil {
		t.Fatalf("AutoRamp: %v", err)
	}
	if r.Min != math.MaxUint64 || r.Max != math.MaxUint64 {
		t.Errorf("ramp %g..%g, want %g", r.Min, r.Max, float64(math.MaxUint64))
	}
}
