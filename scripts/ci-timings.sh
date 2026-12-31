#!/usr/bin/env bash
# Prints the median and maximum duration of every job of the pull request
# workflows over their last N completed runs (default 20) as Markdown
# tables, for docs/ci-timings.md. It only reads from the GitHub API:
#
#   scripts/ci-timings.sh        # last 20 runs per workflow
#   scripts/ci-timings.sh 50
#
# A job's duration is completed_at minus started_at of the newest attempt
# of the run; skipped jobs are left out. The runner time of a run is the
# sum of the durations of its jobs. Policy runs on pull_request_target,
# the other workflows on pull_request.
set -euo pipefail

n=${1:-20}
if ! [[ "$n" =~ ^[1-9][0-9]*$ ]] || [ "$n" -gt 100 ]; then
	echo "usage: scripts/ci-timings.sh [N between 1 and 100]" >&2
	exit 2
fi
repo=$(gh repo view --json nameWithOwner --jq .nameWithOwner)

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
: > "$tmp/jobs.jsonl"
for wf in ci.yml security.yml commitlint.yml mutation.yml bench.yml policy.yml; do
	event=pull_request
	[ "$wf" = policy.yml ] && event=pull_request_target
	ids=$(gh api "repos/${repo}/actions/workflows/${wf}/runs?event=${event}&status=completed&per_page=${n}" \
		--jq '.workflow_runs[].id')
	for id in $ids; do
		gh api --paginate --slurp "repos/${repo}/actions/runs/${id}/jobs?per_page=100" |
			jq -c --arg wf "$wf" --arg run "$id" \
				'.[].jobs[] | select(.conclusion != "skipped" and .started_at != null and .completed_at != null)
				 | {wf: $wf, run: $run, job: .name,
				    s: ((.completed_at | fromdateiso8601) - (.started_at | fromdateiso8601))}' \
				>> "$tmp/jobs.jsonl"
	done
done

jq -s -r '
  def median: sort | if length % 2 == 1 then .[length / 2 | floor] else (.[length / 2 - 1] + .[length / 2]) / 2 end;
  def dur: (. | round) as $s | "\($s / 60 | floor) min \($s % 60) s";
  "| Workflow | Job | Runs | Median | Maximum |",
  "|---|---|---:|---:|---:|",
  (group_by([.wf, .job])[] | map(.s) as $d
   | "| \(.[0].wf) | \(.[0].job) | \($d | length) | \($d | median | dur) | \($d | max | dur) |"),
  "",
  "| Workflow | Runs | Median runner time per run | Maximum runner time per run |",
  "|---|---:|---:|---:|",
  (group_by(.wf)[] | (group_by(.run) | map(map(.s) | add)) as $r
   | "| \(.[0].wf) | \($r | length) | \($r | median | dur) | \($r | max | dur) |")
' "$tmp/jobs.jsonl"
