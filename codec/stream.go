package codec

import (
	"bytes"
	"errors"
	"io"
	"sync"

	"github.com/klauspost/compress/flate"
	"github.com/klauspost/compress/zlib"
	"github.com/klauspost/compress/zstd"
)

func decodePackBits(dst, src []byte, _ *Params) error {
	out, i := 0, 0
	for i < len(src) && out < len(dst) {
		n := int(int8(src[i]))
		i++
		switch {
		case n >= 0:
			cnt := n + 1
			if i+cnt > len(src) {
				cnt = len(src) - i
			}
			out += copy(dst[out:], src[i:i+cnt])
			i += cnt
		case n != -128:
			if i >= len(src) {
				return nil
			}
			b := src[i] //nolint:gosec // G602: i < len(src) is checked just above
			i++
			for k := 0; k < 1-n && out < len(dst); k++ {
				dst[out] = b
				out++
			}
		}
	}
	return nil
}

var zlibPool sync.Pool

// readFull fills dst from r. Running out of input early is not an error:
// writers occasionally store fewer bytes than the block size, and libtiff
// treats that as zero padding.
func readFull(r io.Reader, dst []byte, name string) error {
	_, err := io.ReadFull(r, dst)
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil
	}
	return corrupt(name, "%v", err)
}

func decodeDeflate(dst, src []byte, _ *Params) error {
	br := bytes.NewReader(src)
	if len(src) >= 2 && src[0]&0x0f == 8 && (uint16(src[0])<<8|uint16(src[1]))%31 == 0 {
		var zr io.ReadCloser
		if v := zlibPool.Get(); v != nil {
			zr = v.(io.ReadCloser)
			if err := zr.(zlib.Resetter).Reset(br, nil); err != nil {
				return corrupt("deflate", "%v", err)
			}
		} else {
			var err error
			if zr, err = zlib.NewReader(br); err != nil {
				return corrupt("deflate", "%v", err)
			}
		}
		err := readFull(zr, dst, "deflate")
		zlibPool.Put(zr)
		return err
	}
	// Raw deflate stream without zlib wrapper.
	fr := flate.NewReader(br)
	defer func() { _ = fr.Close() }()
	return readFull(fr, dst, "deflate")
}

var (
	zstdOnce sync.Once
	zstdDec  *zstd.Decoder
	zstdErr  error
)

func initZSTD() {
	zstdDec, zstdErr = zstd.NewReader(nil, zstd.WithDecoderConcurrency(0), zstd.WithDecoderMaxMemory(1<<31))
}

func decodeZSTD(dst, src []byte, _ *Params) error {
	zstdOnce.Do(initZSTD)
	if zstdErr != nil {
		return zstdErr
	}
	out, err := zstdDec.DecodeAll(src, dst[:0:len(dst)])
	if err != nil && len(out) == 0 {
		return corrupt("zstd", "%v", err)
	}
	if len(out) > 0 && &out[0] != &dst[0] {
		copy(dst, out)
	}
	return nil
}
