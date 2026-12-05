#!/usr/bin/env bash
# Self-test of scripts/gate-result.sh: the aggregate result of the mutation
# workflow for every combination of the select and pr job results.
#
#   bash scripts/gate-result_test.sh
set -uo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=scripts/gate-result.sh
source "$here/gate-result.sh"

total=0
failed=0

# expect <want> <select> <run> <list>
expect() {
  local want=$1 got
  shift
  total=$((total + 1))
  gate_result "$@" >/dev/null 2>&1
  got=$?
  if [ "$got" -ne "$want" ]; then
    failed=$((failed + 1))
    echo "FAIL: gate_result $* returned $got, want $want"
  fi
}

expect 0 success success '["codec"]'
expect 0 success skipped '[]'
expect 1 success skipped '["codec"]'
expect 1 success failure '["codec"]'
expect 1 success cancelled '["codec"]'
expect 1 failure skipped '[]'
expect 1 cancelled skipped '[]'
expect 1 skipped skipped '[]'
expect 1 success success ''

# Called directly with the wrong number of arguments: usage error.
total=$((total + 1))
bash "$here/gate-result.sh" success skipped >/dev/null 2>&1
if [ $? -ne 2 ]; then
  failed=$((failed + 1))
  echo "FAIL: gate-result.sh with two arguments did not exit 2"
fi

if [ "$failed" -ne 0 ]; then
  echo "not ok $((total - failed))/$total"
  exit 1
fi
echo "ok $total/$total"
