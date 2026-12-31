#!/usr/bin/env bash
# Benchmark gate: runs the benchmarks of BASE_REF and of the working tree
# on the same machine and compares them with tools/qa bench against the
# tolerances in .github/quality/bench.txt.
#
#   scripts/bench-compare.sh main
#   ROUNDS=5 BENCHTIME=100ms scripts/bench-compare.sh origin/main
#
# The test binaries of both sides are built first and then run in turns
# (base, head, base, head, ...), so that a slow phase of the machine hits
# both sides alike. Each run uses a fixed benchmark time; with a fixed
# iteration count, B/op would include set-up costs spread over few
# iterations. The raw outputs are written to bench-base.txt and
# bench-head.txt, and benchstat prints a readable comparison. A benchmark
# whose function body differs between BASE_REF and the working tree is
# listed in bench-workload.txt (qa benchwork); qa bench reports it as
# workload_changed and does not fail it, because base and head no longer
# measure the same work. qa policy requires an approval for the same
# changes. A benchmark of BASE_REF that the working tree no longer runs
# fails unless .github/quality/bench.txt excludes it. With
# QA_REPORT set to a file, qa bench also writes its gate report for the
# checked-out commit there (docs/qa-report-schema.md).
set -euo pipefail

BENCHSTAT_VERSION=${BENCHSTAT_VERSION:-v0.0.0-20261117185222-4febdb082b2c}
ROUNDS=${ROUNDS:-10}
BENCHTIME=${BENCHTIME:-200ms}

base_ref=${1:?usage: scripts/bench-compare.sh BASE_REF}
report_args=()
if [ -n "${QA_REPORT:-}" ]; then
	case $QA_REPORT in
	/*) ;;
	*) QA_REPORT="$PWD/$QA_REPORT" ;;
	esac
	report_args=(-report "$QA_REPORT" -commit "$(git rev-parse HEAD)")
fi
root=$(git rev-parse --show-toplevel)
cd "$root"

tmp=$(mktemp -d)
cleanup() {
	git worktree remove --force "$tmp/base" 2>/dev/null || true
	rm -rf "$tmp"
}
trap cleanup EXIT
git worktree add --quiet --detach "$tmp/base" "$base_ref"

# build SIDE TREE: compiles the test binary of every package of TREE that
# has benchmarks and lists package directory and binary in $tmp/SIDE.pkgs,
# separated by NUL bytes, so that paths may contain spaces.
build() {
	local side=$1 tree=$2 pkgs pkg dir bin list
	: > "$tmp/$side.pkgs"
	# A separate assignment, so that a failing go list stops the script;
	# inside the for list its status would be ignored.
	pkgs=$(cd "$tree" && go list ./...)
	for pkg in $pkgs; do
		dir=$(cd "$tree" && go list -f '{{.Dir}}' "$pkg")
		bin="$tmp/$side-$(echo "$pkg" | tr '/.' '__').test"
		(cd "$tree" && go test -c -o "$bin" "$pkg") > /dev/null
		# go test -c writes no binary for a package without test files.
		[ -x "$bin" ] || continue
		# A separate assignment, so that a failing listing stops the script;
		# run in the package directory like the measured runs.
		list=$(cd "$dir" && "$bin" -test.list '^Benchmark')
		if [ -n "$list" ]; then
			printf '%s\0%s\0' "$dir" "$bin" >> "$tmp/$side.pkgs"
		fi
	done
	if [ ! -s "$tmp/$side.pkgs" ]; then
		echo "no benchmarks found in $side ($tree)" >&2
		exit 1
	fi
}
build base "$tmp/base"
build head "$root"
go -C tools/qa run . benchwork -base "$(git -C "$tmp/base" rev-parse HEAD)" -repo "$root" -out "$root/bench-workload.txt"
if grep -q '^[^#]' bench-workload.txt; then
	echo "benchmarks with a changed workload (reported, not compared):"
	grep '^[^#]' bench-workload.txt
fi

: > bench-base.txt
: > bench-head.txt
for ((i = 1; i <= ROUNDS; i++)); do
	echo "round $i of $ROUNDS"
	for side in base head; do
		while IFS= read -r -d '' dir && IFS= read -r -d '' bin; do
			(cd "$dir" && "$bin" -test.run '^$' -test.bench . -test.benchmem \
				-test.count 1 -test.benchtime "$BENCHTIME") >> "bench-$side.txt"
		done < "$tmp/$side.pkgs"
	done
done

go run "golang.org/x/perf/cmd/benchstat@${BENCHSTAT_VERSION}" bench-base.txt bench-head.txt || true
echo
go -C tools/qa run . bench -base "$root/bench-base.txt" -head "$root/bench-head.txt" \
	-config "$root/.github/quality/bench.txt" -workload "$root/bench-workload.txt" ${report_args[@]+"${report_args[@]}"}
