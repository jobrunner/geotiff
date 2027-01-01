#!/usr/bin/env bash
# reference-env-setup.sh completes the reference environment (CI-004) inside
# the pinned container image, as root and with network access:
#
#   - the Ubuntu packages libtiff-tools and python3-pip in the versions of
#     .github/quality/reference-env.txt,
#   - pylerc from testdata/requirements.txt (pip --require-hashes --no-deps),
#   - the checksummed upstream archives of the CCITT corpus, downloaded into
#     GEOTIFF_DL_CACHE (default /opt/refenv/dl), where scripts/regen.sh
#     finds them when it runs with the same GEOTIFF_DL_CACHE.
#
# scripts/reference-env.sh runs it once to prepare its local image, and the
# job differential in .github/workflows/ci.yml runs it in the job container,
# so both environments are set up by the same commands. It reads the
# repository it lies in, which may be mounted read-only.
#
# Exit status: 0 after a complete setup, otherwise non-zero.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
conf=$root/.github/quality/reference-env.txt

# value KEY prints the value of KEY in reference-env.txt; the key must occur
# exactly once.
value() {
    awk -v k="$1" '{ sub(/#.*/, "") } $1 == k { v = $2; n++ } END { if (n != 1) exit 1; print v }' "$conf" ||
        { echo "reference-env-setup.sh: $conf needs exactly one \"$1\" line" >&2; exit 2; }
}

libtiff_tools=$(value libtiff-tools)
python3_pip=$(value python3-pip)
dl=${GEOTIFF_DL_CACHE:-/opt/refenv/dl}

export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq --no-install-recommends "libtiff-tools=$libtiff_tools" "python3-pip=$python3_pip" >/dev/null
rm -rf /var/lib/apt/lists/*
python3 -m pip install -q --break-system-packages --no-cache-dir --root-user-action=ignore \
    --require-hashes --no-deps -r "$root/testdata/requirements.txt"
GEOTIFF_DL_CACHE=$dl bash "$root/internal/ccitt/testdata/gen.sh" --fetch-only
chmod -R a+rX "$dl"
