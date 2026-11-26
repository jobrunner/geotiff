# crs test data

`reference.csv` holds, for every EPSG code supported by package crs, 20
lon/lat points spread over the CRS's area of use together with PROJ's forward
(`x,y`) and inverse (`ilon,ilat`) results. It is produced by `gen.sh` with
PROJ 9 (`projinfo`, `proj`, `cs2cs`) taking each CRS definition from the EPSG
database; datum shifts are forced to the same 7-parameter Helmert
transformations the package uses, so the comparison checks the projection
mathematics rather than the choice of datum transformation.
