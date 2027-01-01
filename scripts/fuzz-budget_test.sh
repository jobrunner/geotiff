#!/usr/bin/env bash
# Self-test of scripts/fuzz-budget.sh, the time budget of the scheduled
# and manual fuzz runs (.github/workflows/fuzz.yml):
#
#   bash scripts/fuzz-budget_test.sh
set -uo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script="$here/fuzz-budget.sh"

total=0
failed=0

# expect <want output> <event> <schedule> <input>
expect() {
	local want=$1 got status
	shift
	total=$((total + 1))
	got=$(bash "$script" "$@" 2>/dev/null)
	status=$?
	if [ "$status" -ne 0 ] || [ "$got" != "$want" ]; then
		failed=$((failed + 1))
		echo "FAIL: fuzz-budget.sh $* printed '$got' with status $status, want '$want'"
	fi
}

# reject <event> <schedule> <input>: exit status 2 and no output.
reject() {
	local got status
	total=$((total + 1))
	got=$(bash "$script" "$@" 2>/dev/null)
	status=$?
	if [ "$status" -ne 2 ] || [ -n "$got" ]; then
		failed=$((failed + 1))
		echo "FAIL: fuzz-budget.sh $* printed '$got' with status $status, want nothing and status 2"
	fi
}

nl=$'\n'
expect "fuzztime=20m${nl}timeout=35" schedule '30 3 * * *' ''
expect "fuzztime=3h${nl}timeout=195" schedule '0 4 * * 6' ''
# The input of a scheduled run is ignored.
expect "fuzztime=20m${nl}timeout=35" schedule '30 3 * * *' '9h'
expect "fuzztime=2m${nl}timeout=17" workflow_dispatch '' '2m'
expect "fuzztime=90s${nl}timeout=17" workflow_dispatch '' '90s'
expect "fuzztime=1h30m${nl}timeout=105" workflow_dispatch '' '1h30m'
expect "fuzztime=210m${nl}timeout=225" workflow_dispatch '' '210m'

reject schedule '0 0 * * *' ''
reject push '' '2m'
reject workflow_dispatch '' ''
reject workflow_dispatch '' '0s'
reject workflow_dispatch '' '211m'
reject workflow_dispatch '' '4h'
reject workflow_dispatch '' '1000x'
reject workflow_dispatch '' '2m; echo x'
reject workflow_dispatch '' '-2m'
reject workflow_dispatch '' '1.5h'
reject workflow_dispatch '' '99999999999999999999s'
reject workflow_dispatch '' "2m${nl}timeout=1"

# Called with the wrong number of arguments: usage error.
total=$((total + 1))
if bash "$script" schedule >/dev/null 2>&1; [ $? -ne 2 ]; then
	failed=$((failed + 1))
	echo "FAIL: fuzz-budget.sh with one argument did not exit 2"
fi

if [ "$failed" -ne 0 ]; then
	echo "not ok $((total - failed))/$total"
	exit 1
fi
echo "ok $total/$total"
