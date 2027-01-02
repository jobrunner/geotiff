package geotiff

import (
	"context"
	"fmt"
	"math"

	"github.com/jobrunner/geotiff/codec"
)

// Image is one image of a TIFF file, described by one IFD: the full
// resolution image, an overview (reduced resolution) level, a transparency
// mask or another page.
type Image struct {
	f     *tiffFile
	d     *ifd
	index int // position in the IFD chain

	width, height   int
	bits            int
	spp             int
	sampleFormat    uint16
	compression     uint16
	photometric     uint16
	planar          uint16
	predictor       uint16
	fillOrder       uint16
	subfileType     uint32
	tiled           bool
	blockW, blockH  int
	across, down    int
	offsets, counts *uintArray
	jpegTables      []byte
	extraSamples    []uint16
	colorMap        []uint16
	ycbcrSub        [2]int
	ycbcrCoeffs     [3]float64
	refBlackWhite   []float64
	lercParams      []uint32
	ojpeg           *codec.OJPEGTables
	t4, t6          uint32
	dataType        DataType
	// ycbcrRaw marks uncompressed or losslessly compressed YCbCr data that
	// is converted to RGB after decoding (JPEG does its own conversion).
	ycbcrRaw bool
	// cmykRGBA marks pixel interleaved 8-bit CMYK data that is converted to
	// RGBA, as GDAL does by default.
	cmykRGBA   bool
	cmykPlanar bool
	ojpegYCbCr bool
	chopped    bool // single uncompressed strip split into virtual strips
}

func newImage(ctx context.Context, f *tiffFile, d *ifd, index int) (*Image, error) {
	img := &Image{f: f, d: d, index: index}
	var err error
	// get reads an integer tag and rejects values above limit, so that the
	// conversions to the narrower field types below cannot wrap around.
	get := func(id uint16, def, limit uint64) uint64 {
		if err != nil {
			return 0
		}
		var v uint64
		if v, err = d.uint(id, def); err == nil && v > limit {
			err = fmt.Errorf("%w: value %d of tag %d out of range", ErrFormat, v, id)
		}
		return v
	}
	w := get(TagImageWidth, 0, math.MaxInt32)
	h := get(TagImageLength, 0, math.MaxInt32)
	spp := get(TagSamplesPerPixel, 1, 1<<15)
	img.compression = uint16(get(TagCompression, uint64(CompressionNone), math.MaxUint16))
	img.photometric = uint16(get(TagPhotometricInterpretation, math.MaxUint16, math.MaxUint16))
	img.planar = uint16(get(TagPlanarConfiguration, 1, math.MaxUint16))
	img.predictor = uint16(get(TagPredictor, 1, math.MaxUint16))
	img.fillOrder = uint16(get(TagFillOrder, 1, math.MaxUint16))
	img.subfileType = uint32(get(TagNewSubfileType, 0, math.MaxUint32))
	img.t4 = uint32(get(TagT4Options, 0, math.MaxUint32))
	img.t6 = uint32(get(TagT6Options, 0, math.MaxUint32))
	if err != nil {
		return nil, err
	}
	if w == 0 || h == 0 {
		return nil, fmt.Errorf("%w: invalid image size %dx%d", ErrFormat, w, h)
	}
	img.width, img.height = int(w), int(h)
	if spp < 1 {
		return nil, fmt.Errorf("%w: invalid SamplesPerPixel %d", ErrFormat, spp)
	}
	img.spp = int(spp)
	if img.planar != 1 && img.planar != 2 {
		img.planar = 1
	}
	if img.spp == 1 {
		img.planar = 1
	}

	bps, err := d.uints(TagBitsPerSample)
	if err != nil {
		return nil, err
	}
	img.bits = 1
	if len(bps) > 0 {
		img.bits = int(bps[0])
		for _, b := range bps[1:] {
			if int(b) != img.bits {
				return nil, fmt.Errorf("%w: samples with different bit depths %v", ErrUnsupported, bps)
			}
		}
	}
	if img.bits < 1 || img.bits > 128 {
		return nil, fmt.Errorf("%w: invalid BitsPerSample %d", ErrFormat, img.bits)
	}
	sf, err := d.uints(TagSampleFormat)
	if err != nil {
		return nil, err
	}
	img.sampleFormat = SampleFormatUint
	if len(sf) > 0 {
		if sf[0] > math.MaxUint16 {
			return nil, fmt.Errorf("%w: invalid SampleFormat %d", ErrFormat, sf[0])
		}
		img.sampleFormat = uint16(sf[0])
	}
	img.dataType = dataTypeFor(img.sampleFormat, img.bits)

	if img.photometric == math.MaxUint16 {
		// Missing photometric: guess as libtiff does.
		switch {
		case img.compression == CompressionCCITTRLE || img.compression == CompressionCCITTFax3 || img.compression == CompressionCCITTFax4:
			img.photometric = PhotometricMinIsWhite
		case img.spp >= 3:
			img.photometric = PhotometricRGB
		default:
			img.photometric = PhotometricMinIsBlack
		}
	}

	// Block layout.
	if tw := d.tag(TagTileWidth); tw != nil {
		img.tiled = true
		bw := get(TagTileWidth, 0, math.MaxUint64)
		bh := get(TagTileLength, 0, math.MaxUint64)
		if err != nil {
			return nil, err
		}
		if bw == 0 || bh == 0 || bw > 1<<20 || bh > 1<<20 {
			return nil, fmt.Errorf("%w: invalid tile size %dx%d", ErrFormat, bw, bh)
		}
		img.blockW, img.blockH = int(bw), int(bh)
		img.offsets, img.counts, err = img.blockArrays(TagTileOffsets, TagTileByteCounts)
	} else {
		rps := get(TagRowsPerStrip, math.MaxUint32, math.MaxUint64)
		if err != nil {
			return nil, err
		}
		if rps == 0 || rps > h {
			rps = h
		}
		img.blockW, img.blockH = img.width, int(rps)
		img.offsets, img.counts, err = img.blockArrays(TagStripOffsets, TagStripByteCounts)
	}
	if err != nil {
		return nil, err
	}
	img.across = (img.width + img.blockW - 1) / img.blockW
	img.down = (img.height + img.blockH - 1) / img.blockH
	planes := 1
	if img.planar == 2 {
		planes = img.spp
	}
	// Block indices (plane * across * down + row * across + column) are
	// ints, so the block count must fit an int.
	need, ok := mulBytes(img.across, img.down, planes)
	if !ok || need > math.MaxInt {
		return nil, fmt.Errorf("%w: %d x %d blocks in %d planes exceed the range of block indices", ErrTooLarge, img.across, img.down, planes)
	}
	if img.offsets.len() < need && !img.tiled && img.offsets.len() == 1 && img.planar == 1 {
		// Some writers store a single strip for the whole image while
		// declaring a smaller RowsPerStrip; libtiff handles that case.
		img.blockH, img.down = img.height, 1
	}
	// Shorter offset or byte count arrays are padded with zeros, i.e. the
	// missing blocks read as empty (sparse), which is what libtiff does.

	// Strip chopping (like libtiff): an uncompressed image stored as a
	// single large strip is addressed in virtual strips of about 64 KiB,
	// so that reading one pixel does not read the whole image.
	if !img.tiled && img.planar == 1 && img.down == 1 && img.compression == CompressionNone &&
		img.offsets.len() == 1 && img.rawRowBytes() > 0 {
		if rows := max(1, (64<<10)/img.rawRowBytes()); rows < img.height {
			img.chopped = true
			img.blockH = rows
			img.down = (img.height + rows - 1) / rows
		}
	}

	if t := d.tag(TagJPEGTables); t != nil {
		img.jpegTables = t.Bytes()
	}
	es, err := d.uints(TagExtraSamples)
	if err != nil {
		return nil, err
	}
	for _, v := range es {
		img.extraSamples = append(img.extraSamples, uint16(v))
	}
	cm, err := d.uints(TagColorMap)
	if err != nil {
		return nil, err
	}
	for _, v := range cm {
		img.colorMap = append(img.colorMap, uint16(v))
	}
	lp, err := d.uints(TagLercParameters)
	if err != nil {
		return nil, err
	}
	for _, v := range lp {
		img.lercParams = append(img.lercParams, uint32(v))
	}

	img.ycbcrSub = [2]int{2, 2}
	if sub, _ := d.uints(TagYCbCrSubSampling); len(sub) == 2 {
		img.ycbcrSub = [2]int{int(sub[0]), int(sub[1])}
	}
	img.ycbcrCoeffs = [3]float64{0.299, 0.587, 0.114}
	if c, _ := d.floats(TagYCbCrCoefficients); len(c) == 3 {
		copy(img.ycbcrCoeffs[:], c)
	}
	img.refBlackWhite, _ = d.floats(TagReferenceBlackWhite)
	if img.photometric == PhotometricYCbCr && img.compression != CompressionJPEG &&
		img.compression != CompressionOJPEG && img.spp == 3 && img.bits == 8 && img.planar == 1 {
		img.ycbcrRaw = true
		if img.ycbcrSub[0] < 1 || img.ycbcrSub[1] < 1 || img.ycbcrSub[0] > 4 || img.ycbcrSub[1] > 4 {
			return nil, fmt.Errorf("%w: invalid YCbCr subsampling %v", ErrFormat, img.ycbcrSub)
		}
	}
	if img.photometric == PhotometricSeparated && img.spp == 4 && img.bits == 8 &&
		img.compression != CompressionJPEG && img.compression != CompressionOJPEG {
		if ink, _ := d.uint(TagInkSet, 1); ink == 1 {
			// Pixel interleaved blocks are converted when decoded; band
			// separate data after the four planes are combined.
			img.cmykRGBA = img.planar == 1
			img.cmykPlanar = img.planar == 2
		}
	}
	if img.compression == CompressionOJPEG {
		if err := img.setupOJPEG(ctx); err != nil {
			return nil, err
		}
	}
	if img.dataType == Unknown {
		return nil, fmt.Errorf("%w: sample format %d with %d bits", ErrUnsupported, img.sampleFormat, img.bits)
	}
	return img, nil
}

// setupOJPEG prepares an old-style JPEG image. With a JPEGInterchangeFormat
// stream the whole image is decoded as one block; otherwise the table tags
// are read so that a header can be synthesized for every block.
func (img *Image) setupOJPEG(ctx context.Context) error {
	t := &codec.OJPEGTables{SubH: 1, SubV: 1}
	if img.photometric == PhotometricYCbCr {
		t.SubH, t.SubV = img.ycbcrSub[0], img.ycbcrSub[1]
	}
	// YCbCr is converted after decoding with libtiff's tables, which honour
	// ReferenceBlackWhite (often the CCIR 601 range in OJPEG files).
	img.ojpegYCbCr = img.photometric == PhotometricYCbCr && img.spp == 3
	img.ycbcrRaw = false
	if r, _ := img.d.uint(TagJPEGRestartInterval, 0); r > 0 {
		t.Restart = int(r)
	}
	if off, _ := img.d.uint(TagJPEGInterchangeFormat, 0); off > 0 {
		n, _ := img.d.uint(TagJPEGInterchangeFormatLen, 0)
		if n == 0 && img.f.size > 0 && uint64(img.f.size) > off {
			n = uint64(img.f.size) - off
		}
		t.Interchange = true
		img.tiled, img.planar = false, 1
		img.blockW, img.blockH, img.across, img.down = img.width, img.height, 1, 1
		img.offsets, _ = newUintArray(img.f, constTag(TagStripOffsets, off))
		img.counts, _ = newUintArray(img.f, constTag(TagStripByteCounts, n))
		img.ojpeg = t
		return nil
	}
	read := func(id uint16, huffman bool) ([][]byte, error) {
		offs, err := img.d.uints(id)
		if err != nil {
			return nil, err
		}
		var out [][]byte
		for _, o := range offs {
			if !huffman {
				q := make([]byte, 64)
				if err := img.f.readAt(ctx, q, o); err != nil {
					return nil, err
				}
				out = append(out, q)
				continue
			}
			counts := make([]byte, 16)
			if err := img.f.readAt(ctx, counts, o); err != nil {
				return nil, err
			}
			n := 0
			for _, c := range counts {
				n += int(c)
			}
			if n > 256 {
				return nil, fmt.Errorf("%w: invalid OJPEG Huffman table", ErrFormat)
			}
			vals := make([]byte, n)
			if err := img.f.readAt(ctx, vals, o+16); err != nil {
				return nil, err
			}
			out = append(out, append(counts, vals...))
		}
		return out, nil
	}
	var err error
	if t.Q, err = read(TagJPEGQTables, false); err != nil {
		return err
	}
	if t.DC, err = read(TagJPEGDCTables, true); err != nil {
		return err
	}
	if t.AC, err = read(TagJPEGACTables, true); err != nil {
		return err
	}
	if len(t.Q) == 0 || len(t.DC) == 0 || len(t.AC) == 0 {
		return fmt.Errorf("%w: old-style JPEG without tables", ErrUnsupported)
	}
	img.ojpeg = t
	return nil
}

// constTag returns a one-value LONG8 tag.
func constTag(id uint16, v uint64) *Tag {
	b := make([]byte, 8)
	le.PutUint64(b, v)
	return &Tag{ID: id, Type: TypeLong8, Count: 1, bo: le, data: b}
}

func (img *Image) blockArrays(offTag, cntTag uint16) (*uintArray, *uintArray, error) {
	ot, ct := img.d.tag(offTag), img.d.tag(cntTag)
	if ot == nil && offTag == TagTileOffsets {
		// Some old writers store tile offsets in the strip tags.
		ot, ct = img.d.tag(TagStripOffsets), img.d.tag(TagStripByteCounts)
	}
	if ot == nil {
		return nil, nil, fmt.Errorf("%w: missing %s", ErrFormat, TagName(offTag))
	}
	offs, err := newUintArray(img.f, ot)
	if err != nil {
		return nil, nil, err
	}
	var cnts *uintArray
	if ct != nil {
		if cnts, err = newUintArray(img.f, ct); err != nil {
			return nil, nil, err
		}
	}
	return offs, cnts, nil
}

// Width returns the image width in pixels.
func (img *Image) Width() int { return img.width }

// Height returns the image height in pixels.
func (img *Image) Height() int { return img.height }

// SamplesPerPixel returns the number of samples (bands) per pixel.
func (img *Image) SamplesPerPixel() int { return img.spp }

// BitsPerSample returns the stored bit depth of each sample.
func (img *Image) BitsPerSample() int { return img.bits }

// DataType returns the in-memory type decoded samples are stored as.
func (img *Image) DataType() DataType { return img.dataType }

// Compression returns the TIFF compression value.
func (img *Image) Compression() uint16 { return img.compression }

// Photometric returns the photometric interpretation.
func (img *Image) Photometric() uint16 { return img.photometric }

// Predictor returns the predictor tag value.
func (img *Image) Predictor() uint16 { return img.predictor }

// PlanarConfiguration returns 1 (pixel interleaved) or 2 (band separate).
func (img *Image) PlanarConfiguration() uint16 { return img.planar }

// SubfileType returns the NewSubfileType bit field.
func (img *Image) SubfileType() uint32 { return img.subfileType }

// IsOverview reports whether the image is a reduced resolution version.
func (img *Image) IsOverview() bool { return img.subfileType&SubfileReducedImage != 0 }

// IsMask reports whether the image is a transparency mask.
func (img *Image) IsMask() bool {
	return img.subfileType&SubfileMask != 0 || img.photometric == PhotometricMask
}

// Tiled reports whether the image is organized in tiles rather than strips.
func (img *Image) Tiled() bool { return img.tiled }

// BlockSize returns the tile size, or the image width and rows per strip.
func (img *Image) BlockSize() (w, h int) { return img.blockW, img.blockH }

// BlockCount returns the number of blocks per band plane.
func (img *Image) BlockCount() (across, down int) { return img.across, img.down }

// ColorMap returns the palette of a Palette image as 3*2^bits 16-bit values
// (all reds, then greens, then blues), or nil.
func (img *Image) ColorMap() []uint16 { return img.colorMap }

// ExtraSamples returns the ExtraSamples tag values.
func (img *Image) ExtraSamples() []uint16 { return img.extraSamples }

// Index returns the position of the image's IFD in the file.
func (img *Image) Index() int { return img.index }

// Tags returns all directory entries of the image ordered by tag number.
func (img *Image) Tags() []*Tag { return img.d.sortedTags() }

// Tag returns the directory entry with the given number, or nil.
func (img *Image) Tag(id uint16) *Tag { return img.d.tag(id) }

// BlockLocation returns the file offset and byte count of block i. For
// planar-separate images blocks of band b start at b*across*down.
func (img *Image) BlockLocation(ctx context.Context, i int) (offset, size uint64, err error) {
	if img.chopped {
		base, err := img.offsets.get(ctx, 0)
		if err != nil || base == 0 {
			return 0, 0, err
		}
		rb := uint64(img.rawRowBytes())
		return base + uint64(i)*uint64(img.blockH)*rb, uint64(img.blockRows(i)) * rb, nil
	}
	if uint64(i) >= img.offsets.len() {
		return 0, 0, nil
	}
	if offset, err = img.offsets.get(ctx, uint64(i)); err != nil {
		return 0, 0, err
	}
	if img.counts != nil && uint64(i) >= img.counts.len() {
		return offset, 0, nil
	}
	if img.counts == nil {
		return offset, img.estimateByteCount(ctx, i, offset), nil
	}
	size, err = img.counts.get(ctx, uint64(i))
	return offset, size, err
}

// estimateByteCount guesses the size of a block whose byte count is missing,
// like libtiff: the uncompressed size for uncompressed data, otherwise the
// distance to the next block or to the end of the file.
func (img *Image) estimateByteCount(ctx context.Context, i int, offset uint64) uint64 {
	if img.compression == CompressionNone {
		return uint64(img.rawBlockBytes(img.blockH))
	}
	limit := uint64(math.MaxUint32)
	if img.f.size > 0 && uint64(img.f.size) > offset {
		limit = uint64(img.f.size) - offset
	}
	if uint64(i+1) < img.offsets.len() {
		if next, err := img.offsets.get(ctx, uint64(i+1)); err == nil && next > offset && next-offset < limit {
			return next - offset
		}
	}
	return limit
}

// blockSamples returns the number of interleaved samples in one block.
func (img *Image) blockSamples() int {
	if img.planar == 2 {
		return 1
	}
	return img.spp
}

// rawRowBytes returns the size of one stored block row.
func (img *Image) rawRowBytes() int {
	return (img.blockW*img.blockSamples()*img.bits + 7) / 8
}

// rawBlockBytes returns the uncompressed size of a block with rows rows.
func (img *Image) rawBlockBytes(rows int) int {
	if img.ycbcrRaw {
		sh, sv := img.ycbcrSub[0], img.ycbcrSub[1]
		unitsX := (img.blockW + sh - 1) / sh
		unitsY := (rows + sv - 1) / sv
		return unitsX * unitsY * (sh*sv + 2)
	}
	return img.rawRowBytes() * rows
}

// blockRows returns the number of rows stored in block row by.
func (img *Image) blockRows(by int) int {
	if img.tiled {
		return img.blockH
	}
	if r := img.height - by*img.blockH; r < img.blockH {
		return r
	}
	return img.blockH
}

func (img *Image) codecParams(rows int, nodata *float64) *codec.Params {
	return &codec.Params{
		Compression:     img.compression,
		Width:           img.blockW,
		Height:          rows,
		BlockHeight:     img.blockH,
		SamplesPerPixel: img.blockSamples(),
		BitsPerSample:   img.bits,
		SampleFormat:    img.sampleFormat,
		Photometric:     img.photometric,
		ByteOrder:       img.f.bo,
		JPEGTables:      img.jpegTables,
		LercParameters:  img.lercParams,
		OJPEG:           img.ojpeg,
		RawYCbCr:        img.ojpegYCbCr,
		T4Options:       img.t4,
		T6Options:       img.t6,
		NoData:          nodata,
	}
}
