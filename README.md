# gogeotiff

A pure Go reader for TIFF, BigTIFF, GeoTIFF and Cloud Optimized GeoTIFF (COG).
No cgo, no GDAL, no bindings to C, C++ or Rust.

It is designed for REST services that answer *"what is at this coordinate?"*:

- **Fast point queries** – ~180 ns per query on a cached block, zero allocations,
  safe for concurrent use from all request goroutines.
- **Remote files** – `OpenURL` reads COGs with HTTP range requests: one request
  for the header, then only the blocks a query touches, with block caching,
  request coalescing, de-duplication of concurrent fetches, retries and change
  detection (ETag).
- **Honest results** – every query reports `outside` (no coverage), `nodata`
  (covered, but no value: nodata value, internal mask or alpha) or `valid`.
- **GDAL fidelity** – lossless data decodes bit-identically to GDAL; the test
  suite checks several hundred files against GDAL plus the GDAL and libtiff test
  corpora.

```go
ds, err := geotiff.OpenFile("landcover.tif")
if err != nil { ... }
defer ds.Close()

s, err := ds.SampleLonLat(ctx, 9.18, 48.78) // WGS84 lon/lat
switch s.Status {
case geotiff.Valid:   fmt.Println("value:", s.Values[0])
case geotiff.NoData:  fmt.Println("covered, but no data here")
case geotiff.Outside: fmt.Println("not covered by this raster")
}
```

## Installation

```sh
go get github.com/jobrunner/gogeotiff
```

Requires Go 1.24. Dependencies are pure Go: `github.com/klauspost/compress`
(Deflate, ZSTD), `github.com/ulikunitz/xz` (LZMA2) and `golang.org/x/image` (WebP).

## Usage

### Opening

```go
ds, err := geotiff.OpenFile(path)                       // local file
ds, err := geotiff.OpenURL(ctx, "https://host/x.tif")    // HTTP range requests
ds, err := geotiff.Open(ctx, readerAt, size)             // any io.ReaderAt
```

Options: `WithCache`, `WithNoData`, `WithIgnorePixelIsPoint`, `WithoutMask`,
`WithMaxBlockSize`, `WithHTTPOptions` (client, auth headers, block size,
cache size, retries).

A server should create **one** `Cache` sized for its memory budget and pass it
to every `Open` call; by default all datasets share a 256 MiB cache.

```go
cache := geotiff.NewCache(1 << 30)
dem, _ := geotiff.OpenURL(ctx, demURL, geotiff.WithCache(cache))
clc, _ := geotiff.OpenFile("clc.tif", geotiff.WithCache(cache))
```

### Point queries

| Method | Coordinates |
|---|---|
| `Sample(ctx, x, y)` | raster CRS |
| `SampleLonLat(ctx, lon, lat)` | WGS84, projected with package `crs` |
| `SamplePixel(ctx, col, row)` | pixel indices |
| `SampleInto(ctx, x, y, dst)` | raster CRS, allocation free |
| `SampleBatch(ctx, points)` | many points; each block loaded once, in parallel |

`ReadOverviewWindow(ctx, level, win)` reads pixels of one overview level in
that level's own pixel grid, for callers doing their own resampling.

`Sample.Values` holds the raw value of every band. Apply GDAL scale/offset
with `ds.Band(i).Scale` / `.Offset`. Points exactly on the right or bottom
edge belong to the raster.

### Windows, overviews and polygons

```go
// Full raster resampled to 512x512 (nearest neighbour) from the best overview.
r, err := ds.ReadWindow(ctx, geotiff.Window{Width: ds.Width(), Height: ds.Height()},
    geotiff.OutputSize(512, 512))
v := r.At(x, y, band)   // r.Mask marks pixels hidden by mask/alpha

// Zonal statistics with a class histogram (categorical rasters).
st, err := ds.PolygonStats(ctx, polygon, &geotiff.PolygonOptions{Histogram: true})
```

Polygons use the even-odd rule (holes are rings); a pixel belongs to the
polygon when its centre is inside. `MaxPixels` protects servers from huge
requests.

### Coordinate reference systems

`ds.EPSG()`, `ds.Projection()`, `ds.FromLonLat`, `ds.ToLonLat`. Package
[`crs`](crs) converts WGS84 to and from: geographic CRSs, Web Mercator,
UTM (WGS84, ETRS89, NAD83), Transverse Mercator/Gauss-Krüger, Mercator,
Lambert Conformal Conic (1SP/2SP), Lambert Azimuthal Equal Area, Albers,
polar and oblique stereographic, equirectangular and the Swiss oblique
Mercator – via EPSG codes (`crs.SupportedEPSG()`) or user-defined GeoKeys,
with 7-parameter Helmert datum shifts. Accuracy vs. PROJ is better than 1 mm
for projections; grid based datum shifts (NTv2 etc.) are not available.

### Map tiles

Package [`tile`](tile) renders XYZ tiles (Leaflet, OpenLayers, MapLibre) in
Web Mercator from rasters in any CRS supported by `crs`. Each tile reads only
the window of the overview level that matches its zoom; pixel positions are
transformed exactly on a 16 px grid and interpolated in between. With exact
transformation the tiles are identical to `gdalwarp -r near -et 0` at the
same overview level; the grid interpolation changed under 0.01 % of the
pixels of a test tile (GDAL's default approximation: 0.8 %).

```go
r := &tile.Renderer{DS: ds, Colors: classes} // tile.Classes, FromColorMap, RGB, Ramp
img, empty, err := r.Render(ctx, z, x, y)
png, err := tile.EncodePNG(img)
```

### Command line tool

```sh
go run ./cmd/geotiffinfo -geokeys -lonlat 9.18,48.78 file-or-url.tif
```

## Examples

- [`examples/pointserver`](examples/pointserver) – a REST service for point,
  batch and polygon (zonal) queries over several local or remote layers, with
  value-to-attribute mapping for categorical rasters, XYZ map tiles and a
  Leaflet map (OpenStreetMap background, layer legend, click to query):

  ```sh
  cd examples/pointserver
  make data   # Thünen dominant tree species map of Germany (Zenodo, ~410 MB)
  make demo   # http://localhost:8080/
  curl 'localhost:8080/v1/query?lon=8.205&lat=48.032'
  ```

  The demo layer is the Thünen *Dominant Tree Species for Germany (2022/2023)*
  map (Blickensdörfer et al. 2026, [doi:10.5281/zenodo.22689196](https://doi.org/10.5281/zenodo.22689196),
  CC BY 4.0): a 66000 × 87000 pixel BigTIFF COG in EPSG:3035, served unchanged.
  `make data TREE_SPECIES_LOCAL=/path/to/file.tif` links an existing copy
  instead of downloading.

- [`example_test.go`](example_test.go) – runnable godoc examples.
- [`cmd/geotiffinfo`](cmd/geotiffinfo) – metadata dump and location queries,
  reports the number of HTTP requests for remote files.

## Format support

| Area | Supported |
|---|---|
| Container | TIFF, BigTIFF; little/big endian; strips, tiles; pixel/band interleave; overviews, masks, multi-page; sparse files; lazy offset arrays; strip chopping |
| Sample types | unsigned/signed integers of 1–64 bits (incl. 1, 2, 4, 12, 24 bit), float 16/24/32/64, complex int16/int32/float32/float64 |
| Predictors | 2 (horizontal, 8/16/32/64 bit), 3 (floating point) |
| Compression | None, LZW (incl. old-style), Deflate, PackBits, ZSTD, LZMA, LERC 1–6 (+Deflate/ZSTD), JPEG, old-style JPEG, WebP, CCITT RLE/RLEW/G3/G4 |
| Photometric | as GDAL: CMYK→RGBA, YCbCr→RGB, others returned as stored (palette via `ColorMap`) |
| GeoTIFF | GeoKeys 1.0/1.1, tiepoint+scale, ModelTransformation (rotation), GCPs, PixelIsPoint, EPSG and user-defined CRS, GDAL_NODATA, GDAL_METADATA (scale, offset, unit, description) |

Not supported (they fail with `ErrUnsupported`): JPEG XL (register a decoder
with `codec.Register(codec.JPEGXL, ...)`), 12-bit JPEG, 4-component JPEG,
NeXT, ThunderScan, SGILog/LogLuv, CIELab→RGB conversion, SubIFD trees.

## Performance

Apple M-series, `go test -bench . `:

| Benchmark | Result |
|---|---|
| Point query, cached block | 180 ns, 0 allocs |
| Point query, cached, 10 goroutines | 115 ns/op aggregate |
| Point query with WGS84→UTM projection | 650 ns |
| Point query decoding a 64×64 DEFLATE tile | ~8 µs decode + I/O |
| Open remote COG (one range request) | 0.65 ms on localhost |

## Testing

```sh
go test ./...                       # unit, conformance and API tests
go test -race ./...
sh testdata/fetch.sh && go test -run TestExternalCorpus -v .   # third-party corpora vs. GDAL
go test -fuzz FuzzOpen .            # whole-pipeline fuzzing
```

- `testdata/gdal` – 288 files written by GDAL 3.13 covering every codec ×
  data type × predictor × layout × byte order × BigTIFF combination, odd bit
  depths, masks, overviews, sparse files and CRS variants. `testdata/gen.py`
  regenerates them; the reference is GDAL's own decoding (SHA-256 of the
  pixels) and PROJ's coordinate transformation.
- `testdata/fetch.sh` downloads the GDAL autotest TIFFs, the libtiff test
  images and the OSGeo GeoTIFF samples; `TestExternalCorpus` compares every
  file with `gdalinfo -checksum`.
- `lerc/testdata`, `internal/ccitt/testdata` and `crs/testdata` hold the
  reference data of the sub-packages (Esri LERC, GDAL autotest, libtiff,
  PROJ); see the READMEs there for origin and licenses.

## Migrating from tingold/gocog

| gocog | gogeotiff |
|---|---|
| `gocog.Read(f)` / `gocog.Open(path, nil)` | `geotiff.OpenFile(path)`, `geotiff.Open(ctx, r, size)`, `geotiff.OpenURL(ctx, url)` |
| `cog.ReadWindow(gocog.Rectangle{...})` | `ds.ReadWindow(ctx, geotiff.Window{...})` |
| `RasterData.At(band, x, y)` (raw `uint64` bits) | `Raster.At(x, y, band)` (`float64` value), `Raster.Data` for raw bytes |
| `cog.DataType()`, `cog.BandCount()` | `ds.DataType()`, `ds.BandCount()` |
| mutex per COG, own window cache | not needed: `Dataset` is concurrent and caches decoded blocks |
| DEFLATE tiles unreliable | all codecs verified against GDAL |
| WhiteIsZero inverted | values returned as stored, like GDAL |

A point query that previously needed a 1×1 `ReadWindow` plus manual nodata
handling is `ds.Sample(ctx, x, y)` with a `Status`.

## Layout

```
.                  package geotiff: TIFF/GeoTIFF parsing, decoding, queries
codec/             decompressors and the decoder registry
crs/               WGS84 <-> projected CRS transformations
lerc/              LERC2 decoder
tile/              XYZ map tile rendering
internal/ccitt/    CCITT fax decoder
source/            HTTP range reader
cmd/geotiffinfo/   CLI
examples/          integration examples
```

## License

Apache License 2.0, see [LICENSE](LICENSE).

Parts of the code are derived from other open source projects: the LERC
decoder from Esri LERC (Apache-2.0, patent grant in [lerc/NOTICE](lerc/NOTICE)),
the CCITT decoder and some colour conversions from libtiff, two projections
from PROJ, chroma upsampling from libjpeg (IJG) and libwebp, and the 24-bit
float conversion from GDAL. [NOTICE](NOTICE) lists them; their license texts
are in [LICENSES](LICENSES), and the derived files name their origin in a
header comment. The design was informed by
[tingold/gocog](https://github.com/tingold/gocog), from which no code was taken.
