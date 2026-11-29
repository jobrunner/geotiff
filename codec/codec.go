// Package codec holds the decompressors used to decode TIFF strips and tiles.
//
// All built-in decoders are pure Go. Additional schemes (for example JPEG XL,
// which has no mature pure-Go decoder yet) can be plugged in with Register.
package codec

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// TIFF compression tag values handled by the built-in decoders.
const (
	None         uint16 = 1
	CCITTRLE     uint16 = 2
	CCITTFax3    uint16 = 3
	CCITTFax4    uint16 = 4
	LZW          uint16 = 5
	OJPEG        uint16 = 6
	JPEG         uint16 = 7
	AdobeDeflate uint16 = 8
	CCITTRLEW    uint16 = 32771
	PackBits     uint16 = 32773
	Deflate      uint16 = 32946
	LERC         uint16 = 34887
	LZMA         uint16 = 34925
	ZSTD         uint16 = 50000
	WebP         uint16 = 50001
	JPEGXL       uint16 = 50002
)

// Params describes the block being decoded. Decoders that only inflate a
// byte stream can ignore everything but the destination size.
type Params struct {
	Compression uint16
	// Width and Height are the block size in pixels. Height is the number of
	// rows actually stored in the block, which is smaller than RowsPerStrip
	// for the last strip of an image.
	Width, Height int
	// BlockHeight is the nominal block height (RowsPerStrip or
	// TileLength). Some writers store the last strip of an image with this
	// height although only Height rows belong to the image.
	BlockHeight int
	// SamplesPerPixel is the number of interleaved samples in this block
	// (1 for planar-separate images).
	SamplesPerPixel int
	BitsPerSample   int
	SampleFormat    uint16
	Photometric     uint16
	// ByteOrder is the byte order of the TIFF file. Decoders that produce
	// multi-byte samples themselves (LERC) must emit them in this order.
	ByteOrder binary.ByteOrder

	// JPEGTables holds the abbreviated JPEG table stream (tag 347), if any.
	JPEGTables []byte
	// LercParameters holds tag 50674: [version, additional compression].
	LercParameters []uint32
	// T4Options and T6Options are the CCITT option tags (292, 293).
	T4Options, T6Options uint32
	// OJPEG holds the tables of old-style JPEG images.
	OJPEG *OJPEGTables
	// RawYCbCr asks image codecs to emit YCbCr samples (chroma replicated
	// over each subsampled area) instead of converting to RGB, leaving the
	// conversion (with ReferenceBlackWhite) to the caller.
	RawYCbCr bool
	// NoData is the dataset nodata value, used by codecs with an embedded
	// validity mask (LERC) to fill invalid pixels.
	NoData *float64
	// MaxBytes bounds the memory a decoder may allocate for one block
	// besides dst (window, dictionary or image buffers); 0 means no limit.
	// Decoders that cannot stay within it return an error.
	MaxBytes int

	// Valid is an output field. A decoder whose format carries a per-pixel
	// validity mask (LERC) sets it to a bitmap of Width*Height bits in
	// (Width*Height+63)/64 words: bit i%64 of word i/64 is set when pixel
	// i (row-major) is valid, and the bits after the last pixel are zero.
	// It stays nil when every pixel is valid, so all-valid blocks allocate
	// nothing. The decoder still writes a fill value for invalid pixels to
	// dst; the bitmap adds the information that the fill is not data.
	// Decoders without a mask leave the field alone. The caller passes a
	// fresh Params for every block.
	Valid []uint64

	// Recovered is an output field. A decoder that tolerates damaged or
	// incomplete data, as libtiff does, appends one description per
	// recovery, for example "deflate stream ended after 3000 of 4096
	// bytes, rest filled with zeros". Reporting does not change what the
	// decoder writes to dst. A caller that needs intact data treats a
	// non-empty Recovered as an error. The built-in decoders report output
	// shorter than dst (for JPEG and WebP: an image with fewer columns or
	// rows than the block) and the diagnostics of the CCITT decoder;
	// third-party decoders may leave the field alone.
	Recovered []string
}

// recovered appends a description to p.Recovered (p may be nil).
func (p *Params) recovered(format string, args ...any) {
	if p != nil {
		p.Recovered = append(p.Recovered, fmt.Sprintf(format, args...))
	}
}

// Decoder decompresses src into dst. len(dst) is the exact size of the
// uncompressed block as libtiff would hand it to the predictor stage: rows
// of Width*SamplesPerPixel*BitsPerSample bits, each padded to a byte
// boundary. Decoders may produce fewer bytes than len(dst); the remainder is
// left zeroed, and the built-in decoders report it in Params.Recovered. A
// decoder must never write beyond len(dst) or retain dst.
type Decoder func(dst, src []byte, p *Params) error

var (
	mu       sync.RWMutex
	registry = map[uint16]Decoder{}
)

// Register installs a decoder for a TIFF compression value, replacing any
// existing one. It is safe to call concurrently with Lookup.
func Register(compression uint16, d Decoder) {
	mu.Lock()
	defer mu.Unlock()
	registry[compression] = d
}

// Lookup returns the decoder registered for a compression value.
func Lookup(compression uint16) (Decoder, bool) {
	mu.RLock()
	defer mu.RUnlock()
	d, ok := registry[compression]
	return d, ok
}

var (
	// ErrCorrupt reports compressed data that cannot be decoded.
	ErrCorrupt = errors.New("codec: corrupt data")
	// ErrTooLarge reports valid data whose decoding needs more scratch
	// memory than Params.MaxBytes allows (decoded image buffers, unwrapped
	// LERC streams, zstd windows). The data is not corrupt.
	ErrTooLarge = errors.New("codec: exceeds memory limit")
	// ErrUnsupported reports valid data using a codec feature that is not
	// implemented (for example 12-bit JPEG).
	ErrUnsupported = errors.New("codec: unsupported feature")
)

func unsupported(name string, format string, args ...any) error {
	return fmt.Errorf("%w: %s: %s", ErrUnsupported, name, fmt.Sprintf(format, args...))
}

func tooLarge(name string, format string, args ...any) error {
	return fmt.Errorf("%w: %s: %s", ErrTooLarge, name, fmt.Sprintf(format, args...))
}

// zstdFailure classifies an error of the zstd decoder: a window or output
// above the configured limit is ErrTooLarge, anything else is corrupt data.
func zstdFailure(name string, err error) error {
	if errors.Is(err, zstd.ErrWindowSizeExceeded) || errors.Is(err, zstd.ErrDecoderSizeExceeded) {
		return tooLarge(name, "%v", err)
	}
	return corrupt(name, "%v", err)
}

func corrupt(name string, format string, args ...any) error {
	return fmt.Errorf("%w: %s: %s", ErrCorrupt, name, fmt.Sprintf(format, args...))
}

func init() {
	Register(None, decodeNone)
	Register(LZW, decodeLZW)
	Register(PackBits, decodePackBits)
	Register(AdobeDeflate, decodeDeflate)
	Register(Deflate, decodeDeflate)
	Register(ZSTD, decodeZSTD)
	Register(LZMA, decodeLZMA)
	Register(JPEG, decodeJPEG)
	Register(WebP, decodeWebP)
}

func decodeNone(dst, src []byte, p *Params) error {
	if n := copy(dst, src); n < len(dst) {
		p.recovered("uncompressed data ended after %d of %d bytes, rest filled with zeros", n, len(dst))
	}
	return nil
}

// shortStream reports a stream that ended after n of the len(dst) bytes of
// the block.
func shortStream(p *Params, name string, n int, dst []byte) {
	if n < len(dst) {
		p.recovered("%s stream ended after %d of %d bytes, rest filled with zeros", name, n, len(dst))
	}
}
