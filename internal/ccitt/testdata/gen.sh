#!/usr/bin/env bash
# Regenerates the CCITT test corpus.
#
# Requirements: bash, sha256sum, tar, unzip, python3, tiffcp (libtiff
# 4.x) and gdal_translate (GDAL 3.x, built with libtiff). The reference corpus
# is produced in the pinned reference environment by scripts/regen.sh.
#
# Usage: bash internal/ccitt/testdata/gen.sh [--out DIR] [--fetch-only | --offline]
#
# DIR defaults to this directory; another DIR must be empty or hold a
# manifest.json from an earlier run. The upstream archives are verified against
# the SHA-256 checksums below. If GEOTIFF_DL_CACHE names a directory, the
# archives are taken from there and downloaded into it only when missing;
# --fetch-only fills that directory and generates nothing. With --offline, a
# missing archive is an error (exit status 2) instead of a download.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
out=$here
fetch_only=false
offline=false
while [ $# -gt 0 ]; do
    case "$1" in
        --out) out=$2; shift 2 ;;
        --fetch-only) fetch_only=true; shift ;;
        --offline) offline=true; shift ;;
        *) echo "usage: gen.sh [--out DIR] [--fetch-only | --offline]" >&2; exit 2 ;;
    esac
done

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
dl=${GEOTIFF_DL_CACHE:-$work/dl}
mkdir -p "$dl"

# fetch NAME URL SHA256 makes $dl/NAME available and verifies its checksum.
fetch() {
    if [ ! -f "$dl/$1" ]; then
        if $offline; then
            echo "gen.sh: $1 is not in $dl and --offline forbids the download" >&2
            exit 2
        fi
        python3 -I -c 'import sys, urllib.request; urllib.request.urlretrieve(sys.argv[1], sys.argv[2])' \
            "$2" "$dl/$1.part"
        mv "$dl/$1.part" "$dl/$1"
    fi
    echo "$3  $dl/$1" | sha256sum -c --quiet -
}

fetch pics-3.8.0.tar.gz https://download.osgeo.org/libtiff/pics-3.8.0.tar.gz \
    e0e34732b61e1ce49eff2c7a079994c856d2a5f772f5228c84678272bc6829a9
fetch tiff-4.7.0.tar.gz https://download.osgeo.org/libtiff/tiff-4.7.0.tar.gz \
    67160e3457365ab96c5b3286a0903aa6e78bdc44c4bc737d2e486bcecb6ba976
# golang.org/x/image v0.33.0 as served by the Go module proxy; the checksum
# is that of the zip file verified by the Go checksum database.
fetch x-image-v0.33.0.zip https://proxy.golang.org/golang.org/x/image/@v/v0.33.0.zip \
    8ab626eaa6a56953e1e618f818589b75ce8372c9828470066b9e90c6fe050961
if $fetch_only; then
    exit 0
fi

mkdir -p "$work/x" "$work/src" "$out"
# Replace only an earlier output of this script or fill an empty directory.
if [ -n "$(ls -A "$out")" ] && [ ! -f "$out/manifest.json" ]; then
    echo "gen.sh: $out is not empty and has no manifest.json; not replacing files in it" >&2
    exit 2
fi
tar -xzf "$dl/pics-3.8.0.tar.gz" -C "$work/x"
tar -xzf "$dl/tiff-4.7.0.tar.gz" -C "$work/x"
unzip -q "$dl/x-image-v0.33.0.zip" -d "$work/x"

cp "$work/x/libtiffpic/fax2d.tif" "$work/x/libtiffpic/g3test.tif" "$work/src/"
cp "$work/x/tiff-4.7.0/test/images/testfax4.tiff" \
   "$work/x/tiff-4.7.0/test/images/testfax3_bug_513.tiff" \
   "$work/x/tiff-4.7.0/test/images/miniswhite-1c-1b.tiff" "$work/src/"

# golang.org/x/image/tiff test data (BSD license).
xdir="$work/x/golang.org/x/image@v0.33.0"
cp "$xdir/testdata/bw-gopher_ccittGroup3.tiff" "$xdir/testdata/bw-gopher_ccittGroup4.tiff" "$work/src/"
# golang.org/x/image/ccitt raw streams (used directly by TestXImageStreams).
mkdir -p "$out/ximage"
for f in bw-gopher.png bw-gopher.ccitt_group3 bw-gopher.ccitt_group4 \
         bw-gopher-inverted.ccitt_group3 bw-gopher-inverted.ccitt_group4 \
         bw-gopher-truncated0.ccitt_group3 bw-gopher-truncated0.ccitt_group4; do
    cp "$xdir/ccitt/testdata/$f" "$out/ximage/$f"
    chmod 644 "$out/ximage/$f"
done

rm -f "$out"/*.tif "$out"/*.tiff "$out/manifest.json"
python3 -I "$here/gen.py" "$work/src" --out "$out"
