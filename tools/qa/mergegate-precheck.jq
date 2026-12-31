# Pre-check of the merge gate (merge-gate.yml, job select): decides whether
# a head commit is evaluated after a workflow_run, so that the evaluation
# does not run after every single completed workflow. It only decides when
# to evaluate; qa mergegate decides the result. It runs before Go is set up
# and is tested by mergegate_precheck_test.go.
#
# Inputs: $head (commit), $app (id of the controller app), $expect (the text
# of .github/policy/required-checks.txt from main), $runs and $checks (the
# output of gh api --paginate --slurp for actions/runs?head_sha=$head and for
# the merge-gate check runs of the head commit, read with --slurpfile).
#
# Output, one line: "evaluate: <reason>" or "skip: waiting for <workflows>".
# The head commit is evaluated if
#   - the newest merge-gate check run is completed without the conclusion
#     failure (skipping would keep a result that may no longer hold),
#   - the newest pull_request run of a listed workflow completed with a
#     conclusion other than success, or
#   - every listed workflow has a newest pull_request run and all of them
#     completed.
# The newest run is the one with the highest id, and of equal ids the
# highest attempt, as in qa mergegate. Malformed input is an error, upon
# which merge-gate.yml evaluates the head commit.

def pages($name):
  if type != "array" then error("\($name): not an array of response pages") else . end;

def items($field):
  .[] | if (.[$field] | type) != "array" then error("a page has no \($field)") else . end | .[$field][];

def workflows:
  [ $expect | split("\n")[] | sub("#.*$"; "") | select(test("[^ \t]"))
    | split("\t") | map(gsub("^[ \t]+|[ \t]+$"; ""))
    | if length < 3 or length > 4 or any(.[0:3][]; . == "") then error("required-checks.txt: malformed line") else . end
    | .[1] | select(. != "-") ]
  | unique
  | if length == 0 then error("required-checks.txt: no workflow") else . end;

($runs[0] | pages("runs") | [items("workflow_runs")
  | select(.event == "pull_request" and .head_sha == $head)]) as $prruns
| ($checks[0] | pages("checks") | [items("check_runs")
  | select(.name == "merge-gate" and .head_sha == $head and .app.id == $app)]
  | sort_by(.started_at, .id) | last) as $gate
| [ workflows[] as $p
    | { path: $p, run: ($prruns | map(select(.path == $p)) | sort_by(.id, .run_attempt) | last) } ] as $w
| ($w | map(select(.run == null or .run.status != "completed") | .path)) as $open
| if $gate != null and $gate.status == "completed" and $gate.conclusion != "failure" then
    "evaluate: merge-gate is completed without the conclusion failure"
  elif any($w[]; .run != null and .run.status == "completed" and .run.conclusion != "success") then
    "evaluate: a required workflow did not succeed"
  elif ($open | length) == 0 then
    "evaluate: every required workflow completed"
  else
    "skip: waiting for " + ($open | join(", "))
  end
