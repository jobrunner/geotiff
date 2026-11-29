// Package geotiff reads TIFF, BigTIFF, GeoTIFF and Cloud Optimized GeoTIFF
// files in pure Go, without cgo or bindings to C, C++ or Rust libraries.
//
// The library is meant to be embedded in any kind of application that reads
// raster data. It understands all common TIFF layouts, sample types and
// compressions, reads single pixels, windows, polygons and map tiles from
// local files or, with HTTP range requests, from remote Cloud Optimized
// GeoTIFFs, and converts between WGS 84 and the common projected coordinate
// systems. A Dataset is safe for concurrent use, decoded blocks are kept in
// a shared size-bounded cache, and a lookup in a cached block takes a few
// tens of nanoseconds without allocating.
//
// # Opening files
//
//	ds, err := geotiff.OpenFile("landcover.tif")              // local file
//	ds, err := geotiff.OpenURL(ctx, "https://.../dem.cog.tif") // HTTP range requests
//	ds, err := geotiff.Open(ctx, readerAt, size)              // any io.ReaderAt
//
// Open each file once and share the Dataset between goroutines. Pass one
// Cache to every Open call of a process with WithCache to bound the memory
// used for decoded blocks.
//
// # Point queries
//
// Sample takes coordinates in the raster's CRS, SampleLonLat takes WGS 84
// longitude/latitude and projects them with package crs, SamplePixel takes
// pixel indices and SampleBatch answers many points at once, loading every
// needed block once and in parallel. Results carry a Status that separates
// three cases callers usually must not conflate:
//
//   - Outside: the location is not covered by the raster.
//   - NoData: covered, but the pixel holds no data (see below).
//   - Valid: the pixel holds data.
//
// A pixel is NoData when the first of these rules applies, in this order:
// the codec's validity mask (LERC) marks it invalid, the internal
// transparency mask is 0, the alpha band is 0, or every band except the
// alpha band equals the nodata value. The LERC validity mask also applies to
// integer data, where GDAL ignores it. The alpha band is never compared with
// the nodata value, except under WithoutMask, where no band is treated as
// alpha and every band is compared. A NaN nodata value matches every NaN;
// Int64 and Uint64 samples are compared as integers with the exact nodata
// value (see WithNoDataInt64 and WithNoDataUint64). Point queries, windows, polygon
// queries and package tile apply the same rules to the same pixel.
//
// Values are the raw band samples as float64. GDAL scale and offset are
// available with Dataset.Band.
//
// # Windows and polygons
//
// ReadWindow reads a rectangle, optionally resampled (nearest neighbour)
// from the best matching overview. Raster.Mask is 0 for pixels invalid by
// the LERC validity mask, the internal mask or the alpha band and for pixels
// outside the raster; it is always set when the window extends beyond the
// raster. Dataset.NoDataAt applies the nodata rule to a pixel of the
// window. PolygonPixels and PolygonStats visit the pixels whose centre lies
// inside a polygon (zonal statistics, class histograms for categorical
// rasters).
//
// # Format support
//
// Container: classic TIFF and BigTIFF, little- and big-endian, strips and
// tiles, pixel and band interleaving, multiple IFDs (overviews, masks,
// pages), lazily loaded tile offset arrays for very large files, sparse
// files, and libtiff's strip chopping for large uncompressed strips.
//
// Samples: 1 to 64 bit unsigned and signed integers (any bit depth,
// including 1, 2, 4, 12 and 24 bit), 16-, 24-, 32- and 64-bit floats, and
// complex integers and floats. Predictors 2 (horizontal) and 3 (floating
// point) for all applicable widths.
//
// Compression: none, LZW (including old-style), Deflate/zlib, PackBits,
// ZSTD, LZMA (xz with delta filter), LERC (versions 1-6, also wrapped in
// Deflate or ZSTD), JPEG (including YCbCr and JPEGTables), old-style JPEG,
// WebP (lossy and lossless) and CCITT RLE, RLEW, Group 3 (1D/2D) and
// Group 4. Further schemes, for example JPEG XL, can be added with
// codec.Register.
//
// Photometric handling follows GDAL: CMYK is converted to RGBA and
// non-JPEG YCbCr to RGB, JPEG YCbCr is decoded to RGB, all other data
// (including MinIsWhite and palette indices) is returned as stored.
//
// GeoTIFF: GeoKeyDirectory (GeoTIFF 1.0 and 1.1 key names), ModelTiepoint
// plus ModelPixelScale, ModelTransformation (rotated and sheared rasters),
// GCPs, RasterPixelIsPoint (with GDAL's half pixel convention), EPSG and
// user-defined projected CRSs, and GDAL's GDAL_NODATA and GDAL_METADATA tags.
//
// Lossless data decodes bit-identically to GDAL; the test suite compares
// several hundred files against GDAL and the libtiff and GDAL test corpora.
// Lossy JPEG output differs from libjpeg by at most a few levels because the
// Go JPEG decoder uses a different inverse DCT.
//
// # Untrusted input
//
// All offsets and sizes read from a file are validated before memory is
// allocated, and WithMaxBlockBytes, the operation budget of
// WithMaxOperationBytes (output plus the blocks a call holds, default
// 512 MiB) and PolygonOptions.MaxPixels bound the cost of a single call.
// Open fails with ErrTooLarge when the directories of a file need more than
// min(256 MiB, max(16 MiB, 2 x file size)) bytes of tag values.
// Every read takes a context.Context. Damaged block data (short streams,
// JPEG or WebP images smaller than their block, blocks beyond the end of the
// file, damaged CCITT data) is decoded as far as possible and reported by
// Dataset.Diagnostics; WithStrictDecoding makes it an error matching
// ErrFormat.
//
// # Related packages
//
// Package crs converts between WGS 84 and projected coordinate reference
// systems, package tile renders XYZ map tiles in Web Mercator, package
// source provides the HTTP range reader used by OpenURL, and package codec
// holds the decompressors and their registry.
package geotiff
