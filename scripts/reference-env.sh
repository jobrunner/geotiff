#!/usr/bin/env bash
# reference-env.sh runs a command in the pinned reference environment
# (CI-004), for example:
#
#   scripts/reference-env.sh scripts/regen.sh .regen
#
# The environment is the container image from .github/quality/reference-env.txt
# (pinned by digest and platform), completed by scripts/reference-env-setup.sh:
# the Ubuntu packages libtiff-tools and python3-pip in the versions given
# there, pylerc from testdata/requirements.txt (pip --require-hashes) and the
# checksummed upstream archives of the CCITT corpus. The job differential in
# .github/workflows/ci.yml runs the same setup script in its container. This
# setup step is the only one with network access; its result is kept as a
# local image tagged with a hash of these inputs. The command then
# runs with --network none, the repository mounted at /repo as the working
# directory, the caller's user and group IDs, no capabilities and no host
# credentials or environment variables. Paths given to the command are
# therefore relative to the repository root.
#
# REFENV_ENGINE selects docker or podman (default: docker if installed).
# Exit status: that of the command, or 2 if the environment cannot be set up.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
conf=$root/.github/quality/reference-env.txt

if [ $# -eq 0 ]; then
    echo "usage: scripts/reference-env.sh COMMAND [ARG...]" >&2
    exit 2
fi

# value KEY prints the value of KEY in reference-env.txt; the key must occur
# exactly once.
value() {
    awk -v k="$1" '{ sub(/#.*/, "") } $1 == k { v = $2; n++ } END { if (n != 1) exit 1; print v }' "$conf" ||
        { echo "reference-env.sh: $conf needs exactly one \"$1\" line" >&2; exit 2; }
}

image=$(value image)
platform=$(value platform)
case "$image" in
    *@sha256:*) ;;
    *) echo "reference-env.sh: image $image is not pinned by digest" >&2; exit 2 ;;
esac

engine=${REFENV_ENGINE:-}
if [ -z "$engine" ]; then
    if command -v docker >/dev/null 2>&1; then engine=docker; else engine=podman; fi
fi
command -v "$engine" >/dev/null 2>&1 || { echo "reference-env.sh: $engine not found" >&2; exit 2; }

sha256() {
    if command -v sha256sum >/dev/null 2>&1; then sha256sum; else shasum -a 256; fi
}

# The setup inputs: the setup script, the pins, the Python requirements and
# the generator that lists the upstream archives and their checksums.
inputs=(scripts/reference-env-setup.sh .github/quality/reference-env.txt testdata/requirements.txt
    internal/ccitt/testdata/gen.sh)
tag=geotiff-refenv:$(cd "$root" && cat "${inputs[@]}" | sha256 | cut -c1-16)

if ! "$engine" image inspect "$tag" >/dev/null 2>&1; then
    echo "reference-env.sh: preparing $tag from $image" >&2
    cid=$("$engine" create --platform "$platform" -e GEOTIFF_DL_CACHE=/opt/refenv/dl \
        -v "$root:/src:ro" "$image" bash /src/scripts/reference-env-setup.sh)
    trap '"$engine" rm -f "$cid" >/dev/null 2>&1 || true' EXIT
    "$engine" start -a "$cid" >&2 || { echo "reference-env.sh: setup failed" >&2; exit 2; }
    "$engine" commit "$cid" "$tag" >/dev/null
    "$engine" rm "$cid" >/dev/null
    trap - EXIT
fi

userns=()
if [ "$engine" = podman ]; then
    userns=(--userns=keep-id)
fi
exec "$engine" run --rm --platform "$platform" --network none --cap-drop ALL \
    --security-opt no-new-privileges ${userns[@]+"${userns[@]}"} --user "$(id -u):$(id -g)" \
    -e HOME=/tmp -e GEOTIFF_DL_CACHE=/opt/refenv/dl \
    -v "$root:/repo" -w /repo "$tag" "$@"
