#!/usr/bin/env bash
# reference-versions.sh writes the versions of the reference tools found in
# the current environment to FILE as JSON (CI-004):
#
#   bash scripts/reference-versions.sh FILE [KEY=VALUE...]
#
# The keys are gdal, proj, python, pylerc and libtiff, plus every KEY=VALUE
# argument. scripts/regen.sh writes its versions.json with it, and the
# scheduled workflow differential.yml the versions of its run; qa
# differential compares them with .github/quality/reference-env.txt.
# Exit status: 0 after writing FILE, 2 if a tool or its version is missing.
set -euo pipefail

if [ $# -lt 1 ]; then
    echo "usage: scripts/reference-versions.sh FILE [KEY=VALUE...]" >&2
    exit 2
fi
for tool in gdalinfo proj tiffcp python3 awk; do
    command -v "$tool" >/dev/null 2>&1 || { echo "reference-versions.sh: $tool not found" >&2; exit 2; }
done

gdal=$(gdalinfo --version | awk '{ sub(/,$/, "", $2); print $2 }')
proj=$(proj </dev/null 2>&1 | awk 'NR == 1 { sub(/,$/, "", $2); print $2 }')
libtiff=$({ tiffcp -h 2>&1 || true; } | awk 'NR == 1 { print $3 }')
python3 -I - "$@" "gdal=$gdal" "proj=$proj" "libtiff=$libtiff" <<'PY' || exit 2
import importlib.metadata
import json
import platform
import sys

path, pairs = sys.argv[1], sys.argv[2:]
versions = {"python": platform.python_version()}
try:
    versions["pylerc"] = importlib.metadata.version("pylerc")
except importlib.metadata.PackageNotFoundError:
    versions["pylerc"] = ""
for p in pairs:
    k, sep, v = p.partition("=")
    if not sep or not k:
        sys.exit(f"reference-versions.sh: {p!r} is not KEY=VALUE")
    versions[k] = v
for k, v in versions.items():
    if not v:
        sys.exit(f"reference-versions.sh: version of {k} not found")
with open(path, "w") as f:
    json.dump(versions, f, indent=1, sort_keys=True)
    f.write("\n")
PY
