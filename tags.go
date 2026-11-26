package geotiff

// TIFF tag numbers used by this package. The list covers TIFF 6.0 baseline and
// extension tags, the TIFF technical notes, GeoTIFF 1.1 and the private tags
// written by GDAL.
const (
	TagNewSubfileType            uint16 = 254
	TagSubfileType               uint16 = 255
	TagImageWidth                uint16 = 256
	TagImageLength               uint16 = 257
	TagBitsPerSample             uint16 = 258
	TagCompression               uint16 = 259
	TagPhotometricInterpretation uint16 = 262
	TagThreshholding             uint16 = 263
	TagFillOrder                 uint16 = 266
	TagDocumentName              uint16 = 269
	TagImageDescription          uint16 = 270
	TagMake                      uint16 = 271
	TagModel                     uint16 = 272
	TagStripOffsets              uint16 = 273
	TagOrientation               uint16 = 274
	TagSamplesPerPixel           uint16 = 277
	TagRowsPerStrip              uint16 = 278
	TagStripByteCounts           uint16 = 279
	TagMinSampleValue            uint16 = 280
	TagMaxSampleValue            uint16 = 281
	TagXResolution               uint16 = 282
	TagYResolution               uint16 = 283
	TagPlanarConfiguration       uint16 = 284
	TagPageName                  uint16 = 285
	TagT4Options                 uint16 = 292
	TagT6Options                 uint16 = 293
	TagResolutionUnit            uint16 = 296
	TagPageNumber                uint16 = 297
	TagSoftware                  uint16 = 305
	TagDateTime                  uint16 = 306
	TagArtist                    uint16 = 315
	TagHostComputer              uint16 = 316
	TagPredictor                 uint16 = 317
	TagColorMap                  uint16 = 320
	TagTileWidth                 uint16 = 322
	TagTileLength                uint16 = 323
	TagTileOffsets               uint16 = 324
	TagTileByteCounts            uint16 = 325
	TagSubIFDs                   uint16 = 330
	TagInkSet                    uint16 = 332
	TagExtraSamples              uint16 = 338
	TagSampleFormat              uint16 = 339
	TagSMinSampleValue           uint16 = 340
	TagSMaxSampleValue           uint16 = 341
	TagJPEGTables                uint16 = 347
	TagJPEGProc                  uint16 = 512
	TagJPEGInterchangeFormat     uint16 = 513
	TagJPEGInterchangeFormatLen  uint16 = 514
	TagJPEGRestartInterval       uint16 = 515
	TagJPEGQTables               uint16 = 519
	TagJPEGDCTables              uint16 = 520
	TagJPEGACTables              uint16 = 521
	TagYCbCrCoefficients         uint16 = 529
	TagYCbCrSubSampling          uint16 = 530
	TagYCbCrPositioning          uint16 = 531
	TagReferenceBlackWhite       uint16 = 532
	TagXMP                       uint16 = 700
	TagCopyright                 uint16 = 33432

	// GeoTIFF tags.
	TagModelPixelScale     uint16 = 33550
	TagModelTiepoint       uint16 = 33922
	TagModelTransformation uint16 = 34264
	TagGeoKeyDirectory     uint16 = 34735
	TagGeoDoubleParams     uint16 = 34736
	TagGeoASCIIParams      uint16 = 34737

	// GDAL private tags.
	TagGDALMetadata uint16 = 42112
	TagGDALNoData   uint16 = 42113

	// LERC codec parameters (GDAL/libtiff).
	TagLercParameters uint16 = 50674
)

// Compression schemes (TIFF tag 259).
const (
	CompressionNone         uint16 = 1
	CompressionCCITTRLE     uint16 = 2
	CompressionCCITTFax3    uint16 = 3
	CompressionCCITTFax4    uint16 = 4
	CompressionLZW          uint16 = 5
	CompressionOJPEG        uint16 = 6
	CompressionJPEG         uint16 = 7
	CompressionAdobeDeflate uint16 = 8
	CompressionCCITTRLEW    uint16 = 32771
	CompressionPackBits     uint16 = 32773
	CompressionDeflate      uint16 = 32946
	CompressionLZMA         uint16 = 34925
	CompressionLERC         uint16 = 34887
	CompressionZSTD         uint16 = 50000
	CompressionWebP         uint16 = 50001
	CompressionJPEGXL       uint16 = 50002
	CompressionJPEGXLDNG    uint16 = 52546
)

// Photometric interpretations (TIFF tag 262).
const (
	PhotometricMinIsWhite uint16 = 0
	PhotometricMinIsBlack uint16 = 1
	PhotometricRGB        uint16 = 2
	PhotometricPalette    uint16 = 3
	PhotometricMask       uint16 = 4
	PhotometricSeparated  uint16 = 5
	PhotometricYCbCr      uint16 = 6
	PhotometricCIELab     uint16 = 8
	PhotometricICCLab     uint16 = 9
	PhotometricITULab     uint16 = 10
)

// Predictors (TIFF tag 317).
const (
	PredictorNone          uint16 = 1
	PredictorHorizontal    uint16 = 2
	PredictorFloatingPoint uint16 = 3
)

// Sample formats (TIFF tag 339).
const (
	SampleFormatUint          uint16 = 1
	SampleFormatInt           uint16 = 2
	SampleFormatIEEEFP        uint16 = 3
	SampleFormatVoid          uint16 = 4
	SampleFormatComplexInt    uint16 = 5
	SampleFormatComplexIEEEFP uint16 = 6
)

// NewSubfileType bits (TIFF tag 254).
const (
	SubfileReducedImage uint32 = 1
	SubfilePage         uint32 = 2
	SubfileMask         uint32 = 4
)

var tagNames = map[uint16]string{
	TagNewSubfileType:            "NewSubfileType",
	TagSubfileType:               "SubfileType",
	TagImageWidth:                "ImageWidth",
	TagImageLength:               "ImageLength",
	TagBitsPerSample:             "BitsPerSample",
	TagCompression:               "Compression",
	TagPhotometricInterpretation: "PhotometricInterpretation",
	TagThreshholding:             "Threshholding",
	TagFillOrder:                 "FillOrder",
	TagDocumentName:              "DocumentName",
	TagImageDescription:          "ImageDescription",
	TagMake:                      "Make",
	TagModel:                     "Model",
	TagStripOffsets:              "StripOffsets",
	TagOrientation:               "Orientation",
	TagSamplesPerPixel:           "SamplesPerPixel",
	TagRowsPerStrip:              "RowsPerStrip",
	TagStripByteCounts:           "StripByteCounts",
	TagMinSampleValue:            "MinSampleValue",
	TagMaxSampleValue:            "MaxSampleValue",
	TagXResolution:               "XResolution",
	TagYResolution:               "YResolution",
	TagPlanarConfiguration:       "PlanarConfiguration",
	TagPageName:                  "PageName",
	TagT4Options:                 "T4Options",
	TagT6Options:                 "T6Options",
	TagResolutionUnit:            "ResolutionUnit",
	TagPageNumber:                "PageNumber",
	TagSoftware:                  "Software",
	TagDateTime:                  "DateTime",
	TagArtist:                    "Artist",
	TagHostComputer:              "HostComputer",
	TagPredictor:                 "Predictor",
	TagColorMap:                  "ColorMap",
	TagTileWidth:                 "TileWidth",
	TagTileLength:                "TileLength",
	TagTileOffsets:               "TileOffsets",
	TagTileByteCounts:            "TileByteCounts",
	TagSubIFDs:                   "SubIFDs",
	TagInkSet:                    "InkSet",
	TagExtraSamples:              "ExtraSamples",
	TagSampleFormat:              "SampleFormat",
	TagSMinSampleValue:           "SMinSampleValue",
	TagSMaxSampleValue:           "SMaxSampleValue",
	TagJPEGTables:                "JPEGTables",
	TagJPEGProc:                  "JPEGProc",
	TagJPEGInterchangeFormat:     "JPEGInterchangeFormat",
	TagJPEGInterchangeFormatLen:  "JPEGInterchangeFormatLength",
	TagJPEGRestartInterval:       "JPEGRestartInterval",
	TagJPEGQTables:               "JPEGQTables",
	TagJPEGDCTables:              "JPEGDCTables",
	TagJPEGACTables:              "JPEGACTables",
	TagYCbCrCoefficients:         "YCbCrCoefficients",
	TagYCbCrSubSampling:          "YCbCrSubSampling",
	TagYCbCrPositioning:          "YCbCrPositioning",
	TagReferenceBlackWhite:       "ReferenceBlackWhite",
	TagXMP:                       "XMP",
	TagCopyright:                 "Copyright",
	TagModelPixelScale:           "ModelPixelScale",
	TagModelTiepoint:             "ModelTiepoint",
	TagModelTransformation:       "ModelTransformation",
	TagGeoKeyDirectory:           "GeoKeyDirectory",
	TagGeoDoubleParams:           "GeoDoubleParams",
	TagGeoASCIIParams:            "GeoAsciiParams",
	TagGDALMetadata:              "GDAL_METADATA",
	TagGDALNoData:                "GDAL_NODATA",
	TagLercParameters:            "LercParameters",
}

// TagName returns the conventional name of a TIFF tag, or "" if unknown.
func TagName(id uint16) string { return tagNames[id] }

var compressionNames = map[uint16]string{
	CompressionNone:         "None",
	CompressionCCITTRLE:     "CCITT RLE",
	CompressionCCITTFax3:    "CCITT Fax3",
	CompressionCCITTFax4:    "CCITT Fax4",
	CompressionLZW:          "LZW",
	CompressionOJPEG:        "Old-style JPEG",
	CompressionJPEG:         "JPEG",
	CompressionAdobeDeflate: "Deflate",
	CompressionCCITTRLEW:    "CCITT RLEW",
	CompressionPackBits:     "PackBits",
	CompressionDeflate:      "Deflate (legacy)",
	CompressionLZMA:         "LZMA",
	CompressionLERC:         "LERC",
	CompressionZSTD:         "ZSTD",
	CompressionWebP:         "WebP",
	CompressionJPEGXL:       "JPEG XL",
	CompressionJPEGXLDNG:    "JPEG XL (DNG)",
}

// CompressionName returns a human readable name for a TIFF compression value.
func CompressionName(c uint16) string {
	if n, ok := compressionNames[c]; ok {
		return n
	}
	return "Unknown"
}
