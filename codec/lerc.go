package codec

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"

	"github.com/klauspost/compress/zlib"
	"github.com/klauspost/compress/zstd"

	"github.com/jobrunner/geotiff/lerc"
)

func init() { Register(LERC, decodeLERC) }

// decodeLERC decodes a LERC (Lerc2) block as GDAL writes it; see the
// package documentation of lerc for the layout rules implemented here.
// Invalid float pixels are filled with NaN as GDAL does, and the LERC masks
// are reported in p.Valid. For byte data with unassociated alpha the mask
// becomes the alpha sample and p.Valid stays nil.
func decodeLERC(dst, src []byte, p *Params) error {
	if len(p.LercParameters) >= 2 && p.LercParameters[1] != 0 {
		var err error
		if src, err = unwrapLERC(src, p.LercParameters[1], p); err != nil {
			return err
		}
	}
	info, err := lerc.GetInfo(src)
	if err != nil {
		return corrupt("lerc", "%v", err)
	}
	if info.Width != p.Width || info.Height != p.Height {
		return corrupt("lerc", "blob is %dx%d, block is %dx%d", info.Width, info.Height, p.Width, p.Height)
	}
	blobs, err := lerc.Decode(src)
	if err != nil {
		return corrupt("lerc", "%v", err)
	}
	spp := p.SamplesPerPixel
	ss := (p.BitsPerSample + 7) / 8
	n := p.Width * p.Height
	isFloat := p.SampleFormat == 3
	bo := p.ByteOrder
	if bo == nil {
		bo = binary.LittleEndian
	}
	putNaN := func(off int) {
		switch ss {
		case 4:
			bo.PutUint32(dst[off:], 0x7FC00000)
		case 8:
			bo.PutUint64(dst[off:], 0x7FF8000000000000)
		}
	}
	b0 := blobs[0]
	if b0.DataType.Size() != ss {
		return corrupt("lerc", "blob type %v does not match %d-bit samples", b0.DataType, p.BitsPerSample)
	}
	switch {
	case len(blobs) == 1 && b0.Depth == spp:
		copy(dst, b0.Data)
		p.Valid = maskBitmap(n, b0.Mask)
		if isFloat && b0.Mask != nil {
			for i, v := range b0.Mask {
				if v == 0 {
					for s := 0; s < spp; s++ {
						putNaN((i*spp + s) * ss)
					}
				}
			}
		}
	case len(blobs) == 1 && b0.Depth == spp-1 && ss == 1:
		// Byte data with unassociated alpha: the alpha is the mask.
		d := b0.Depth
		for i := 0; i < n; i++ {
			copy(dst[i*spp:i*spp+d], b0.Data[i*d:(i+1)*d])
			if b0.Mask == nil || b0.Mask[i] != 0 {
				dst[i*spp+d] = 255
			}
		}
	case len(blobs) == spp && b0.Depth == 1:
		// One blob per sample, each with its own mask.
		masks := make([][]byte, len(blobs))
		for s, b := range blobs {
			masks[s] = b.Mask
		}
		p.Valid = maskBitmap(n, masks...)
		for s, b := range blobs {
			for i := 0; i < n && (i+1)*ss <= len(b.Data); i++ {
				off := (i*spp + s) * ss
				if isFloat && b.Mask != nil && b.Mask[i] == 0 {
					putNaN(off)
					continue
				}
				copy(dst[off:off+ss], b.Data[i*ss:(i+1)*ss])
			}
		}
	default:
		return corrupt("lerc", "%d blobs of depth %d for %d samples per pixel", len(blobs), b0.Depth, spp)
	}
	return nil
}

// maskBitmap builds the validity bitmap of Params.Valid from LERC masks of
// n pixels (one byte per pixel, 0 = invalid, nil = all valid). With several
// masks (one blob per sample) a pixel is valid when any sample is valid and
// invalid only when every sample is. This follows GDAL: libtiff applies
// each blob's mask to its own sample only (NaN fill), and GDAL's
// per-dataset rule for per-band invalidity (nodata, NODATA_VALUES) treats a
// pixel as missing only when all bands are; GDAL writes one blob per sample
// precisely to keep pixels in which only some samples are NaN. It returns
// nil when no pixel is invalid and allocates only when every mask marks
// some pixel invalid.
func maskBitmap(n int, masks ...[]byte) []uint64 {
	if len(masks) == 0 {
		return nil
	}
	for _, m := range masks {
		if m == nil || len(m) < n || bytes.IndexByte(m[:n], 0) < 0 {
			return nil // some sample is valid in every pixel
		}
	}
	valid := make([]uint64, (n+63)/64)
	for _, m := range masks {
		i := 0
		for ; i+8 <= n; i += 8 {
			valid[i>>6] |= nonZeroBits(binary.LittleEndian.Uint64(m[i:])) << (i & 63)
		}
		for ; i < n; i++ {
			if m[i] != 0 {
				valid[i>>6] |= 1 << (i & 63)
			}
		}
	}
	if len(masks) == 1 {
		return valid // the mask has a zero byte
	}
	for w, x := range valid {
		full := ^uint64(0)
		if r := n - w*64; r < 64 {
			full = 1<<r - 1
		}
		if x != full {
			return valid
		}
	}
	return nil // every pixel has a valid sample
}

// nonZeroBits returns a byte with bit k set when byte k of u (little-endian)
// is not zero.
func nonZeroBits(u uint64) uint64 {
	const lo7, hi = 0x7f7f7f7f7f7f7f7f, 0x8080808080808080
	t := (u | ((u & lo7) + lo7)) & hi // high bit of each non-zero byte
	return (t >> 7) * 0x0102040810204080 >> 56
}

// maxLercBytes bounds the size of a decompressed LERC stream.
const maxLercBytes = 1 << 30

// unwrapLERC removes the additional Deflate (1) or Zstandard (2) layer
// GDAL may put around the Lerc2 blobs. The output is bounded by
// maxLercBytes and p.MaxBytes.
func unwrapLERC(src []byte, kind uint32, p *Params) ([]byte, error) {
	limit := int64(maxLercBytes)
	if p.MaxBytes > 0 {
		limit = min(limit, int64(p.MaxBytes))
	}
	var r io.Reader
	switch kind {
	case 1:
		zr, err := zlib.NewReader(bytes.NewReader(src))
		if err != nil {
			return nil, corrupt("lerc", "deflate: %v", err)
		}
		defer func() { _ = zr.Close() }()
		r = zr
	case 2:
		if out, err := unwrapZSTDFrame(src, limit); !errors.Is(err, errZSTDStream) {
			return out, err
		}
		zr, err := zstd.NewReader(bytes.NewReader(src), zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true),
			zstd.WithDecoderMaxWindow(uint64(max(limit, zstd.MinWindowSize))))
		if err != nil {
			return nil, corrupt("lerc", "zstd: %v", err)
		}
		defer zr.Close()
		r = zr
	default:
		return nil, corrupt("lerc", "unknown additional compression %d", kind)
	}
	out, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		if kind == 2 {
			return nil, zstdFailure("lerc", err)
		}
		return nil, corrupt("lerc", "deflate: %v", err)
	}
	if int64(len(out)) > limit {
		return nil, tooLarge("lerc", "unwrapped stream exceeds %d bytes", limit)
	}
	return out, nil
}

// errZSTDStream tells unwrapLERC to take the streaming path.
var errZSTDStream = errors.New("zstd: stream without usable content size")

// unwrapZSTDFrame decodes a Zstandard stream whose first frame declares a
// content size within limit (GDAL compresses in one shot, which records
// it) with the shared decoder, into a buffer of exactly that size. It
// returns errZSTDStream when the stream needs the streaming path: no
// content size, or more data than the first frame declares.
func unwrapZSTDFrame(src []byte, limit int64) ([]byte, error) {
	var h zstd.Header
	if h.Decode(src) != nil || !h.HasFCS || h.FrameContentSize > uint64(limit) {
		return nil, errZSTDStream
	}
	zstdOnce.Do(initZSTD)
	if zstdErr != nil {
		return nil, zstdErr
	}
	// The shared decoder stops at the capacity (WithDecodeAllCapLimit).
	out, err := zstdDec.DecodeAll(src, make([]byte, 0, h.FrameContentSize))
	if err != nil {
		// More frames than the first declares, or damage: the amd64
		// assembly decoder reports the cap limit with an unexported error
		// (see decodeZSTD), so let the streaming path classify it.
		return nil, errZSTDStream
	}
	return out, nil
}
