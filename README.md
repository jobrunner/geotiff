# geotiff

A pure Go library for reading TIFF, BigTIFF, GeoTIFF and Cloud Optimized
GeoTIFF (COG) files.

geotiff has no cgo and no bindings to C, C++ or Rust libraries such as GDAL,
libtiff or PROJ. It builds into static binaries, cross-compiles without a C
toolchain (including to WebAssembly) and is small enough to embed wherever
raster data has to be read: in command line tools, batch jobs, services or
desktop applications. The quick start program below compiles to 4.5 MB.

- **Broad format support.** Classic TIFF and BigTIFF, strips and tiles,
  integer, floating point and complex samples of any bit depth, and all
  common compressions: LZW, Deflate, ZSTD, LZMA, PackBits, LERC, JPEG, WebP
  and CCITT fax.
- **Georeferencing included.** GeoKeys, affine and rotated transforms,
  nodata values, masks and conversions between WGS 84 and the common
  projected coordinate systems.
- **Read what you need.** Single pixels, windows from the best matching
  overview, the pixels inside a polygon, or map tiles, from local files or
  remote COGs over HTTP range requests, fetching only the blocks involved.
- **Efficient when shared.** A `Dataset` is safe for concurrent use, decoded
  blocks live in a size-bounded cache, and a lookup in a cached block takes
  about 25 ns without allocating.
- **GDAL compatible.** Lossless data decodes bit-identically to GDAL, and
  the supported projections agree with PROJ to better than 1 mm.

## Status

The library is complete for reading and is tested extensively (see
[Testing](#testing)). Releases follow Semantic Versioning; see
[CHANGELOG.md](CHANGELOG.md). Until v1.0.0 the API may still change.

## Installation

```sh
go get github.com/jobrunner/geotiff
```

Requires Go 1.26 or later. All dependencies are pure Go:
`github.com/klauspost/compress` (Deflate, ZSTD), `github.com/ulikunitz/xz`
(LZMA2) and `golang.org/x/image` (WebP).

## Quick start

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/jobrunner/geotiff"
)

func main() {
	ds, err := geotiff.OpenFile("landcover.tif")
	if err != nil {
		log.Fatal(err)
	}
	defer ds.Close()

	// Longitude and latitude in WGS 84; the point is projected into the
	// raster's CRS.
	s, err := ds.SampleLonLat(context.Background(), 9.18, 48.78)
	if err != nil {
		log.Fatal(err)
	}
	switch s.Status {
	case geotiff.Valid:
		fmt.Println("value:", s.Values[0])
	case geotiff.NoData:
		fmt.Println("covered by the raster, but no data at this location")
	case geotiff.Outside:
		fmt.Println("not covered by the raster")
	}
}
```

## Usage

### Opening files

```go
ds, err := geotiff.OpenFile(path)                     // local file
ds, err := geotiff.OpenURL(ctx, "https://host/x.tif")  // HTTP range requests
ds, err := geotiff.Open(ctx, readerAt, size)           // any io.ReaderAt
```

Options: `WithCache`, `WithNoData` (`WithNoDataInt64` and `WithNoDataUint64`
for exact 64-bit integers), `WithIgnorePixelIsPoint`, `WithoutMask`,
`WithMaxBlockBytes`, `WithMaxOperationBytes`, `WithStrictDecoding` and
`WithHTTPOptions` (HTTP client, request headers such as `Authorization`,
block size, cache size, retries).

Damaged block data is decoded as far as possible by default, like libtiff
and GDAL do: a compressed stream that ends early, or a JPEG or WebP image
with fewer rows or columns than its block, leaves the rest of the block
zero; a block that reaches beyond the end of the file is decoded from the
bytes that exist; CCITT fax data is decoded as far as possible.
`Dataset.Diagnostics` lists each such recovery with image, block and what
was recovered. A recovery is listed each time its block is decoded, so a
block that was evicted from the cache and decoded again is listed again.
The first 32 recoveries are listed; a final entry "N more recoveries not
listed" ("1 more recovery not listed" for one) counts the rest. With `WithStrictDecoding` the read of the block
fails with an error matching `ErrFormat` instead. Strict mode also rejects
CCITT Group 3 data without EOL codes, which libtiff 4.7.1 and later decodes
with a warning.

### Concurrency and memory

Open each file once and share the `Dataset` between all goroutines. Decoded
blocks are kept in a `Cache`; by default all datasets share one 256 MiB
cache. Applications that open many files can create one cache sized for
their memory budget:

```go
cache := geotiff.NewCache(1 << 30)
dem, err := geotiff.OpenURL(ctx, demURL, geotiff.WithCache(cache))
clc, err := geotiff.OpenFile("clc.tif", geotiff.WithCache(cache))
```

Concurrent requests for the same block decode it only once. A remote dataset
additionally keeps up to 32 MiB of raw file blocks (`HTTPOptions.CacheSize`).

Two options bound memory, both in bytes as `int64`; a value <= 0 keeps the
default:

| Option | Bounds | Default |
|---|---|---|
| `WithMaxBlockBytes` | one strip or tile, compressed and decoded | 256 MiB |
| `WithMaxOperationBytes` | one read operation: output plus the blocks it holds | 512 MiB |

The effective block limit is the smaller of the two values. Earlier
versions limited the output of a read to 2 GiB. Operations, blocks and
decoder scratch above a limit fail with `ErrTooLarge`. Parallel
prefetch decodes up to max(4, GOMAXPROCS) blocks at once; the scratch of
those decodes is bounded per block and not part of the budget. The cache
also holds the offset chunks of strip and tile offsets; `NewCache(0)`
re-reads them on every lookup.

### Point queries

| Method | Coordinates |
|---|---|
| `Sample(ctx, x, y)` | raster CRS |
| `SampleLonLat(ctx, lon, lat)` | WGS 84, projected with package `crs` |
| `SamplePixel(ctx, col, row)` | pixel indices |
| `SampleInto(ctx, x, y, dst)` | raster CRS, without allocating |
| `SampleBatch(ctx, points)` | many points; each block is loaded once, blocks in parallel |

`PixelValue.Values` holds the raw value of every band, `PixelValue.Status`
tells whether the location is outside the raster, has no data or is valid
(see [Valid pixels and nodata](#valid-pixels-and-nodata)). GDAL scale and
offset are available through `ds.Band(i)`. A point exactly on the right or
bottom edge belongs to the raster.

For geographic rasters whose extent exceeds -180 to 180 degrees (rasters in
0 to 360 degrees longitude), `SampleLonLat` retries a location outside the
raster with the longitude shifted by 360 degrees.
`ds.AlternateLongitude(lon)` returns that longitude, and the tile renderer
applies the same retry.

### Valid pixels and nodata

A pixel inside the raster is `NoData` when the first of these rules applies,
checked in this order, and `Valid` otherwise:

1. The codec's validity mask marks it invalid (LERC; with separate planes,
   only when every plane marks it invalid). This also applies to integer
   data, where GDAL ignores the LERC mask.
2. The internal transparency mask is 0.
3. The alpha band is 0.
4. Every band except the alpha band equals the nodata value.

Unless `WithoutMask` is set, the alpha band is never compared with the
nodata value, and a pixel with no band besides the alpha band is never
nodata by rule 4. With `WithoutMask`, no band is treated as alpha: rules 2
and 3 do not apply, and rule 4 compares every band, including the alpha
band. A NaN nodata value
matches every NaN. Float32 rasters compare at float32 precision. Int64 and
Uint64 rasters compare the stored integers with the exact nodata value:
`GDAL_NODATA` is parsed as an integer for them, and `WithNoDataInt64` and
`WithNoDataUint64` set it without passing through float64.

Point queries (`SamplePixel`, `Sample`, `SampleLonLat`, `SampleInto`,
`SampleBatch`), windows (`Raster.Mask` for rules 1 to 3 plus
`ds.NoDataAt` for rule 4), polygon queries and map tiles apply the same
rules. Windows and tiles read from an overview level use the mask of that
level.

### Windows and overviews

```go
// The whole raster resampled to 512x512 (nearest neighbour), read from the
// most suitable overview.
r, err := ds.ReadWindow(ctx, geotiff.Window{Width: ds.Width(), Height: ds.Height()},
	geotiff.OutputSize(512, 512))
v := r.At(x, y, band) // r.Mask marks pixels hidden by the mask, alpha band or LERC validity mask
nodata := ds.NoDataAt(r, x, y) // nodata value on all bands except alpha
```

`r.Mask` holds one byte per output pixel: 0 for pixels invalid by rules 1
to 3 of [Valid pixels and nodata](#valid-pixels-and-nodata) and for pixels
outside the raster, 255 otherwise. Pixels outside the raster hold the
nodata value (zero without one). `r.Mask` is always set when the window
extends beyond the raster; it is nil when the window lies inside the
raster, the dataset has neither an internal mask nor an alpha band and no
block of the window carries a LERC validity mask with invalid pixels.
`ds.NoDataAt` compares the bands the window selected (`Bands`); a window
of the alpha band alone is never nodata.

`ReadOverviewWindow(ctx, level, win)` reads pixels of one overview level in
that level's own pixel grid, for callers that resample themselves.

### Polygons

```go
st, err := ds.PolygonStats(ctx, polygon, &geotiff.PolygonOptions{Histogram: true})
```

`PolygonPixels` visits and `PolygonStats` summarises the pixels whose centre
lies inside a polygon (even-odd rule, rings after the first are holes). The
histogram counts class values of categorical rasters. `MaxPixels` limits the
cost of a single call. `PolygonStats` counts a band of a pixel as nodata
(`NoDataCount`) when the pixel is `NoData`, the band value is NaN, or the
band itself equals the nodata value; the alpha band is not compared unless
`WithoutMask` is set.

### Coordinate reference systems

`ds.EPSG()`, `ds.Projection()`, `ds.FromLonLat` and `ds.ToLonLat` connect the
raster to WGS 84 through package [`crs`](crs). It is deliberately small and
not a replacement for PROJ: it covers the projection methods most rasters
use (Transverse Mercator (UTM, Gauss-Krüger), Mercator and Web Mercator,
Lambert Conformal Conic, Lambert Azimuthal Equal Area, Albers, polar and
oblique stereographic, equirectangular and Swiss oblique Mercator) for 187
EPSG codes (`crs.SupportedEPSG()`) and for user-defined GeoTIFF projections
of these methods. Datum shifts use 7-parameter Helmert transformations; grid
based shifts (NTv2 and similar), vertical datums and time-dependent
transformations are not supported. Rasters in other coordinate systems can
still be read; only the WGS 84 conversions report `ErrUnsupported`.

### Map tiles

Package [`tile`](tile) renders XYZ tiles for Leaflet, OpenLayers or MapLibre
in Web Mercator from rasters in any CRS supported by `crs`. A tile reads only
the window of the overview level that matches its zoom level.

```go
r := &tile.Renderer{DS: ds, Colors: classes} // tile.Classes, FromColorMap, RGB or Ramp
img, empty, err := r.Render(ctx, z, x, y)
png, err := tile.EncodePNG(img)
```

Tile pixels of `NoData` raster pixels are transparent. `Renderer.Size` is
the tile size in pixels (default 256); the minimum is `tile.MinSize` (32
pixels), and `Render` returns an error for a smaller positive size. `Render`
also returns an error when the dataset has no CRS or one that package `crs`
does not support. `tile.AutoRamp` derives a colour ramp from the valid
values of the first band of the coarsest overview.

### Lower level access

`ds.Images()` returns every IFD (overviews, masks, pages) with its tags,
`ds.GeoKeys()` the parsed GeoKey directory and `ds.Metadata()` GDAL's
metadata. Decoders for further compression schemes can be added with
`codec.Register`.

## Command line tool

[`cmd/geotiffinfo`](cmd/geotiffinfo) prints the structure and georeferencing
of a local or remote file and queries locations:

```sh
go run ./cmd/geotiffinfo -geokeys -lonlat 9.18,48.78 file-or-url.tif
```

## Examples

- [`examples/pointserver`](examples/pointserver): a small web service with
  point, batch and polygon queries, XYZ map tiles and a Leaflet map, shown
  with the Thünen *Dominant Tree Species for Germany (2022/2023)* map.
- [`example_test.go`](example_test.go): runnable examples, also shown in the
  package documentation.

## Supported formats

| Area | Support |
|---|---|
| Container | TIFF and BigTIFF, little and big endian; strips and tiles; pixel and band interleaving; overviews, transparency masks, multiple pages; sparse files |
| Sample types | unsigned and signed integers of 1 to 64 bits (including 1, 2, 4, 12 and 24 bits); 16-, 24-, 32- and 64-bit floats; complex integers and floats |
| Predictors | 2 (horizontal) and 3 (floating point) |
| Compression | none, LZW, Deflate, PackBits, ZSTD, LZMA, LERC (versions 1 to 6, optionally wrapped in Deflate or ZSTD), JPEG, old-style JPEG, WebP, CCITT RLE, RLEW, Group 3 and Group 4 |
| Colour | as in GDAL: CMYK is converted to RGBA and YCbCr to RGB; other data, including palette indices, is returned as stored |
| GeoTIFF | GeoKey directory (GeoTIFF 1.0 and 1.1), tie point and pixel scale, model transformation (rotated rasters), GCPs, PixelIsPoint, EPSG and user-defined CRSs, GDAL nodata and metadata (scale, offset, unit, description) |

Not supported; such files fail with `ErrUnsupported`: JPEG XL (a decoder can
be registered with `codec.Register(codec.JPEGXL, …)`), 12-bit and
4-component JPEG, NeXT, ThunderScan, SGILog, conversion of CIELab to RGB, and
nested SubIFD trees. One level of SubIFDs is read. Overviews and masks are
taken only from the chain of the main page or from its SubIFDs; those of
other pages are ignored.

## Accuracy

- Lossless data (all compressions except JPEG and lossy WebP) decodes
  bit-identically to GDAL 3.13.
- Lossy WebP decoded identically to GDAL in the test corpus, because the
  colour conversion reproduces libwebp's arithmetic. JPEG differs from
  libjpeg by at most a few levels, because Go's JPEG decoder uses a
  different inverse DCT.
- Projections agree with PROJ 9.8 to better than 1 mm. Datum shifts can
  differ from PROJ by up to a few metres where PROJ uses a grid based
  transformation; NAD83 is treated as identical to WGS 84.
- Map tiles match `gdalwarp -r near` at the same overview level; the
  approximate pixel transformation changed fewer than 0.01 % of the pixels
  of a test tile.

## Performance

Measured with `go test -bench .` on an Apple M5, Go 1.24.4:

| Operation | Time |
|---|---|
| Point query on a cached block | 25 ns, no allocation |
| Point query on a cached block, 10 goroutines | 44 ns per query (about 22 million queries per second) |
| Point query with projection from WGS 84 to UTM | 190 ns |
| Point query decoding a 64×64 DEFLATE tile from a local file | 26 µs |
| Rendering a 256×256 map tile (LAEA to Web Mercator) | 0.6 ms |
| Opening a remote COG (one range request, localhost) | 0.14 ms |

## Security

Raster files are often untrusted input. The reader validates all offsets and
sizes, never trusts byte counts beyond the end of the file, limits the size
of a single block (`WithMaxBlockBytes`, default 256 MiB), the memory of a
read operation (`WithMaxOperationBytes`, default 512 MiB: a window read
holds its output plus as many blocks as the budget allows), the tag values
`Open` reads from the directories (`ErrTooLarge` above min(256 MiB,
max(16 MiB, 2 x file size))) and the size of a polygon query, and is fuzz
tested from the TIFF header down to
every codec. Please report vulnerabilities as described in
[SECURITY.md](SECURITY.md).

## Testing

```sh
make test      # all tests
make race      # with the race detector
make lint      # golangci-lint, including gosec
make vuln      # govulncheck
make licenses  # dependency licenses compatible with Apache-2.0
make fuzz      # every fuzz target (FUZZTIME=1m)
make mutation  # mutation testing per package (gremlins)
make sbom      # CycloneDX SBOM in sbom.cdx.json
make coverage  # statement coverage per package against its floor
make apicheck  # API changes since the last release
make bench-compare BASE=main  # benchmarks against another revision
sh testdata/fetch.sh && go test -run TestExternalCorpus -v .
```

CI runs the tests on the maintained Go releases, golangci-lint, a license
check of the dependencies and of code derived from other projects, govulncheck,
gitleaks, zizmor, short fuzz runs of every fuzz target (with nightly and
weekly long runs), mutation testing of changed packages and commit message
checks. Pull requests also pass these quality gates; their
floors and tolerances live in `.github/quality` and were derived from
repeated measurements on the CI runner:

- Coverage: the statement coverage of every package must not fall below its
  floor in `coverage.txt`.
- Mutation testing: test efficacy and mutator coverage of every changed
  package must not fall below the floors in `mutation.txt`, and no mutant
  may survive or stay uncovered on a line the pull request adds or changes,
  unless `mutation-equivalent.txt` lists it as equivalent.
- API compatibility: an incompatible change of the exported API since the
  latest release requires a commit marked as a breaking change.
- Benchmarks: the benchmarks of the pull request and of its base run in turns
  on the same runner; allocs/op must not rise, B/op may rise by at most the
  tolerance in `bench.txt`, and ns/op fails when a one-sided Mann-Whitney
  test, adjusted by Holm over the benchmarks that are not excluded, finds a
  significant rise larger than the minimum effect in `bench.txt`.

After a weekly full mutation run in which every package passed, a pull
request raises the coverage floors to the new measurement and the mutation
floors to the minimum of three comparable measurements: that of the run and
the newest comparable ones of the three preceding full runs on `main` whose
package jobs all passed. Floors are never lowered automatically.
release-please versions the module, keeps [CHANGELOG.md](CHANGELOG.md) and
publishes the releases; the SBOM is attached to every release.

- `testdata/gdal` holds 288 files written by GDAL 3.13 that cover every
  combination of compression, data type, predictor, layout, byte order and
  BigTIFF, odd bit depths, masks, overviews, sparse files and CRS variants.
  The reference is GDAL's own decoding and PROJ's transformation;
  `testdata/gen.py` regenerates the files. Two templates with a recipe
  describe BigTIFFs whose last tile lies beyond 4 GiB; the tests expand
  them into sparse files.
- `testdata/fetch.sh` downloads the GDAL autotest files at a pinned commit,
  the libtiff test images and the OSGeo GeoTIFF samples and checks each
  file against `testdata/external.sha256`; `TestExternalCorpus` compares
  every file with `gdalinfo -checksum`.
- `lerc/testdata`, `internal/ccitt/testdata` and `crs/testdata` hold the
  reference data of the sub-packages; their READMEs describe origin and
  license.

## Project layout

```
.                 package geotiff: file structure, decoding, queries
codec/            decompressors and the decoder registry
crs/              coordinate transformations between WGS 84 and projected CRSs
lerc/             LERC2 decoder
tile/             XYZ map tile rendering
source/           HTTP range reader
internal/ccitt/   CCITT fax decoder
cmd/geotiffinfo/  command line tool
examples/         example applications
```

## License

Copyright 2026 Jo Brunner. Licensed under the
[Apache License, Version 2.0](LICENSE).

Parts of the code are derived from other open source projects: the LERC
decoder from Esri LERC (see [lerc/NOTICE](lerc/NOTICE), which includes
Esri's patent grant), the CCITT decoder and some colour conversions from
libtiff, two projections from PROJ, chroma upsampling from libjpeg and
libwebp, and the 24-bit float conversion from GDAL. [NOTICE](NOTICE) lists
them, [LICENSES](LICENSES) contains their license texts, and each derived
file names its origin in a header comment.

The design was informed by [tingold/gocog](https://github.com/tingold/gocog);
no code was taken from it. [docs/migrating-from-gocog.md](docs/migrating-from-gocog.md)
maps its API to this library.
