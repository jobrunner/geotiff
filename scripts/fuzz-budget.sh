#!/usr/bin/env bash
# Time budget of a run of .github/workflows/fuzz.yml:
#
#   scripts/fuzz-budget.sh <event> <schedule> <fuzztime input>
#   fuzztime=20m
#   timeout=35
#
# <event> is github.event_name, <schedule> the cron line of a scheduled
# run (github.event.schedule) and <fuzztime input> the input of a manual
# run. The nightly schedule fuzzes each target for 20 minutes, the weekly
# one for 3 hours (CI-006, start values; adjust after measuring). A manual
# run takes a duration of hours, minutes and seconds such as 2m or 1h30m,
# at most 210 minutes, so that the fuzz step and its evaluation fit into
# the job timeout of 240 minutes.
#
# The output is fuzztime, the -fuzztime of go test, and timeout, the
# timeout of the fuzz step in minutes: the budget rounded up plus 15
# minutes for the build, the seed corpus and the minimisation of a
# failing input. Lines go to GITHUB_OUTPUT. Exit status 2 means an
# unknown event or schedule or an invalid duration; nothing is printed.
set -euo pipefail

if [ "$#" -ne 3 ]; then
	echo "usage: $0 <event> <schedule> <fuzztime input>" >&2
	exit 2
fi
event=$1 schedule=$2 input=$3

# The cron lines must match the schedule of fuzz.yml.
case $event in
schedule)
	case $schedule in
	'30 3 * * *') fuzztime=20m ;;
	'0 4 * * 6') fuzztime=3h ;;
	*)
		echo "$0: unknown schedule: $schedule" >&2
		exit 2
		;;
	esac
	;;
workflow_dispatch) fuzztime=$input ;;
*)
	echo "$0: unknown event: $event" >&2
	exit 2
	;;
esac

if ! [[ "$fuzztime" =~ ^([0-9]{1,5}h)?([0-9]{1,5}m)?([0-9]{1,5}s)?$ ]] || [ -z "$fuzztime" ]; then
	echo "$0: invalid duration: $fuzztime; want hours, minutes and seconds such as 2m or 1h30m" >&2
	exit 2
fi
h=${BASH_REMATCH[1]%h} m=${BASH_REMATCH[2]%m} s=${BASH_REMATCH[3]%s}
seconds=$((10#${h:-0} * 3600 + 10#${m:-0} * 60 + 10#${s:-0}))
if [ "$seconds" -le 0 ] || [ "$seconds" -gt $((210 * 60)) ]; then
	echo "$0: duration $fuzztime is not between 1 second and 210 minutes" >&2
	exit 2
fi
echo "fuzztime=$fuzztime"
echo "timeout=$(((seconds + 59) / 60 + 15))"
