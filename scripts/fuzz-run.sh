#!/usr/bin/env bash
# One fuzz job of CI (.github/workflows/ci.yml and fuzz.yml): fuzzes one
# target of the module in the current directory and records the run.
#
#   scripts/fuzz-run.sh <package> <target> <fuzztime> <outdir>
#
# <package> is the directory of the package relative to the module root,
# "." for the root package, and <target> a fuzz target in it, as
# scripts/fuzz-targets.sh lists them. <fuzztime> is a duration of hours,
# minutes and seconds such as 30s or 1h30m. The script writes to <outdir>:
#
#   fuzz.log     the output of go test -fuzz
#   fuzz.exit    the exit status of go test, written once go test returned;
#                its absence means the run did not finish
#   reproducers/ the failing inputs that go test wrote during this run, at
#                <package>/testdata/fuzz/<target>/<hash>, the path at which
#                a fix commits them as a regression test; committed
#                inputs are not copied
#
# qa fuzz evaluates fuzz.log and fuzz.exit. The script exits with the
# status of go test, or with status 2 for invalid arguments, before go
# test runs.
set -uo pipefail

if [ "$#" -ne 4 ]; then
	echo "usage: $0 <package> <target> <fuzztime> <outdir>" >&2
	exit 2
fi
pkg=$1 target=$2 fuzztime=$3 out=$4

if ! [[ "$target" =~ ^Fuzz[A-Za-z0-9_]*$ ]]; then
	echo "$0: not the name of a fuzz target: $target" >&2
	exit 2
fi
if [ "$pkg" != . ] && { ! [[ "$pkg" =~ ^[A-Za-z0-9_~+-][A-Za-z0-9._~+/-]*$ ]] || [[ "/$pkg/" == */../* || "/$pkg/" == */./* || "$pkg" == */ ]]; }; then
	echo "$0: not a package directory relative to the module root: $pkg" >&2
	exit 2
fi
if ! [[ "$fuzztime" =~ ^([0-9]{1,5}h)?([0-9]{1,5}m)?([0-9]{1,5}s)?$ ]] || [ -z "$fuzztime" ]; then
	echo "$0: invalid duration: $fuzztime" >&2
	exit 2
fi

mkdir -p "$out" || exit 2
rm -rf "$out/fuzz.log" "$out/fuzz.exit" "$out/reproducers"

dir=$pkg
arg=./$pkg
if [ "$pkg" = . ]; then
	arg=.
fi
corpus="$dir/testdata/fuzz/$target"

echo "go test -run='^\$' -fuzz='^$target\$' -fuzztime=$fuzztime $arg"
go test -run='^$' -fuzz="^$target\$" -fuzztime="$fuzztime" "$arg" </dev/null 2>&1 | tee "$out/fuzz.log"
status=${PIPESTATUS[0]}
echo "$status" >"$out/fuzz.exit"

# New failing inputs: the files in the corpus directory that git does not
# track. The cache of generated inputs lives in GOCACHE, not here.
# A failure to list them fails the job even if go test passed.
if [ -d "$corpus" ]; then
	if ! git ls-files -z --others -- "$corpus" >"$out/new-inputs.z"; then
		echo "$0: cannot list the new inputs in $corpus" >&2
		[ "$status" -ne 0 ] || status=2
	fi
	while IFS= read -r -d '' f; do
		mkdir -p "$out/reproducers/$(dirname "$f")"
		cp "$f" "$out/reproducers/$f"
		echo "reproducer: $f"
	done <"$out/new-inputs.z"
	rm -f "$out/new-inputs.z"
fi
exit "$status"
