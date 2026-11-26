#!/bin/sh
# Fetch the Thünen "Dominant Tree Species for Germany (2022/2023)" map, v1.0
# (Blickensdörfer et al. 2026, doi:10.5281/zenodo.22689196, CC BY 4.0) into
# this directory and verify it against the checksum published on Zenodo.
#
#   sh fetch-tree-species.sh                 # download from Zenodo (~410 MB)
#   TREE_SPECIES_LOCAL=/path/to/dominantTreeSpeciesGER2022_CC_COG.tif \
#       sh fetch-tree-species.sh             # link an existing local copy
#
# The file is a BigTIFF Cloud Optimized GeoTIFF in EPSG:3035 (10 m, LZW,
# overviews); it is used as is. Zenodo serves it with HTTP range support, so
# the demo server can also read it remotely without downloading:
#   -layer trees=https://zenodo.org/api/records/22689196/files/dominantTreeSpeciesGER2022_CC_COG.tif/content,...
set -eu
cd "$(dirname "$0")"

FILE=dominantTreeSpeciesGER2022_CC_COG.tif
URL=https://zenodo.org/api/records/22689196/files/$FILE/content
MD5=f61043c8386be4c829998ac01300a561

md5of() {
	if command -v md5sum >/dev/null 2>&1; then md5sum "$1" | cut -d' ' -f1; else md5 -q "$1"; fi
}

if [ -n "${TREE_SPECIES_LOCAL:-}" ]; then
	[ -f "$TREE_SPECIES_LOCAL" ] || { echo "error: $TREE_SPECIES_LOCAL not found" >&2; exit 1; }
	ln -sf "$TREE_SPECIES_LOCAL" "$FILE"
	if [ "$(md5of "$FILE")" != "$MD5" ]; then
		echo "warning: $TREE_SPECIES_LOCAL differs from the Zenodo release (md5); using it anyway" >&2
	fi
	echo "linked $FILE -> $TREE_SPECIES_LOCAL"
	exit 0
fi

if [ -f "$FILE" ] && [ "$(md5of "$FILE")" = "$MD5" ]; then
	echo "$FILE is up to date"
	exit 0
fi
rm -f "$FILE" "$FILE.part"
curl -fL --retry 3 -C - -o "$FILE.part" "$URL"
if [ "$(md5of "$FILE.part")" != "$MD5" ]; then
	echo "error: checksum mismatch for $FILE" >&2
	exit 1
fi
mv "$FILE.part" "$FILE"
echo "downloaded $FILE"
