#!/usr/bin/env bash
# Mutation testing with gremlins (https://github.com/go-gremlins/gremlins),
# one run per package of the library. Each package's mutants are tested with
# that package's own tests.
#
#   scripts/mutation.sh              all packages, enforce the thresholds below
#   scripts/mutation.sh crs tile     selected packages
#   NO_THRESHOLDS=1 scripts/mutation.sh   measure only (baseline)
#
# Thresholds are per package: minimum test efficacy and minimum mutator
# coverage, both in percent. They are read from .github/quality/mutation.txt
# (MUTATION_BASELINE overrides the path), which explains them.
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

MUTATION_BASELINE=${MUTATION_BASELINE:-$(dirname "$0")/../.github/quality/mutation.txt}
THRESHOLDS=$(grep -v '^#' "$MUTATION_BASELINE") || {
	echo "cannot read thresholds from $MUTATION_BASELINE"
	exit 2
}

selected=("$@")
fail=0
while read -r pkg eff mcov; do
	[ -z "$pkg" ] && continue
	if [ ${#selected[@]} -gt 0 ] && [[ ! " ${selected[*]} " =~ " ${pkg} " ]]; then
		continue
	fi
	name=$(echo "$pkg" | tr '/' '-')
	[ "$pkg" = "." ] && name=root
	# A report from an earlier run must not survive a run that fails
	# before writing one: make ratchet would read it as a new measurement.
	rm -f "mutation-${name}.json"
	args=("${FLAGS[@]}" -o "mutation-${name}.json")
	if [ "$pkg" = "." ]; then
		# The root package only: every subdirectory is a separate package
		# or, like tools/, a separate module.
		args+=(-E '^[^/]+/')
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
