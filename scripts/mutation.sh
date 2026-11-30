#!/usr/bin/env bash
# Mutation testing with gremlins (https://github.com/go-gremlins/gremlins),
# one run per package of the library. Each package's mutants are tested with
# that package's own tests.
#
#   scripts/mutation.sh              all packages, enforce the thresholds below
#   scripts/mutation.sh crs tile     selected packages
#   NO_THRESHOLDS=1 scripts/mutation.sh   measure only (baseline)
#
# Thresholds are per package: minimum test efficacy (killed / (killed + lived))
# and minimum mutator coverage ((killed + lived) / all mutants), both in
# percent. They sit a few points below the last measurement to absorb
# run-to-run noise; raise them when tests improve.
#
# Reports are written to mutation-<package>.json and mutation-<package>.log;
# mutation-<package>.yaml is the generated gremlins configuration.
set -uo pipefail

GREMLINS_VERSION=${GREMLINS_VERSION:-v0.6.0}
GREMLINS=(go run "github.com/go-gremlins/gremlins/cmd/gremlins@${GREMLINS_VERSION}")
# Each mutant rebuilds its test binary, which the timing of the initial
# (cached) test run does not include; a generous coefficient avoids false
# timeouts. Do not use --test-cpu: gremlins v0.6.0 passes it to `go test` as
# the single argument "-cpu N", which go test rejects, so every mutant would
# be reported as killed.
FLAGS=(--workers "${WORKERS:-4}" --timeout-coefficient 30)

# A mutant can turn a bounded loop into an unbounded one that keeps
# allocating until the timeout stops it (crs: c++ becomes c-- in
# SupportedEPSG). With several workers this exhausts the memory of a CI
# runner, which then loses contact with GitHub and the job fails without a
# result. The address space of every process is therefore capped: such a
# mutant dies with "out of memory" and counts as killed. The unmutated tests
# stay well below the cap. MEM_LIMIT_MB=0 disables it; macOS does not
# enforce the limit, so it is set on Linux only.
MEM_LIMIT_MB=${MEM_LIMIT_MB:-3072}
if [ "$(uname -s)" = Linux ] && [ "$MEM_LIMIT_MB" -gt 0 ]; then
	ulimit -v $((MEM_LIMIT_MB * 1024))
fi

# package  min-efficacy  min-mutator-coverage
# Last measured (2026-11-28, gremlins v0.6.0): root 70.6/69.3, codec
# 84.9/60.4, crs 85.6/92.2, internal/ccitt 78.8/94.9, source 71.0/87.9,
# tile 70.6/96.3; lerc 95.3/96.4 (2026-11-30). The remaining lerc mutants
# are equivalent: limits that cannot be reached or checks whose failure
# ends in the same error.
THRESHOLDS="
.              68 67
codec          82 58
crs            83 90
lerc           92 93
internal/ccitt 76 92
source         68 85
tile           68 94
"

selected=("$@")
fail=0
while read -r pkg eff mcov; do
	[ -z "$pkg" ] && continue
	if [ ${#selected[@]} -gt 0 ] && [[ ! " ${selected[*]} " =~ " ${pkg} " ]]; then
		continue
	fi
	name=$(echo "$pkg" | tr '/' '-')
	[ "$pkg" = "." ] && name=root
	args=("${FLAGS[@]}" -o "mutation-${name}.json")
	if [ "$pkg" = "." ]; then
		# The root package only: its subdirectories are separate packages.
		args+=(-E '^(codec|crs|lerc|internal|source|tile|examples|cmd)/')
	fi
	# Thresholds go through a config file: gremlins (v0.5.1 and v0.6.0)
	# ignores the --threshold-efficacy/--threshold-mcover flags.
	if [ -n "${NO_THRESHOLDS:-}" ]; then
		eff=0 mcov=0
	fi
	printf 'unleash:\n  threshold:\n    efficacy: %s\n    mutant-coverage: %s\n' "$eff" "$mcov" > "mutation-${name}.yaml"
	args+=(--config "mutation-${name}.yaml")
	echo "===== gremlins: ${pkg} (min efficacy ${eff}%, min mutator coverage ${mcov}%) ====="
	if ! "${GREMLINS[@]}" unleash "${args[@]}" "./${pkg}" > "mutation-${name}.log" 2>&1; then
		echo "FAILED: ${pkg} is below its threshold, see mutation-${name}.log (LIVED mutants)"
		fail=1
	fi
	grep -E 'Killed:|Timed out:|Test efficacy:|Mutator coverage:' "mutation-${name}.log"
done <<< "$THRESHOLDS"
exit "$fail"
