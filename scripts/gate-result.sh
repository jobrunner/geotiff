#!/usr/bin/env bash
# Aggregate result of a matrix gate: the pull-request mutation jobs
# (.github/workflows/mutation.yml) and the fuzz jobs of
# .github/workflows/ci.yml.
#
#   scripts/gate-result.sh <select> <run> <list>
#
# <select> and <run> are the results of the selection and matrix jobs
# (success, failure, cancelled or skipped); <list> is the JSON array of the
# selected packages or fuzz targets. Exit status 0 means the gate passes:
# the selection succeeded and the matrix either succeeded or was skipped
# because nothing was selected. Anything else fails, so that a skipped,
# cancelled or failed job never reads as a pass. The fuzz gate also fails
# an empty list before it calls the script, since every run has targets.
#
# The script only decides the aggregate; scripts/mutation.sh and
# scripts/fuzz-run.sh measure.
set -uo pipefail

gate_result() {
  local select=$1 run=$2 list=$3
  echo "select: $select, run: $run, list: $list"
  [ "$select" = success ] || return 1
  [ -n "$list" ] || return 1 # no list output: fail closed
  [ "$run" = success ] && return 0
  [ "$run" = skipped ] && [ "$list" = '[]' ] && return 0
  return 1
}

# Called directly, not sourced.
if [ "${BASH_SOURCE[0]}" = "$0" ]; then
  if [ "$#" -ne 3 ]; then
    echo "usage: $0 <select> <run> <list>" >&2
    exit 2
  fi
  gate_result "$@"
fi
