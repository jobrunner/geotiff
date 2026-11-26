package codec

import (
	"bytes"
	"image/jpeg"
)

// OJPEGTables holds the old-style JPEG (TIFF 6.0 section 22) information a
// block decoder needs. Either Interchange is set, meaning every block is a
// complete JPEG stream (JPEGInterchangeFormat), or a baseline JPEG header is
// synthesized from the table tags, the way libtiff's OJPEG codec does.
type OJPEGTables struct {
	Interchange bool
	Q           [][]byte // 64-byte quantization tables (zig-zag order)
	DC, AC      [][]byte // Huffman tables: 16 code counts followed by values
	Restart     int      // JPEGRestartInterval
	SubH, SubV  int      // YCbCr subsampling of the luma component
}

func init() { Register(OJPEG, decodeOJPEG) }

func decodeOJPEG(dst, src []byte, p *Params) error {
	t := p.OJPEG
	if t == nil {
		return unsupported("ojpeg", "missing JPEG tables")
	}
	if p.BitsPerSample != 8 {
		return unsupported("ojpeg", "%d-bit JPEG", p.BitsPerSample)
	}
	stream := src
	if !t.Interchange {
		stream = ojpegStream(src, p, t)
	}
	img, err := jpeg.Decode(bytes.NewReader(stream))
	if err != nil {
		if _, ok := err.(jpeg.UnsupportedError); ok {
			return unsupported("ojpeg", "%v", err)
		}
		return corrupt("ojpeg", "%v", err)
	}
	return copyImage(dst, img, p, "jpeg")
}

// ojpegStream builds SOI, DQT, DHT, DRI, SOF0 and SOS segments in front of
// the entropy coded block data.
func ojpegStream(src []byte, p *Params, t *OJPEGTables) []byte {
	var b bytes.Buffer
	seg := func(marker byte, body []byte) {
		b.Write([]byte{0xFF, marker, byte((len(body) + 2) >> 8), byte(len(body) + 2)})
		b.Write(body)
	}
	b.Write([]byte{0xFF, 0xD8})
	for i, q := range t.Q {
		if len(q) >= 64 {
			seg(0xDB, append([]byte{byte(i)}, q[:64]...))
		}
	}
	for i, h := range t.DC {
		seg(0xC4, append([]byte{byte(i)}, h...))
	}
	for i, h := range t.AC {
		seg(0xC4, append([]byte{0x10 | byte(i)}, h...))
	}
	if t.Restart > 0 {
		seg(0xDD, []byte{byte(t.Restart >> 8), byte(t.Restart)})
	}
	nc := p.SamplesPerPixel
	sof := []byte{8, byte(p.Height >> 8), byte(p.Height), byte(p.Width >> 8), byte(p.Width), byte(nc)}
	sos := []byte{byte(nc)}
	for c := 0; c < nc; c++ {
		h, v := 1, 1
		if c == 0 && nc == 3 {
			h, v = max(1, t.SubH), max(1, t.SubV)
		}
		tbl := min(c, len(t.Q)-1)
		sof = append(sof, byte(c+1), byte(h<<4|v), byte(max(0, tbl)))
		dc, ac := min(c, len(t.DC)-1), min(c, len(t.AC)-1)
		sos = append(sos, byte(c+1), byte(max(0, dc)<<4|max(0, ac)))
	}
	// Baseline JPEG allows two Huffman tables per class; OJPEG files often
	// carry one per component, which extended sequential (SOF1) permits.
	sofMarker := byte(0xC0)
	if len(t.DC) > 2 || len(t.AC) > 2 || len(t.Q) > 2 {
		sofMarker = 0xC1
	}
	seg(sofMarker, sof)
	seg(0xDA, append(sos, 0, 63, 0))
	b.Write(src)
	if len(src) < 2 || src[len(src)-2] != 0xFF || src[len(src)-1] != 0xD9 {
		b.Write([]byte{0xFF, 0xD9})
	}
	return b.Bytes()
}
