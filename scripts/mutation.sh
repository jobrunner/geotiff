#!/usr/bin/env bash
# Mutation testing with gremlins (https://github.com/go-gremlins/gremlins),
# one run per package of the library. Each package's mutants are tested with
# that package's own tests.
#
#   scripts/mutation.sh              all packages, enforce the thresholds below
#   scripts/mutation.sh crs tile     selected packages
#   NO_THRESHOLDS=1 scripts/mutation.sh   measure only (baseline)
#   scripts/mutation.sh --config-sha256 PKG   print config_sha256 of PKG
#
# Thresholds are per package: minimum test efficacy and minimum mutator
# coverage, both in percent. They are read from .github/quality/mutation.txt
# (MUTATION_BASELINE overrides the path), which explains them.
#
# Reports are written to mutation-<package>.json and mutation-<package>.log;
# mutation-<package>.yaml is the generated gremlins configuration.
# mutation-<package>.meta.json describes the measurement for the ratchet
# (make ratchet):
#
#   commit_sha        the checked-out commit
#   gremlins_version  GREMLINS_VERSION
#   config_sha256     SHA-256 of the measurement method (method below):
#                     this script, GREMLINS_VERSION, the Go release without
#                     the patch version and the gremlins flags and memory
#                     limit. The floors are not part of it: they only decide
#                     the exit status. A measurement counts only against
#                     others with the same value.
#   complete          true when gremlins finished (exit status 0, or 1
#                     through go run when a package is below its floors) and
#                     wrote a valid report
#   category          quality_regression when complete, infrastructure
#                     otherwise
#
# jq is required.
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
SCRIPT=${BASH_SOURCE[0]}

# pkg_flags PKG prints the gremlins flags that only PKG gets, one per line.
pkg_flags() {
	if [ "$1" = "." ]; then
		# The root package only: every subdirectory is a separate package
		# or, like tools/, a separate module.
		printf '%s\n' -E '^[^/]+/'
	fi
}

# sha256 prints the SHA-256 of its standard input in hex.
sha256() {
	if command -v sha256sum > /dev/null; then
		sha256sum
	else
		shasum -a 256
	fi | awk '{ print $1 }'
}

# method PKG prints the measurement method of PKG, one setting per line:
# everything that can change the measured values.
method() {
	echo "script $(sha256 < "$SCRIPT")"
	echo "gremlins $GREMLINS_VERSION"
	echo "go $(go version | awk '{ print $3 }' | sed -E 's/^(go[0-9]+\.[0-9]+).*/\1/')"
	echo "mem-limit-mb $MEM_LIMIT_MB"
	printf 'flag %s\n' "${FLAGS[@]}"
	pkg_flags "$1" | sed 's/^/flag /'
}

if [ "${1:-}" = --config-sha256 ]; then
	[ $# -eq 2 ] || {
		echo "usage: $0 --config-sha256 PKG"
		exit 2
	}
	method "$2" | sha256
	exit 0
fi

if [ "$(uname -s)" = Linux ] && [ "$MEM_LIMIT_MB" -gt 0 ]; then
	ulimit -v $((MEM_LIMIT_MB * 1024))
fi

command -v jq > /dev/null || {
	echo "jq is required"
	exit 2
}
COMMIT=$(git rev-parse HEAD 2> /dev/null) || COMMIT=unknown

# write_meta PKG NAME STATUS writes mutation-NAME.meta.json for the gremlins
# run of PKG that ended with exit status STATUS.
write_meta() {
	local pkg=$1 name=$2 status=$3 complete=false category=infrastructure config
	if { [ "$status" -eq 0 ] || [ "$status" -eq 1 ]; } &&
		jq -e '(.test_efficacy | type == "number") and (.mutations_coverage | type == "number")' "mutation-${name}.json" > /dev/null 2>&1; then
		complete=true category=quality_regression
	fi
	config=$(method "$pkg" | sha256)
	jq -n --arg package "$pkg" --arg commit "$COMMIT" --arg gremlins "$GREMLINS_VERSION" \
		--arg config "$config" --argjson complete "$complete" --arg category "$category" \
		'{package: $package, commit_sha: $commit, gremlins_version: $gremlins, config_sha256: $config, complete: $complete, category: $category}' \
		> "mutation-${name}.meta.json"
	echo "$complete"
}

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
	rm -f "mutation-${name}.json" "mutation-${name}.meta.json"
	args=("${FLAGS[@]}" -o "mutation-${name}.json")
	while IFS= read -r flag; do
		args+=("$flag")
	done < <(pkg_flags "$pkg")
	# Thresholds go through a config file: gremlins (v0.5.1 and v0.6.0)
	# ignores the --threshold-efficacy/--threshold-mcover flags.
	if [ -n "${NO_THRESHOLDS:-}" ]; then
		eff=0 mcov=0
	fi
	printf 'unleash:\n  threshold:\n    efficacy: %s\n    mutant-coverage: %s\n' "$eff" "$mcov" > "mutation-${name}.yaml"
	args+=(--config "mutation-${name}.yaml")
	echo "===== gremlins: ${pkg} (min efficacy ${eff}%, min mutator coverage ${mcov}%) ====="
	status=0
	"${GREMLINS[@]}" unleash "${args[@]}" "./${pkg}" > "mutation-${name}.log" 2>&1 || status=$?
	complete=$(write_meta "$pkg" "$name" "$status")
	if [ "$complete" != true ]; then
		echo "FAILED: gremlins did not finish for ${pkg} (exit status ${status}), see mutation-${name}.log"
		fail=1
	elif [ "$status" -ne 0 ]; then
		echo "FAILED: ${pkg} is below its threshold, see mutation-${name}.log (LIVED mutants)"
		fail=1
	fi
	grep -E 'Killed:|Timed out:|Test efficacy:|Mutator coverage:' "mutation-${name}.log"
done <<< "$THRESHOLDS"
exit "$fail"
