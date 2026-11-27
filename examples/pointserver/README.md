# pointserver

An example REST service built on geotiff. It answers "what is at this
coordinate?" for a set of raster layers, renders them as XYZ map tiles and
shows them on a Leaflet map.

Layers are local files or remote (Cloud Optimized) GeoTIFFs read with HTTP
range requests. All layers share one decoded block cache.

## Demo: dominant tree species in Germany

```sh
make data   # downloads the map from Zenodo (about 410 MB) and verifies its checksum
make demo   # serves it on http://localhost:8080/
```

`make data TREE_SPECIES_LOCAL=/path/to/dominantTreeSpeciesGER2022_CC_COG.tif`
links an existing copy instead of downloading it.

The demo layer is the Thünen *Dominant Tree Species for Germany (2022/2023)*
map: a 66000 × 87000 pixel BigTIFF COG at 10 m in EPSG:3035, served without
conversion. The map page opens on Germany over an OpenStreetMap background,
shows the legend and an opacity control, and queries the clicked location.
See [data/README.md](data/README.md) for sources and licenses.

## Running

```sh
go run . -addr :8080 -cache 512 \
    -layer trees=data/dominantTreeSpeciesGER2022_CC_COG.tif,data/dominant-tree-species-2022.legend.json \
    -layer dem=https://example.com/dem.cog.tif
```

| Flag | Meaning |
|---|---|
| `-addr` | listen address (default `:8080`) |
| `-cache` | decoded block cache in MiB, shared by all layers (default 512) |
| `-layer name=source[,legend.json]` | a layer; `source` is a path or an `http(s)` URL; repeatable |

Without a legend, tiles are coloured from the TIFF palette, from RGB(A)
bands, or with a colour ramp over the value range.

## API

| Request | Result |
|---|---|
| `GET /v1/layers` | layer metadata: size, data type, EPSG code, WGS 84 bounding box, nodata, legend, tile URL template |
| `GET /v1/query?lon=..&lat=..[&layers=a,b]` | the value of every (or the listed) layer at a WGS 84 location |
| `POST /v1/query` with `{"points": [[lon, lat], ...], "layers": [...]}` | the same for up to 10000 points |
| `POST /v1/zonal` with `{"layer": "a", "polygon": [[[lon, lat], ...]], "histogram": true}` | statistics of the pixels inside a GeoJSON style polygon |
| `GET /v1/tiles/{layer}/{z}/{x}/{y}.png` | an XYZ map tile in Web Mercator |
| `GET /` | the Leaflet map |
| `GET /healthz` | liveness probe |

Each query result has a `status`:

| Status | Meaning |
|---|---|
| `valid` | the pixel holds data; `values` (and `scaled`, `properties`) are set |
| `nodata` | inside the raster, but the pixel has no data |
| `outside` | the location is not covered by the layer |
| `unmapped` | the pixel value has no entry in the layer's legend |
| `error` | the layer could not be read |

```sh
curl 'localhost:8080/v1/query?lon=8.205&lat=48.032'
```

## Legend files

```json
{
  "name": "Layer title",
  "attribution": "HTML attribution shown on the map",
  "classes": {
    "3": { "label": "Beech", "color": "#07BE00", "taxon": "Fagus sylvatica" }
  }
}
```

Each class maps a pixel value to properties, which queries return unchanged.
`label` and `color` are used by the map. A plain object of classes without
`name`, `attribution` and `classes` is accepted as well.

## Limitations

This is an example, not a hardened service: it has no authentication, rate
limiting or rendered tile cache. The OpenStreetMap tiles are loaded from
tile.openstreetmap.org, whose usage policy does not permit heavy production
use.
