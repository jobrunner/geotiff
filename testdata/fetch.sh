#!/bin/sh
# Download third-party TIFF/GeoTIFF test corpora into testdata/external.
# They are not committed; TestExternalCorpus uses them when present and
# compares every file against GDAL (gdalinfo -checksum) at test time.
#
#   sh testdata/fetch.sh
#
# Sources:
#   - GDAL autotest data (MIT/X):  https://github.com/OSGeo/gdal/tree/master/autotest
#   - libtiff test images:         https://download.osgeo.org/libtiff/pics-3.8.0.tar.gz
#   - OSGeo GeoTIFF samples:       https://download.osgeo.org/geotiff/samples/
set -eu
cd "$(dirname "$0")"
mkdir -p external
cd external

if [ ! -d gdal ]; then
	git clone --quiet --depth 1 --filter=blob:none --no-checkout https://github.com/OSGeo/gdal.git gdal
	git -C gdal sparse-checkout set --no-cone \
		'/autotest/gcore/data/*.tif' '/autotest/gcore/data/*.tiff' \
		'/autotest/gcore/data/gtiff/*.tif' '/autotest/gdrivers/data/gtiff/*.tif' \
		'/autotest/gdrivers/data/gtiff/*.tiff'
	git -C gdal checkout --quiet
fi

if [ ! -d libtiffpic ]; then
	curl -fsSL https://download.osgeo.org/libtiff/pics-3.8.0.tar.gz | tar xz
fi

mkdir -p osgeo
for f in usgs/c41078a1.tif usgs/m30dem.tif usgs/o41078a1.tif usgs/o41078a5.tif \
	spot/chicago/SP27GTIF.TIF spot/chicago/UTM2GTIF.TIF \
	GeogToWGS84GeoKey/GeogToWGS84GeoKey5.tif \
	intergraph/utm.tif pci/acea.tif pci/cea.tif pci/ortho.tif \
	made_up/bogota.tif made_up/ilatlon_float.tif made_up/ntf_nord.tif made_up/tjpeg.tif; do
	out="osgeo/$(echo "$f" | tr '/' '_')"
	[ -f "$out" ] || curl -fsSL -o "$out" "https://download.osgeo.org/geotiff/samples/$f" || rm -f "$out"
done
echo "external corpora in $(pwd)"
