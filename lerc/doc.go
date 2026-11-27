// Copyright 2026 Jo Brunner
// SPDX-License-Identifier: Apache-2.0
//
// Derived from Esri LERC (https://github.com/Esri/lerc),
// Copyright 2015-2026 Esri, licensed under the Apache License 2.0.
// Changes: the C++ LERC2 decoder was translated to Go and adapted to this
// package's API. See lerc/NOTICE for Esri's notice, including the patent grant.

// Package lerc is a pure Go decoder for Esri LERC2 blobs (Limited Error
// Raster Compression, https://github.com/Esri/lerc), as used for TIFF
// Compression = 34887 (COMPRESSION_LERC) by libtiff/GDAL and in Cloud
// Optimized GeoTIFFs.
//
// It is a port of the reference C++ decoder (Lerc2.cpp, BitStuffer2.cpp,
// Huffman.cpp, RLE.cpp, BitMask.cpp and the fpl_* lossless float codec) and
// supports all Lerc2 codec versions 1 to 6:
//
//   - v1: tiled micro blocks (8x8, optionally 16x16) with bit stuffing
//     (simple and LUT variant), raw binary fallback per block, "constant
//     block" shortcuts, whole image raw fallback ("one sweep"), RLE
//     compressed validity mask, all-constant / zMin == zMax images.
//   - v2: Huffman and delta Huffman coding for 8 bit types (int8/uint8 at
//     maxZError 0.5, i.e. lossless).
//   - v3: Fletcher-32 checksum of the blob (verified, ErrChecksum) and a new
//     bit stuffing layout (LSB first; older blobs use the MSB first layout).
//   - v4: nDepth > 1 values per pixel, per-depth min/max ranges, non-delta
//     Huffman mode.
//   - v5: delta encoding of a block relative to the previous depth.
//   - v6: extended header (number of following blobs, noData values for
//     invalid samples inside valid pixels, "all integer" flag) and lossless
//     compression for float32/float64 (byte planes, predictor, Huffman).
//
// Legacy Lerc1 ("CntZImage") blobs and big-endian Lerc2 blobs (dropped by
// Esri in v1) are not supported. NaN values cannot occur in decoded data:
// the encoder converts NaN into invalid pixels (mask) or, for nDepth > 1
// pixels that are only partly NaN, into a noData value.
//
// Decoded samples are returned little-endian, pixel-interleaved (depth
// fastest) and row-major, with invalid pixels set to zero. A Blob's Mask is
// nil when all pixels are valid.
//
// # Use in TIFF (libtiff tif_lerc.c, GDAL)
//
// Tags:
//
//   - Compression (259) = 34887.
//   - LercParameters (50674, LONG, count >= 2): [0] = Lerc2 codec version the
//     writer requested (GDAL always writes 4; libtiff only warns if the blob
//     version differs, so any version 1..6 must be accepted), [1] =
//     additional compression applied on top of the Lerc blob: 0 = none,
//     1 = Deflate (zlib stream with RFC 1950 header), 2 = Zstandard (frame).
//     If the tag is missing libtiff assumes [4, 0]. Further values are
//     ignored.
//   - Predictor is not used with LERC; MaxZError is not stored in TIFF tags
//     (GDAL only reports it as metadata). It is not needed for decoding.
//
// Per strip or tile: read the raw bytes, undo the additional compression,
// then call Decode on the result. The decoded size must equal the segment
// size: tiles are always full TileWidth x TileLength (edge tiles padded);
// strips are ImageWidth x min(RowsPerStrip, ImageLength - firstRow), i.e.
// the last strip blob is shorter. libtiff rejects blobs whose data type,
// width, height or nDim do not match and requires the sum of the blob
// sizes to equal the decompressed size. Lerc data type mapping by
// SampleFormat/BitsPerSample: int8=0 (DTChar), uint8=1, int16=2, uint16=3,
// int32=4, uint32=5, float32=6, float64=7.
//
// Bands:
//
//   - PlanarConfiguration = 2 (separate): one blob per strip/tile with
//     nDim = 1.
//   - PlanarConfiguration = 1 (contiguous): normally one blob with
//     nDim = SamplesPerPixel (pixel-interleaved, exactly the TIFF chunky
//     layout). Exceptions:
//     (a) uint8 with the last ExtraSample = 2 (unassociated alpha) and
//     blob nDim = SamplesPerPixel-1: the alpha sample is not stored; it is
//     rebuilt as 255*mask (255 valid, 0 invalid) and appended to each pixel.
//     (b) float32/float64 with SamplesPerPixel > 1 where some, but not all,
//     samples of a pixel are NaN (GDAL with liblerc >= 3): the segment holds
//     SamplesPerPixel concatenated blobs (Decode returns them in order),
//     each with nDim = 1 and its own mask; sample j of pixel i is value i of
//     blob j, NaN where blob j's mask is 0.
//
// Mask / nodata / NaN handling on decode (GDAL):
//
//   - SampleFormat = 3 (float): invalid pixels (Mask[i] == 0) are set to NaN
//     (float32 0x7FC00000; float64 is that value converted, 0x7FF8000000000000),
//     for all samples of the pixel when nDim > 1 (case (b): per blob).
//     GDAL then reports nodata = NaN for such files.
//   - uint8 with unassociated alpha: see (a) above.
//   - All other cases: the mask is ignored and invalid pixels keep the
//     decoded value, which is 0 (as with the reference lerc_decode).
//   - The Lerc2 v6 per-band noData value (Blob.HasNoData/NoData, only for
//     nDim > 1 and only written by lerc_encode_4D, never by GDAL) is
//     already applied to Data by this package. libtiff's lerc_decode()
//     call would fail on such blobs; the TIFF GDAL_NODATA tag is
//     unrelated to it.
//
// Byte order: Lerc2 blobs are always little-endian. Blob.Data has the
// byte layout of a decompressed strip in file byte order for little-endian
// ("II") TIFFs. For big-endian ("MM") TIFFs libtiff swaps the samples to
// file order before encoding and swaps after decoding, so the Lerc blob
// contains byte-swapped values: Blob.Data must then be interpreted as
// big-endian samples, i.e. handled exactly like the output of any other
// decompressor (byte-swap to native as for Deflate). Such files are only
// meaningful for lossless LERC.
package lerc
