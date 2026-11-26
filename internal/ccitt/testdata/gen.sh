#!/bin/sh
# Regenerates the CCITT test corpus in this directory.
#
# Requirements: curl, tar, python3, go (for the x/image module cache),
# tiffcp (libtiff 4.x) and gdal_translate (GDAL 3.x, built with libtiff).
# Tested with libtiff 4.7 / GDAL 3.13.
#
# Usage: sh internal/ccitt/testdata/gen.sh
set -eu

here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

mkdir -p "$work/dl" "$work/src"
cd "$work/dl"
curl -sSfLO https://download.osgeo.org/libtiff/pics-3.8.0.tar.gz
curl -sSfLO https://download.osgeo.org/libtiff/tiff-4.7.0.tar.gz
tar xzf pics-3.8.0.tar.gz
tar xzf tiff-4.7.0.tar.gz

cp libtiffpic/fax2d.tif libtiffpic/g3test.tif "$work/src/"
cp tiff-4.7.0/test/images/testfax4.tiff \
   tiff-4.7.0/test/images/testfax3_bug_513.tiff \
   tiff-4.7.0/test/images/miniswhite-1c-1b.tiff "$work/src/"

# golang.org/x/image/tiff test data (BSD license).
xdir=$(cd "$here" && go mod download -json golang.org/x/image@v0.33.0 | python3 -I -c 'import json,sys; print(json.load(sys.stdin)["Dir"])')
cp "$xdir/testdata/bw-gopher_ccittGroup3.tiff" "$xdir/testdata/bw-gopher_ccittGroup4.tiff" "$work/src/"
# golang.org/x/image/ccitt raw streams (used directly by TestXImageStreams).
mkdir -p "$here/ximage"
for f in bw-gopher.png bw-gopher.ccitt_group3 bw-gopher.ccitt_group4 \
         bw-gopher-inverted.ccitt_group3 bw-gopher-inverted.ccitt_group4 \
         bw-gopher-truncated0.ccitt_group3 bw-gopher-truncated0.ccitt_group4; do
    cp "$xdir/ccitt/testdata/$f" "$here/ximage/$f"
    chmod u+w "$here/ximage/$f"
done

rm -f "$here"/*.tif "$here"/*.tiff "$here/manifest.json"
python3 -I "$here/gen.py" "$work/src" "$here"
