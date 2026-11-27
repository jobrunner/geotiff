# Migrating from tingold/gocog

This guide maps the API of [github.com/tingold/gocog](https://github.com/tingold/gocog)
to geotiff.

| gocog | geotiff |
|---|---|
| `gocog.Open(path, nil)`, `gocog.Read(f)` | `geotiff.OpenFile(path)`, `geotiff.Open(ctx, r, size)`, `geotiff.OpenURL(ctx, url)` |
| `cog.Width()`, `cog.Height()`, `cog.BandCount()`, `cog.DataType()` | `ds.Width()`, `ds.Height()`, `ds.BandCount()`, `ds.DataType()` |
| `cog.Bounds()` (`orb.Bound`) | `ds.Bounds()` (`geotiff.Bounds`) |
| `cog.ReadWindow(gocog.Rectangle{...})` | `ds.ReadWindow(ctx, geotiff.Window{...})` |
| `RasterData.At(band, x, y)`, raw `uint64` bits | `Raster.At(x, y, band)` as `float64`; raw little-endian bytes in `Raster.Data` |
| a 1×1 `ReadWindow` per point query | `ds.Sample(ctx, x, y)`, `ds.SampleLonLat(ctx, lon, lat)` |
| `cog.ReadTile(...)` (XYZ map tiles) | `(&tile.Renderer{DS: ds, Colors: ...}).Render(ctx, z, x, y)` |

## Behavioural differences

- **Concurrency.** A gocog `COG` reads through one `io.ReadSeeker` and needs
  external locking. A geotiff `Dataset` reads through `io.ReaderAt` and can be
  shared by any number of goroutines without external locking.
- **Caching.** gocog decodes the covering block on every read. geotiff keeps
  decoded blocks in a shared `Cache`, so window caches built around gocog are
  no longer needed.
- **Values.** gocog returns raw bit patterns that callers convert by data type,
  and inverts WhiteIsZero data. geotiff returns `float64` values exactly as
  stored, as GDAL does.
- **Nodata.** Point queries return a `Status` (`Outside`, `NoData`, `Valid`)
  that applies the nodata value, internal masks and alpha bands.
- **Formats.** All compressions, BigTIFF, big-endian files and odd bit depths
  are supported and verified against GDAL, so files no longer need to be
  converted to classic TIFF or LZW before use.
- **Geometry types.** geotiff does not depend on `github.com/paulmach/orb`; it
  uses its own `Point`, `Bounds` and `Polygon` types.
- **Map tiles.** Package `tile` renders Web Mercator tiles from rasters in any
  supported CRS and colours them through a `tile.Colorizer`.
