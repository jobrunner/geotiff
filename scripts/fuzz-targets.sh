#!/usr/bin/env bash
# Lists the fuzz targets of the Go module in the current directory, one
# JSON object per line:
#
#   scripts/fuzz-targets.sh
#   {"package":".","target":"FuzzOpen"}
#   {"package":"codec","target":"FuzzLZW"}
#
# "package" is the directory of the package relative to the module root,
# "." for the root package. The script asks go test -list for the fuzz
# targets of every package of go list ./..., except those under tools/, so
# that a new target runs in make fuzz and in the CI fuzz jobs without a
# change to the Makefile or a workflow.
#
# Exit status 0 means at least one target was found. A module without fuzz
# targets exits with status 1, an error of go list or go test (for example
# a test file that does not build) with status 2; neither prints a target,
# so that a failed discovery never reads as an empty matrix.
set -euo pipefail

if [ "$#" -ne 0 ]; then
	echo "usage: $0" >&2
	exit 2
fi

module=$(go list -m) || exit 2
packages=$(go list ./...) || exit 2

out=""
while IFS= read -r pkg; do
	[ -n "$pkg" ] || continue
	rel=${pkg#"$module"}
	rel=${rel#/}
	[ -n "$rel" ] || rel=.
	case $rel in
	tools | tools/*) continue ;;
	esac
	# The values go into a CI matrix and job names.
	if ! [[ "$rel" =~ ^[A-Za-z0-9._~+/-]+$ ]]; then
		echo "$0: unexpected package directory: $rel" >&2
		exit 2
	fi
	if ! names=$(go test -list '^Fuzz' "$pkg"); then
		echo "$0: go test -list failed for $pkg" >&2
		exit 2
	fi
	while IFS= read -r name; do
		if [[ "$name" =~ ^Fuzz[A-Za-z0-9_]*$ ]]; then
			out+="{\"package\":\"$rel\",\"target\":\"$name\"}"$'\n'
		fi
	done <<<"$names"
done <<<"$packages"

if [ -z "$out" ]; then
	echo "$0: no fuzz targets found" >&2
	exit 1
fi
printf '%s' "$out"
