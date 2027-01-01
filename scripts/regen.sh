#!/usr/bin/env bash
# regen.sh regenerates every reference corpus into OUTDIR (CI-004). It runs
# inside the reference environment:
#
#   scripts/reference-env.sh scripts/regen.sh .regen
#
# With --offline, no generator downloads anything: the upstream archives of
# the CCITT corpus must already be in GEOTIFF_DL_CACHE, verified by their
# checksums (scripts/reference-env-setup.sh puts them there), otherwise the
# run fails with exit status 2. The job differential uses it, since a job
# container keeps its network access.
#
# OUTDIR must not exist or be empty. Its layout mirrors the repository:
#
#   testdata/gdal/                 testdata/gen.py
#   crs/testdata/reference.csv     crs/testdata/gen.sh
#   lerc/testdata/gen/             lerc/testdata/gen.py
#   lerc/testdata/esri/expected.json
#   internal/ccitt/testdata/       internal/ccitt/testdata/gen.sh
#
# OUTDIR/versions.json records the tool versions found in the environment.
# Exit status: 0 only after a complete run, 2 if a tool is missing or OUTDIR
# is unusable, otherwise that of the failing generator.
set -euo pipefail

offline=()
if [ "${1:-}" = --offline ]; then
    offline=(--offline)
    shift
    [ -n "${GEOTIFF_DL_CACHE:-}" ] || { echo "regen.sh: --offline needs GEOTIFF_DL_CACHE" >&2; exit 2; }
fi
if [ $# -ne 1 ]; then
    echo "usage: scripts/regen.sh [--offline] OUTDIR" >&2
    exit 2
fi
root=$(cd "$(dirname "$0")/.." && pwd)
out=$1

for tool in gdal_translate gdalinfo gdaladdo gdaltransform projinfo proj cs2cs tiffcp tiffset \
    python3 sha256sum tar unzip awk; do
    command -v "$tool" >/dev/null 2>&1 || { echo "regen.sh: $tool not found" >&2; exit 2; }
done
python3 -I -c 'import lerc, numpy' 2>/dev/null || { echo "regen.sh: pylerc or numpy not installed" >&2; exit 2; }
if [ -e "$out" ] && [ -n "$(ls -A "$out")" ]; then
    echo "regen.sh: $out is not empty" >&2
    exit 2
fi
mkdir -p "$out"
out=$(cd "$out" && pwd)

export LC_ALL=C TZ=UTC
python3 -I "$root/testdata/gen.py" --out "$out/testdata/gdal"
bash "$root/crs/testdata/gen.sh" --out "$out/crs/testdata"
# The libLerc encoder copies a few uninitialised heap bytes into lossless
# float blobs (Lerc2 v6); they do not affect decoding. The image preloads
# tcmalloc, whose reused memory makes these bytes differ from run to run.
# glibc malloc with MALLOC_PERTURB_ and without the thread cache fills every
# allocation with a fixed pattern instead, so the blobs are reproducible.
# The pattern ends up in the blobs: the value is part of the pin and changes
# only together with regenerated fixtures. versions.json records it.
malloc_perturb=165
LD_PRELOAD='' MALLOC_PERTURB_=$malloc_perturb GLIBC_TUNABLES=glibc.malloc.tcache_count=0 \
    python3 -I "$root/lerc/testdata/gen.py" --out "$out/lerc/testdata"
bash "$root/internal/ccitt/testdata/gen.sh" --out "$out/internal/ccitt/testdata" ${offline[@]+"${offline[@]}"}

gdal=$(gdalinfo --version | awk '{ sub(/,$/, "", $2); print $2 }')
proj=$(proj </dev/null 2>&1 | awk 'NR == 1 { sub(/,$/, "", $2); print $2 }')
libtiff=$({ tiffcp -h 2>&1 || true; } | awk 'NR == 1 { print $3 }')
python3 -I - "$out/versions.json" "$gdal" "$proj" "$libtiff" "$malloc_perturb" <<'EOF'
import importlib.metadata
import json
import platform
import sys

path, gdal, proj, libtiff, malloc_perturb = sys.argv[1:]
versions = {"gdal": gdal, "proj": proj, "python": platform.python_version(),
            "pylerc": importlib.metadata.version("pylerc"), "libtiff": libtiff,
            "malloc_perturb": malloc_perturb}
for k, v in versions.items():
    if not v:
        sys.exit(f"regen.sh: version of {k} not found")
with open(path, "w") as f:
    json.dump(versions, f, indent=1, sort_keys=True)
    f.write("\n")
EOF
echo "regen.sh: all corpora written to $out" >&2
