#!/usr/bin/env bash
# Self-test of testdata/fetch.sh, the download of the external corpus:
#
#   bash scripts/fetch_test.sh
#
# Every case works in a temporary directory with files that are already
# present, so the script downloads nothing. A complete corpus whose files
# match their checksums passes. A file with a wrong checksum, a file that
# the checksum list does not name, a listed entry that is not a regular
# file, a malformed or unsafe checksum list, a missing list, a listed file
# without a source, a clone of an earlier version of the script and a
# --print-sums run into a directory that is not empty fail.
set -uo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$here/.." && pwd)
script="$root/testdata/fetch.sh"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

total=0
failed=0

fail() {
	failed=$((failed + 1))
	echo "FAIL: $*"
}

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then sha256sum | cut -d' ' -f1; else shasum -a 256 | cut -d' ' -f1; fi
}

# corpus <dir> writes a small corpus into dir and its checksum list into
# dir.sha256.
corpus() {
	local dir=$1 f
	rm -rf "$dir" "$dir.sha256"
	mkdir -p "$dir/gdal/autotest/gcore/data" "$dir/libtiffpic/depth" "$dir/osgeo"
	printf 'gdal byte\n' >"$dir/gdal/autotest/gcore/data/byte.tif"
	printf 'libtiff depth\n' >"$dir/libtiffpic/depth/flower.tif"
	printf 'osgeo sample\n' >"$dir/osgeo/usgs_m30dem.tif"
	# Files that are not TIFF files are neither listed nor checked.
	printf 'readme\n' >"$dir/libtiffpic/README"
	for f in gdal/autotest/gcore/data/byte.tif libtiffpic/depth/flower.tif osgeo/usgs_m30dem.tif; do
		printf '%s  %s\n' "$(sha256 <"$dir/$f")" "$f" >>"$dir.sha256"
	done
}

# expect <name> <want status> <output pattern> <args...>: the script exits
# with the wanted status, and its output matches the extended regular
# expression.
expect() {
	local name=$1 want=$2 pattern=$3 out status
	shift 3
	total=$((total + 1))
	out=$(sh "$script" "$@" 2>&1)
	status=$?
	if [ "$status" -ne "$want" ]; then
		fail "$name: exit status $status, want $want: $out"
		return
	fi
	if ! grep -Eq -- "$pattern" <<<"$out"; then
		fail "$name: output does not match $pattern: $out"
	fi
}

d="$tmp/c"

corpus "$d"
expect "complete corpus" 0 "3 files match" --dir "$d" --sums "$d.sha256"

corpus "$d"
printf 'changed\n' >"$d/libtiffpic/depth/flower.tif"
expect "wrong checksum" 1 "libtiffpic/depth/flower.tif: checksum" --dir "$d" --sums "$d.sha256"

corpus "$d"
printf 'extra\n' >"$d/gdal/autotest/gcore/data/extra.TIFF"
expect "unlisted file" 1 "gdal/autotest/gcore/data/extra.TIFF: not listed" --dir "$d" --sums "$d.sha256"

corpus "$d"
rm "$d/osgeo/usgs_m30dem.tif"
ln -s "$d/libtiffpic/README" "$d/osgeo/usgs_m30dem.tif"
expect "symbolic link" 1 "osgeo/usgs_m30dem.tif: not a regular file" --dir "$d" --sums "$d.sha256"

corpus "$d"
printf 'not a checksum line\n' >>"$d.sha256"
expect "malformed list" 2 "line 4" --dir "$d" --sums "$d.sha256"

corpus "$d"
printf '%064d  gdal/../../escape.tif\n' 0 >>"$d.sha256"
expect "path outside the corpus" 2 "line 4" --dir "$d" --sums "$d.sha256"

corpus "$d"
printf '%064d  other/x.tif\n' 0 >>"$d.sha256"
expect "unknown source directory" 2 "line 4" --dir "$d" --sums "$d.sha256"

corpus "$d"
first=$(head -n 1 "$d.sha256")
printf '%s\n' "$first" >>"$d.sha256"
expect "repeated path" 2 "line 4" --dir "$d" --sums "$d.sha256"

corpus "$d"
expect "missing list" 2 "missing.sha256" --dir "$d" --sums "$tmp/missing.sha256"

corpus "$d"
printf '%064d  osgeo/unknown_sample.tif\n' 0 >>"$d.sha256"
expect "listed file without a source" 2 "osgeo/unknown_sample.tif" --dir "$d" --sums "$d.sha256"

corpus "$d"
mkdir -p "$d/gdal/.git"
expect "clone of an earlier fetch.sh" 2 "remove" --dir "$d" --sums "$d.sha256"

corpus "$d"
expect "print-sums into a directory that is not empty" 2 "not empty" --dir "$d" --print-sums

expect "unknown option" 2 "usage" --frobnicate

if [ "$failed" -ne 0 ]; then
	echo "not ok $((total - failed))/$total"
	exit 1
fi
echo "ok $total/$total"
