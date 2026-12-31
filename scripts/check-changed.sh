#!/usr/bin/env bash
# Checks of the packages that the changes since BASE select, for make
# check-fast and make check-changed:
#
#   scripts/check-changed.sh fast main   # go test -short and qa policy
#   scripts/check-changed.sh race main   # go test -race
#
# qa select chooses the packages with the rules of make mutation-changed
# (.github/quality/mutation-select.txt) from the tracked files that differ
# between the merge base of BASE and HEAD and the working tree, so that
# uncommitted changes count. Only packages listed in
# .github/quality/mutation.txt can be selected.
#
# In mode fast, qa policy then evaluates the commits since the merge base
# (not the working tree) as policy.yml does, with the surfaces file of the
# merge base, no reviews and no authorizers. It shows which changes will
# need an approving review of an authorizer. Such a finding is reported
# but does not fail the script: no local run can satisfy it, and the
# required check policy enforces it on the pull request. An error of qa
# policy itself fails the script.
set -euo pipefail

mode=${1:?usage: scripts/check-changed.sh fast|race BASE}
base_ref=${2:?usage: scripts/check-changed.sh fast|race BASE}
case $mode in
fast | race) ;;
*)
	echo "unknown mode $mode; want fast or race" >&2
	exit 2
	;;
esac
root=$(git rev-parse --show-toplevel)
cd "$root"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# Built and then run: go run reports every non-zero exit status as 1,
# which would hide an error (status 2) of qa policy behind a finding.
go -C tools/qa build -o "$tmp/qa" .
qa() { "$tmp/qa" "$@"; }

merge_base=$(git merge-base "$base_ref" HEAD)
git diff --no-ext-diff --name-status -M -z "$merge_base" > "$tmp/changes.z"
# A separate assignment, so that a failing qa select stops the script.
selected=$(qa select -changes "$tmp/changes.z" -rules "$root/.github/quality/mutation-select.txt" \
	-baseline "$root/.github/quality/mutation.txt" -module "$root" -out "$tmp/selection.json" 2> "$tmp/select.md") || {
	cat "$tmp/select.md" >&2
	exit 1
}
pkgs=()
for p in $selected; do
	pkgs+=("./$p")
done
if [ ${#pkgs[@]} -eq 0 ]; then
	echo "No package selected for the changes since $base_ref."
elif [ "$mode" = fast ]; then
	echo "go test -short -count=1 ${pkgs[*]}"
	go test -short -count=1 "${pkgs[@]}"
else
	echo "go test -race -count=1 ${pkgs[*]}"
	go test -race -count=1 "${pkgs[@]}"
fi

[ "$mode" = fast ] || exit 0

head=$(git rev-parse HEAD)
git diff --no-ext-diff --name-status -M -z "$merge_base" "$head" > "$tmp/policy-changes.z"
git show "$merge_base:.github/policy/surfaces.txt" > "$tmp/surfaces.txt"
: > "$tmp/authorizers.txt"
echo '[]' > "$tmp/reviews.json"
status=0
qa policy -base "$merge_base" -head "$head" -changes "$tmp/policy-changes.z" \
	-surfaces "$tmp/surfaces.txt" -authorizers "$tmp/authorizers.txt" -reviews "$tmp/reviews.json" \
	-out "$tmp/policy.json" -repo "$root" > "$tmp/policy.md" || status=$?
case $status in
0) echo "policy: no change since $base_ref needs an approval." ;;
1)
	grep -E '^\|' "$tmp/policy.md" | awk -F' \\| ' 'NR <= 2 || $NF ~ /true/' || true
	echo "policy: NEEDS APPROVAL. The changes above need an approving review of an authorizer" \
		"on the pull request (docs/ci-policy.md); this does not fail make check-fast."
	;;
*)
	echo "policy: qa policy failed with status $status" >&2
	exit "$status"
	;;
esac
