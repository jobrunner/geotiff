# Demo data

| File | Origin | License |
|---|---|---|
| `dominantTreeSpeciesGER2022_CC_COG.tif` (not committed, fetched by `fetch-tree-species.sh`) | Blickensdörfer, L.; Oehmichen, K.; Bender, S.; Erasmi, S. (2026): *Dominant Tree Species for Germany (2022/2023)*, v1.0. Johann Heinrich von Thünen-Institut. Zenodo. [doi:10.5281/zenodo.22689196](https://doi.org/10.5281/zenodo.22689196) | CC BY 4.0 |
| `dominant-tree-species-2022.legend.json` | Class codes from the Zenodo record (`tree_species_code.csv`); per-class producer's/user's accuracy from `Dominant_tree_species_Germany_2022_Accuracies.xlsx` of the same record; colours and German names as used by the ortus raster bundle of this dataset | CC BY 4.0 |

Value 255 is nodata (non-forest or outside Germany).

The legend format understood by the point server is

```json
{
  "name": "Layer title",
  "attribution": "HTML attribution shown on the map",
  "classes": { "<pixel value>": { "label": "...", "color": "#rrggbb", "...": "any properties" } }
}
```

A plain object `{ "<pixel value>": { ... } }` (without `classes`) is accepted
too. `color` drives tile rendering; all properties are returned by queries.
