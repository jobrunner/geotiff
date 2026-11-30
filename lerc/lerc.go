// Copyright 2026 Jo Brunner
// SPDX-License-Identifier: Apache-2.0
//
// Derived from Esri LERC (https://github.com/Esri/lerc),
// Copyright 2015-2026 Esri, licensed under the Apache License 2.0.
// Changes: the C++ LERC2 decoder was translated to Go and adapted to this
// package's API. See lerc/NOTICE for Esri's notice, including the patent grant.

package lerc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
)

// DataType is the Lerc2 element data type as stored in the blob header.
type DataType int

// Lerc2 data types. The numeric values are the ones stored in the blob
// header and used by the Lerc C API.
const (
	DTChar   DataType = iota // int8
	DTByte                   // uint8
	DTShort                  // int16
	DTUShort                 // uint16
	DTInt                    // int32
	DTUInt                   // uint32
	DTFloat                  // float32
	DTDouble                 // float64
)

// Size returns the size of one sample of type dt in bytes, or 0 for an
// unknown type.
func (dt DataType) Size() int {
	switch dt {
	case DTChar, DTByte:
		return 1
	case DTShort, DTUShort:
		return 2
	case DTInt, DTUInt, DTFloat:
		return 4
	case DTDouble:
		return 8
	}
	return 0
}

// String returns a short name of the data type.
func (dt DataType) String() string {
	switch dt {
	case DTChar:
		return "int8"
	case DTByte:
		return "uint8"
	case DTShort:
		return "int16"
	case DTUShort:
		return "uint16"
	case DTInt:
		return "int32"
	case DTUInt:
		return "uint32"
	case DTFloat:
		return "float32"
	case DTDouble:
		return "float64"
	}
	return fmt.Sprintf("DataType(%d)", int(dt))
}

// Blob is one decoded Lerc2 blob.
type Blob struct {
	Width, Height int
	Depth         int // nDim / nDepth (values per pixel), 1 for Lerc2 < v4
	DataType      DataType
	// Data holds the decoded samples, little-endian, pixel-interleaved
	// (depth fastest), row-major; its size is
	// Width*Height*Depth*DataType.Size(). Invalid pixels are zero.
	Data []byte
	// Mask has one byte per pixel (1 = valid, 0 = invalid). It is nil when
	// all pixels are valid.
	Mask []byte
	// HasNoData reports that this blob (Lerc2 v6, Depth > 1) uses a noData
	// value for single invalid samples inside otherwise valid pixels. Such
	// samples hold NoData in Data (already remapped to the original value
	// passed to the encoder).
	HasNoData bool
	NoData    float64
}

// Info describes the first blob header without decoding pixels.
type Info struct {
	Version, Width, Height, Depth, NumValid int
	DataType                                DataType
	MaxZError, ZMin, ZMax                   float64
	BlobSize                                int
}

// Errors returned by the decoder. Errors are wrapped, use errors.Is.
var (
	ErrNotLerc2    = errors.New("lerc: not a Lerc2 blob")
	ErrCorrupt     = errors.New("lerc: corrupt or truncated blob")
	ErrChecksum    = errors.New("lerc: checksum mismatch")
	ErrUnsupported = errors.New("lerc: unsupported blob")
)

// maxBlobBytes limits the decoded size of a single blob. It mirrors the
// 2 GB per band limit of the reference implementation; tests lower it.
var maxBlobBytes = int64(math.MaxInt32)

const (
	fileKey        = "Lerc2 "
	currentVersion = 6
)

func corrupt(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrCorrupt}, args...)...)
}

// header is the parsed Lerc2 blob header.
type header struct {
	version        int
	checksum       uint32
	nRows, nCols   int
	nDepth         int
	numValid       int
	microBlockSize int
	blobSize       int
	nBlobsMore     int
	passNoData     bool
	dt             DataType
	maxZError      float64
	zMin, zMax     float64
	noDataVal      float64
	noDataValOrig  float64
	headerLen      int // number of bytes consumed by the header
}

func le32(b []byte) int32 { return int32(binary.LittleEndian.Uint32(b)) }

func leF64(b []byte) float64 { return math.Float64frombits(binary.LittleEndian.Uint64(b)) }

// readHeader parses the blob header at the start of buf.
func readHeader(buf []byte) (header, error) {
	var hd header
	if len(buf) < len(fileKey) || string(buf[:len(fileKey)]) != fileKey {
		return hd, ErrNotLerc2
	}
	p := len(fileKey)
	if len(buf) < p+4 {
		return hd, corrupt("short header")
	}
	hd.version = int(le32(buf[p:]))
	p += 4
	if hd.version < 1 || hd.version > currentVersion {
		return hd, fmt.Errorf("%w: Lerc2 version %d", ErrUnsupported, hd.version)
	}
	if hd.version >= 3 {
		if len(buf) < p+4 {
			return hd, corrupt("short header")
		}
		hd.checksum = binary.LittleEndian.Uint32(buf[p:])
		p += 4
	}
	nInts, nBytes, nDbls := 6, 0, 3
	if hd.version >= 4 {
		nInts++
	}
	if hd.version >= 6 {
		nInts++
		nBytes = 4
		nDbls += 2
	}
	need := nInts*4 + nBytes + nDbls*8
	if len(buf) < p+need {
		return hd, corrupt("short header")
	}
	ints := make([]int, nInts)
	for i := range ints {
		ints[i] = int(le32(buf[p+4*i:]))
	}
	p += nInts * 4
	var flags [4]byte
	copy(flags[:], buf[p:p+nBytes])
	p += nBytes
	dbls := make([]float64, nDbls)
	for i := range dbls {
		dbls[i] = leF64(buf[p+8*i:])
	}
	p += nDbls * 8

	i := 0
	hd.nRows = ints[i]
	i++
	hd.nCols = ints[i]
	i++
	hd.nDepth = 1
	if hd.version >= 4 {
		hd.nDepth = ints[i]
		i++
	}
	hd.numValid = ints[i]
	i++
	hd.microBlockSize = ints[i]
	i++
	hd.blobSize = ints[i]
	i++
	dt := ints[i]
	i++
	if hd.version >= 6 {
		hd.nBlobsMore = ints[i]
	}
	if hd.nRows <= 0 || hd.nCols <= 0 || hd.nDepth <= 0 || hd.numValid < 0 ||
		hd.microBlockSize <= 0 || hd.microBlockSize > 32 || hd.blobSize <= 0 ||
		dt < int(DTChar) || dt > int(DTDouble) || hd.nBlobsMore < 0 {
		return hd, corrupt("invalid header values")
	}
	hd.dt = DataType(dt)
	// flags[1] (bIsInt) only matters to the encoder.
	hd.passNoData = flags[0] != 0
	hd.maxZError, hd.zMin, hd.zMax = dbls[0], dbls[1], dbls[2]
	if hd.version >= 6 {
		hd.noDataVal, hd.noDataValOrig = dbls[3], dbls[4]
	}

	numPixel := int64(hd.nRows) * int64(hd.nCols)
	if numPixel > math.MaxInt32 || int64(hd.numValid) > numPixel {
		return hd, corrupt("invalid dimensions")
	}
	nbpp := int64(hd.dt.Size())
	if nbpp*int64(hd.nDepth) > math.MaxInt32 || nbpp*int64(hd.nDepth)*numPixel > maxBlobBytes {
		return hd, corrupt("dimensions too large")
	}
	if hd.blobSize < p {
		return hd, corrupt("blob size smaller than header")
	}
	hd.headerLen = p
	return hd, nil
}

// GetInfo parses the header of the first Lerc2 blob in buf.
func GetInfo(buf []byte) (Info, error) {
	hd, err := readHeader(buf)
	if err != nil {
		return Info{}, err
	}
	if len(buf) < hd.headerLen+4 || le32(buf[hd.headerLen:]) < 0 {
		return Info{}, corrupt("missing mask size")
	}
	return Info{
		Version:   hd.version,
		Width:     hd.nCols,
		Height:    hd.nRows,
		Depth:     hd.nDepth,
		NumValid:  hd.numValid,
		DataType:  hd.dt,
		MaxZError: hd.maxZError,
		ZMin:      hd.zMin,
		ZMax:      hd.zMax,
		BlobSize:  hd.blobSize,
	}, nil
}

// Decode decodes all Lerc2 blobs concatenated in buf. GDAL (and the Lerc
// API for nBands > 1) may concatenate one blob per band; all blobs must have
// the same dimensions, depth and data type. A blob without an explicitly
// stored mask reuses the mask of the previous blob, as in the reference
// implementation.
func Decode(buf []byte) ([]Blob, error) {
	var blobs []Blob
	var prevMask []byte // validity of the previous blob, 1 byte per pixel
	var first header
	for off := 0; ; {
		hd, err := readHeader(buf[off:])
		if err != nil {
			if len(blobs) > 0 {
				err = fmt.Errorf("blob %d: %w", len(blobs), err)
			}
			return nil, err
		}
		if len(blobs) == 0 {
			first = hd
		} else if hd.nRows != first.nRows || hd.nCols != first.nCols ||
			hd.nDepth != first.nDepth || hd.dt != first.dt {
			return nil, corrupt("blob %d: dimensions or data type differ from first blob", len(blobs))
		}
		if hd.blobSize > len(buf)-off {
			return nil, corrupt("blob %d: truncated (need %d bytes, have %d)", len(blobs), hd.blobSize, len(buf)-off)
		}
		b, mask, err := decodeBlob(buf[off:off+hd.blobSize], &hd, prevMask)
		if err != nil {
			if len(blobs) > 0 {
				err = fmt.Errorf("blob %d: %w", len(blobs), err)
			}
			return nil, err
		}
		blobs = append(blobs, b)
		prevMask = mask
		off += hd.blobSize

		// Lerc2 <= v5 has no band count; the next blob, if any, simply
		// follows. Starting with v6 the header announces the number of blobs.
		if hd.version >= 6 {
			if hd.nBlobsMore == 0 {
				break
			}
			if off >= len(buf) {
				return nil, corrupt("blob %d: %d more blobs announced but data ends", len(blobs)-1, hd.nBlobsMore)
			}
			continue
		}
		// Stop unless the remaining bytes look like (the start of) another
		// blob; a truncated next header is reported as an error.
		rest := buf[off:]
		if len(rest) == 0 || !strings.HasPrefix(fileKey, string(rest[:min(len(rest), len(fileKey))])) {
			break
		}
	}
	return blobs, nil
}

// fletcher32 is the Lerc2 checksum (Fletcher-32 over bytes, modified by
// Lucian Plesea).
func fletcher32(b []byte) uint32 {
	sum1, sum2 := uint32(0xffff), uint32(0xffff)
	words := len(b) / 2
	i := 0
	for words > 0 {
		tlen := words
		if tlen > 359 {
			tlen = 359
		}
		words -= tlen
		for ; tlen > 0; tlen-- {
			sum1 += uint32(b[i]) << 8
			sum1 += uint32(b[i+1])
			sum2 += sum1
			i += 2
		}
		sum1 = (sum1 & 0xffff) + (sum1 >> 16)
		sum2 = (sum2 & 0xffff) + (sum2 >> 16)
	}
	if len(b)&1 != 0 {
		sum1 += uint32(b[i]) << 8
		sum2 += sum1
	}
	sum1 = (sum1 & 0xffff) + (sum1 >> 16)
	sum2 = (sum2 & 0xffff) + (sum2 >> 16)
	return sum2<<16 | sum1
}

// decodeBlob decodes one blob. blob is exactly hd.blobSize bytes long.
// prevMask is the validity mask of the previous blob (nil for the first).
// It returns the blob and the validity mask (1 byte per pixel, never nil).
func decodeBlob(blob []byte, hd *header, prevMask []byte) (Blob, []byte, error) {
	if hd.version >= 3 {
		const n = len(fileKey) + 4 + 4
		if fletcher32(blob[n:]) != hd.checksum {
			return Blob{}, nil, ErrChecksum
		}
	}
	r := blob[hd.headerLen:]

	// Mask.
	if len(r) < 4 {
		return Blob{}, nil, corrupt("missing mask size")
	}
	numBytesMask := int(le32(r))
	r = r[4:]
	nPix := hd.nRows * hd.nCols
	if numBytesMask < 0 || ((hd.numValid == 0 || hd.numValid == nPix) && numBytesMask != 0) {
		return Blob{}, nil, corrupt("invalid mask size")
	}
	mask := make([]byte, nPix)
	switch {
	case hd.numValid == 0:
		// all invalid
	case hd.numValid == nPix:
		for i := range mask {
			mask[i] = 1
		}
	case numBytesMask > 0:
		if len(r) < numBytesMask {
			return Blob{}, nil, corrupt("truncated mask")
		}
		if err := rleDecodeMask(r[:numBytesMask], mask); err != nil {
			return Blob{}, nil, err
		}
		r = r[numBytesMask:]
	default:
		// Reuse the mask of the previous band.
		if len(prevMask) != nPix {
			return Blob{}, nil, corrupt("mask missing and no previous mask")
		}
		copy(mask, prevMask)
	}

	out := Blob{
		Width:    hd.nCols,
		Height:   hd.nRows,
		Depth:    hd.nDepth,
		DataType: hd.dt,
	}
	var err error
	switch hd.dt {
	case DTChar:
		out.Data, err = decodeTyped[int8](r, hd, mask)
	case DTByte:
		out.Data, err = decodeTyped[uint8](r, hd, mask)
	case DTShort:
		out.Data, err = decodeTyped[int16](r, hd, mask)
	case DTUShort:
		out.Data, err = decodeTyped[uint16](r, hd, mask)
	case DTInt:
		out.Data, err = decodeTyped[int32](r, hd, mask)
	case DTUInt:
		out.Data, err = decodeTyped[uint32](r, hd, mask)
	case DTFloat:
		out.Data, err = decodeTyped[float32](r, hd, mask)
	case DTDouble:
		out.Data, err = decodeTyped[float64](r, hd, mask)
	default:
		err = fmt.Errorf("%w: data type %d", ErrUnsupported, hd.dt)
	}
	if err != nil {
		return Blob{}, nil, err
	}
	if hd.passNoData && hd.nDepth > 1 {
		out.HasNoData = true
		out.NoData = hd.noDataValOrig
	}
	if hd.numValid != nPix {
		out.Mask = append([]byte(nil), mask...)
	}
	return out, mask, nil
}

// rleDecodeMask decodes the RLE-compressed bit mask (MSB first) into a byte
// mask with one byte per pixel.
func rleDecodeMask(src []byte, mask []byte) error {
	bits := make([]byte, (len(mask)+7)/8)
	if len(src) < 2 {
		return corrupt("short mask")
	}
	rem := len(src) - 2
	p := 0
	idx := 0
	readCount := func() int {
		c := int(int16(binary.LittleEndian.Uint16(src[p:])))
		p += 2
		return c
	}
	cnt := readCount()
	for cnt != -32768 {
		n := cnt
		m := n
		if cnt <= 0 {
			n = -cnt
			m = 1
		}
		if rem < m+2 || idx+n > len(bits) {
			return corrupt("invalid mask RLE")
		}
		if cnt > 0 {
			copy(bits[idx:idx+n], src[p:p+n])
			p += n
		} else {
			b := src[p]
			p++
			for i := idx; i < idx+n; i++ {
				bits[i] = b
			}
		}
		idx += n
		rem -= m + 2
		cnt = readCount()
	}
	for k := range mask {
		mask[k] = (bits[k>>3] >> (7 - uint(k&7))) & 1
	}
	return nil
}
