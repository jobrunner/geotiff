#!/usr/bin/env bash
# API compatibility gate: compares the exported API of the module at HEAD
# with the latest release tag (v*) reachable from HEAD, using apidiff
# (golang.org/x/exp/cmd/apidiff). An incompatible change must be announced
# by at least one commit since that tag with a breaking change marker
# (type!: or a BREAKING CHANGE: footer), so that release-please raises the
# version accordingly.
#
#   scripts/apicheck.sh          compare with the latest release tag
#   scripts/apicheck.sh v0.1.0   compare with the given ref
#
# Behaviour of apidiff at the pinned version (measured 2026-12-01):
#   - apidiff -m -w FILE MODULE writes the export data of the module in the
#     current directory; internal packages are skipped ("Ignoring internal
#     package" on stderr).
#   - apidiff -m -incompatible OLD NEW prints one line per incompatible
#     change on stdout ("- ./tile.FromColorMap: removed") and nothing when
#     there is none. The exit status is 0 in both cases.
#   - Commands (package main under cmd/ and examples/) are included; they
#     cannot be imported, so their lines are dropped here. A changed
#     identifier is reported as "- ./cmd/x.Name: ...", a removed or added
#     package as "- package github.com/jobrunner/geotiff/cmd/x: removed".
set -euo pipefail

APIDIFF_VERSION=${APIDIFF_VERSION:-v0.0.0-20261128033645-f63ec7c7eed0}
APIDIFF=(go run "golang.org/x/exp/cmd/apidiff@${APIDIFF_VERSION}")
MODULE=github.com/jobrunner/geotiff

root=$(git rev-parse --show-toplevel)
cd "$root"

# The latest release before HEAD: describing HEAD^ instead of HEAD skips a
# tag on HEAD itself, so that a release tag is compared with the previous
# release rather than with itself.
base=${1:-}
if [ -z "$base" ]; then
	if ! base=$(git describe --tags --abbrev=0 --match 'v[0-9]*' HEAD^ 2>/dev/null); then
		echo "::notice::no release tag yet, nothing to compare"
		exit 0
	fi
fi

tmp=$(mktemp -d)
cleanup() {
	git worktree remove --force "$tmp/base" 2>/dev/null || true
	rm -rf "$tmp"
}
trap cleanup EXIT

git worktree add --quiet --detach "$tmp/base" "$base"
(cd "$tmp/base" && "${APIDIFF[@]}" -m -w "$tmp/base.export" "$MODULE")
"${APIDIFF[@]}" -m -w "$tmp/head.export" "$MODULE"

# apidiff writes to files first, so that a failure of apidiff stops the
# script; grep then exits 1 when no line is left, which is not an error.
"${APIDIFF[@]}" -m "$tmp/base.export" "$tmp/head.export" > "$tmp/all.raw"
"${APIDIFF[@]}" -m -incompatible "$tmp/base.export" "$tmp/head.export" > "$tmp/incompatible.raw"
for f in all incompatible; do
	grep -vE "^- (\\./|package ${MODULE//./\\.}/)(cmd|examples)/" "$tmp/$f.raw" > "$tmp/$f.txt" || [ $? -eq 1 ]
done
# Drop section headings whose entries were all filtered out.
awk '/^- /{ if (h != "") print h; h = ""; print; next } { h = $0 }' "$tmp/all.txt" > "$tmp/all.tmp"
mv "$tmp/all.tmp" "$tmp/all.txt"

{
	echo "### API changes since ${base}"
	echo
	if [ -s "$tmp/all.txt" ]; then
		echo '```'
		cat "$tmp/all.txt"
		echo '```'
	else
		echo "None."
	fi
} | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"

if [ ! -s "$tmp/incompatible.txt" ]; then
	exit 0
fi
echo
if ! git log -z --format=%B "${base}..HEAD" | go -C tools/qa run . breaking; then
	echo "::error::incompatible API change since ${base} without a breaking change marker (type!: or BREAKING CHANGE:)"
	exit 1
fi
