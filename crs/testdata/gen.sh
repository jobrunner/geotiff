#!/usr/bin/env bash
# gen.sh regenerates reference.csv, the PROJ reference data used by the crs
# package tests. It is only needed when the list of supported EPSG codes
# changes; the tests themselves never call PROJ.
#
# Usage: bash crs/testdata/gen.sh [--out DIR]
#
# DIR defaults to this directory. Requirements: bash and the PROJ command
# line tools (projinfo, proj, cs2cs) on PATH. The reference data is produced
# in the pinned reference environment by scripts/regen.sh.
#
# For every EPSG code, 20 points (a 5x4 grid of cell centres) are placed in
# the CRS area of use reported by PROJ (latitudes clamped to +-85 deg for
# non-polar CRSs) and projected from WGS 84 with cs2cs.
#
# Datum handling: the target CRS is given to cs2cs as the PROJ string
# produced by "projinfo -o PROJ" for the EPSG code, so the projection
# parameters come from the EPSG database and not from the Go table. For
# CRSs whose datum PROJ would normally shift with a grid (OSGB36 OSTN15,
# Amersfoort RDNAPTRANS) PROJ's string carries no +towgs84; we append the
# same 7-parameter Helmert (position vector convention, as +towgs84 always
# is) that the Go package uses, which forces PROJ onto the Helmert path:
#   27700 OSGB36:     EPSG:1314 (OSGB36 to WGS 84 (6))
#   28992 Amersfoort: EPSG:4833 (Amersfoort to WGS 84 (4)), converted from
#                     coordinate frame to position vector (rotations negated)
# DHDN (EPSG:1777) and CH1903+ (EPSG:1676) Helmert parameters are already
# embedded by PROJ in the +towgs84 of their CRS strings. For 4269 (NAD83)
# PROJ's "+datum=NAD83" selects a database transformation of a few
# decimetres; the Go package treats NAD83 as WGS 84 (EPSG:1188, as PROJ
# does for every NAD83 projected CRS), so the reference uses towgs84=0.
#
# Output columns: epsg,lon,lat,x,y,ilon,ilat
#   lon/lat   WGS 84 input in degrees
#   x/y       PROJ forward result in native CRS units (easting/lon first)
#   ilon/ilat PROJ inverse of x/y back to WGS 84. With a Helmert datum shift
#             this differs from lon/lat by up to ~1 cm because the 2D
#             pipeline drops the ellipsoidal height in both directions.
set -euo pipefail
export LC_ALL=C
out_dir=$(cd "$(dirname "$0")" && pwd)
while [ $# -gt 0 ]; do
  case "$1" in
    --out) out_dir=$2; shift 2 ;;
    *) echo "usage: gen.sh [--out DIR]" >&2; exit 2 ;;
  esac
done
mkdir -p "$out_dir"

codes=(4326 4258 4269 4283 3857 900913 4087 3395 3035 3034 3413 3031 3976 3995
       2154 27700 28992 5070 2056 31466 31467 31468 31469 5676 5677 5678 5679
       4647 5649 5650 5651 5652 5653)
for z in $(seq 1 60); do codes+=($((32600 + z)) $((32700 + z))); done
for z in $(seq 28 38); do codes+=($((25800 + z))); done
for z in $(seq 1 23); do codes+=($((26900 + z))); done

override() {
  case "$1" in
    27700) echo "+towgs84=446.448,-125.157,542.06,0.15,0.247,0.842,-20.489" ;;
    28992) echo "+towgs84=565.4171,50.3319,465.5524,-0.398957388243134,0.343987817378283,-1.87740163998045,4.0725" ;;
    *) echo "" ;;
  esac
}

# replace prints a PROJ string to use instead of the EPSG database one.
replace() {
  case "$1" in
    4269) echo "+proj=longlat +ellps=GRS80 +towgs84=0,0,0,0,0,0,0 +no_defs" ;;
    *) echo "" ;;
  esac
}

out=$out_dir/reference.csv
echo "epsg,lon,lat,x,y,ilon,ilat" > "$out"
for code in "${codes[@]}"; do
  def="EPSG:$code"
  # 900913 is not in the EPSG database; it is an alias of 3857.
  [ "$code" = 900913 ] && def="EPSG:3857"
  pj=$(projinfo "$def" -o PROJ -q | sed -e 's/+type=crs//')
  pj="$pj $(override "$code")"
  r=$(replace "$code"); [ -n "$r" ] && pj="$r"
  bbox=$(projinfo "$def" -o WKT2_2019 -q | grep -o 'BBOX\[[^]]*\]' | tail -1 | tr -d 'BOX[]')
  points=$(echo "$bbox" | awk -F, '{
      s=$1; w=$2; n=$3; e=$4
      if (e < w) e += 360
      polar = (s <= -89.9 || n >= 89.9) && (n - s) < 90
      if (!polar) { if (s < -85) s = -85; if (n > 85) n = 85 }
      for (j = 0; j < 4; j++) for (i = 0; i < 5; i++) {
        lon = w + (e - w) * (i + 0.5) / 5
        lat = s + (n - s) * (j + 0.5) / 4
        if (lon > 180) lon -= 360
        printf "%.6f %.6f\n", lon, lat
      }
    }')
  # $pj is split into the separate PROJ arguments on purpose.
  # shellcheck disable=SC2086
  if [[ "$pj" == *"+proj=longlat"* || "$pj" =~ \+towgs84=[^\ ]*[1-9] ]]; then
    fwd=$(echo "$points" | cs2cs -f "%.10f" +proj=longlat +datum=WGS84 +no_defs +to $pj | awk '{ print $1, $2 }')
    inv=$(echo "$fwd" | cs2cs -I -f "%.11f" +proj=longlat +datum=WGS84 +no_defs +to $pj | awk '{ print $1, $2 }')
  else
    # No datum shift: use the plain projection so that cs2cs cannot pick a
    # database transformation (it does so for NAD83 even with towgs84=0).
    pj=${pj//+towgs84=0,0,0,0,0,0,0/}
    fwd=$(echo "$points" | proj -f "%.10f" $pj | awk '{ print $1, $2 }')
    inv=$(echo "$fwd" | proj -I -f "%.11f" $pj | awk '{ print $1, $2 }')
  fi
  paste -d' ' <(echo "$points") <(echo "$fwd") <(echo "$inv") |
    awk -v c="$code" '{ printf "%s,%s,%s,%s,%s,%s,%s\n", c, $1, $2, $3, $4, $5, $6 }' >> "$out"
done
echo "wrote $(($(wc -l < "$out") - 1)) points to $out"
