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

func decodePackBits(dst, src []byte, p *Params) error {
	out, i := 0, 0
	defer func() { shortStream(p, "packbits", out, dst) }()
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
// treats that as zero padding. It is reported in p.Recovered.
func readFull(r io.Reader, dst []byte, name string, p *Params) error {
	n, err := io.ReadFull(r, dst)
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		shortStream(p, name, n, dst)
		return nil
	}
	if name == "zstd" {
		return zstdFailure(name, err)
	}
	return corrupt(name, "%v", err)
}

func decodeDeflate(dst, src []byte, p *Params) error {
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
		err := readFull(zr, dst, "deflate", p)
		zlibPool.Put(zr)
		return err
	}
	// Raw deflate stream without zlib wrapper.
	fr := flate.NewReader(br)
	defer func() { _ = fr.Close() }()
	return readFull(fr, dst, "deflate", p)
}

var (
	zstdOnce sync.Once
	zstdDec  *zstd.Decoder
	zstdErr  error
)

// zstdMaxMemory bounds what the zstd decoder allocates when Params.MaxBytes
// sets no limit.
const zstdMaxMemory = 1 << 31

func initZSTD() {
	// The cap limit makes DecodeAll stop at cap(dst) instead of growing
	// the output beyond the block.
	zstdDec, zstdErr = zstd.NewReader(nil, zstd.WithDecoderConcurrency(0), zstd.WithDecoderMaxMemory(zstdMaxMemory),
		zstd.WithDecodeAllCapLimit(true))
}

func decodeZSTD(dst, src []byte, p *Params) error {
	zstdOnce.Do(initZSTD)
	if zstdErr != nil {
		return zstdErr
	}
	// With the cap limit DecodeAll writes into dst's array and never
	// reallocates, so there is nothing to copy back.
	out, err := zstdDec.DecodeAll(src, dst[:0:len(dst)])
	if err == nil {
		shortStream(p, "zstd", len(out), dst)
		return nil
	}
	// More data than the block holds, or a damaged stream. The cap
	// limit is reported as ErrDecoderSizeExceeded by the Go sequence
	// decoder but as an unexported "output bigger than max block size"
	// error by the amd64 assembly decoder, so the error cannot tell
	// the cases apart portably. Decode the start like libtiff,
	// streaming (only the window is allocated, the output stops at
	// len(dst)); the streaming decoder reports damage and window
	// overruns with its exported errors on every architecture.
	return decodeZSTDStream(dst, src, p)
}

// decodeZSTDStream fills dst with the start of a stream that holds more
// than len(dst) bytes. The window is bounded by p.MaxBytes.
func decodeZSTDStream(dst, src []byte, p *Params) error {
	window := uint64(zstdMaxMemory)
	if p != nil && p.MaxBytes > 0 {
		window = uint64(max(p.MaxBytes, zstd.MinWindowSize))
	}
	zr, err := zstd.NewReader(bytes.NewReader(src), zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true),
		zstd.WithDecoderMaxWindow(window), zstd.WithDecoderMaxMemory(window))
	if err != nil {
		return corrupt("zstd", "%v", err)
	}
	defer zr.Close()
	return readFull(zr, dst, "zstd", p)
}
