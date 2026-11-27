package codec

import (
	"bytes"
	"encoding/binary"
	"io"

	"github.com/klauspost/compress/zlib"

	"github.com/jobrunner/geotiff/lerc"
)

func init() { Register(LERC, decodeLERC) }

// decodeLERC decodes a LERC (Lerc2) block as GDAL writes it; see the
// package documentation of lerc for the layout rules implemented here.
func decodeLERC(dst, src []byte, p *Params) error {
	if len(p.LercParameters) >= 2 && p.LercParameters[1] != 0 {
		var err error
		if src, err = unwrapLERC(src, p.LercParameters[1]); err != nil {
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

// maxLercBytes bounds the size of a decompressed LERC stream.
const maxLercBytes = 1 << 30

// unwrapLERC removes the additional Deflate (1) or Zstandard (2) layer
// GDAL may put around the Lerc2 blobs.
func unwrapLERC(src []byte, kind uint32) ([]byte, error) {
	switch kind {
	case 1:
		zr, err := zlib.NewReader(bytes.NewReader(src))
		if err != nil {
			return nil, corrupt("lerc", "deflate: %v", err)
		}
		defer func() { _ = zr.Close() }()
		out, err := io.ReadAll(io.LimitReader(zr, maxLercBytes))
		if err != nil {
			return nil, corrupt("lerc", "deflate: %v", err)
		}
		return out, nil
	case 2:
		zstdOnce.Do(initZSTD)
		if zstdErr != nil {
			return nil, zstdErr
		}
		out, err := zstdDec.DecodeAll(src, nil)
		if err != nil {
			return nil, corrupt("lerc", "zstd: %v", err)
		}
		return out, nil
	}
	return nil, corrupt("lerc", "unknown additional compression %d", kind)
}
