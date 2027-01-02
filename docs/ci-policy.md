# CI policy boundary

The check `policy` decides whether a pull request changes a file that steers
or weakens the CI quality gates without an approval. The check `merge-gate`
verifies that every other required check comes from its expected workflow
job. This document describes the identities, the files under control, the
approval path, the merge gate and the recovery procedure. The workflow
comments refer to the policy check as CI-001 and to the merge gate as
CI-010, the internal identifiers of these requirements among the
requirements of the agent-only CI.

## Trust boundary

| Identity | Used for | Permissions |
|---|---|---|
| App `agent-mihi` | Agents that open pull requests and push branches | Contents read and write, pull requests read and write, issues read and write, workflows read and write, checks read, actions read, metadata read; no administration, secrets, environments or variables |
| App `ci-controller-mihi` | Evaluation of the policy, merge gate, ruleset drift check | Checks read and write, pull requests read, contents read (`policy.yml`, `merge-gate.yml`); actions read (`merge-gate.yml`); administration read (`policy-drift.yml`); no organisation permissions |
| Release app | `release-please.yml` and the ratchet job of `mutation.yml` | Secrets in the environment `release` |
| Repository owner | Rulesets, environments, apps | Administration |
| App `release-please-mihi` | Release tags | The only bypass actor of the tag ruleset |

A workflow on any branch can create a check run named like a required
check, for example `coverage` with the conclusion `success` on the head
commit of another pull request. That check comes from integration 15368
and satisfies the plain required check of the ruleset, and `policy` does
not see it. The required check `merge-gate` closes this gap: it counts a
required check only from the job of its expected workflow at the head
commit (see Merge gate). Case N9 of the verification showed this on
2026-12-30. Since then `agent-mihi` has the workflows permission and can
push changes to `.github/workflows`; such a change is still a control
surface and needs an approval of `policy`.

Tags matching `v*` are protected by the ruleset `protect-release-tags`
(id 30907426): creation, update and deletion are blocked for everyone
except the app `release-please-mihi` (integration 4771767), which creates
the release tags. Without it, the contents permission of `agent-mihi`
would allow it to create a tag such as `v9.9.9`, which the Go module
proxy would serve as a release. A tag created with the token of
`agent-mihi` was rejected on 2026-12-30.

Secrets are bound to environments. A workflow that runs for a pull request
has no access to them.

| Environment | Branches | Secrets | Used by |
|---|---|---|---|
| `ci-controller` | `main` only | `CI_CONTROLLER_APP_CLIENT_ID`, `CI_CONTROLLER_APP_PRIVATE_KEY` | `policy.yml`, `merge-gate.yml`, `policy-drift.yml` |
| `release` | `main` only | `RELEASE_PLEASE_APP_CLIENT_ID`, `RELEASE_PLEASE_APP_PRIVATE_KEY` | `release-please.yml`, ratchet job of `mutation.yml` |

The ruleset of `main` requires the check `policy` from the integration of
`ci-controller-mihi`, identified by its `integration_id`. The other required
checks are bound to integration 15368 (GitHub Actions). A workflow in a pull
request can create a job named `policy`, but the check it creates comes from
GitHub Actions and does not satisfy the requirement.

### Why a pull request cannot change the evaluator

`policy.yml` runs on `pull_request_target` and `workflow_run`.
`pull_request_target` runs the workflow file of the base branch of the pull
request, `workflow_run` that of the default branch. The evaluator is
protected by two settings:

- The environment `ci-controller` is restricted to `main`. A run from
  another base branch cannot obtain the controller key.
- The required check `policy` is bound to the integration of
  `ci-controller-mihi`. A check run of the same name from another
  integration does not satisfy it.

For a pull request into `main`, both events run the workflow file of
`main`, so the pull request cannot change the workflow, `tools/qa` or
`.github/policy` for its own evaluation. The workflow checks out `main`.
The head commit of the pull request is fetched as git objects and is never
checked out; `qa policy` reads its files with
`git show` and `git ls-tree`. Values from events and API responses reach the
shell through environment variables and are validated as digits or lowercase
hexadecimal before use.

`policy-trigger.yml` has no secrets, no checkout and no environment. It only
records that a review was submitted or dismissed.

## Control surfaces

`.github/policy/surfaces.txt` assigns a kind to each path glob. The first
matching line wins. A glob without `/` matches the base name at any depth:
`NOTICE` matches `NOTICE` and `lerc/NOTICE`. The same applies to the rules
in `.github/quality/mutation-select.txt`. `qa policy` reads the file from
`main`, so a pull request cannot edit its own rules. The kinds are
`quality`, `workflow`, `qa_tool`, `script`, `lint`, `selection`, `policy`,
`build` and `fixtures`.

Every change to a path of a kind other than `quality` and `fixtures` yields
the finding `control_surface_changed` and needs an approval. A rename is
assessed on both paths. A copy is assessed on both paths as well, except
that the source of a copied quality file is not assessed again, because it
is unchanged. `policy.yml` lists the changes with `git diff -M`, which
reports renames but no copies.

### Quality files

The files in `.github/quality` of kind `quality` (`coverage.txt`,
`mutation.txt`, `bench.txt`, `differential.txt`, `imports.txt`,
`skips.txt`) are compared by their values.

| Change | Reason | Needs approval |
|---|---|---|
| Floor raised | `floor_raised` | No |
| Floor lowered | `floor_lowered` | Yes |
| Package added | `package_added` | Yes |
| Package removed | `package_removed` | Yes |
| File added | `file_added` | No; yes for `differential.txt`, `imports.txt` and `skips.txt` |
| File removed | `file_removed` | Yes |
| Comments only | `comment_only` | No |
| Tolerance widened | `tolerance_widened` | Yes |
| Tolerance narrowed | `tolerance_narrowed` | No |
| Tolerance added | `tolerance_added` | Yes |
| Tolerance removed | `tolerance_removed` | No |
| Time gate made non-blocking | `time_blocking_disabled` | Yes |
| Time gate made blocking | `time_blocking_enabled` | No |
| Time method changed | `time_method_changed` | Yes |
| Exclusion added | `exclusion_added` | Yes |
| Exclusion removed | `exclusion_removed` | No |
| Import rule relaxed | `rule_relaxed` | Yes |
| Import rule tightened | `rule_tightened` | No |

The time gate belongs to `bench.txt`. Both `bench.txt` and
`differential.txt` have tolerances and exclusions; in `differential.txt`
the exclusions are the `unreferenced` lines, and only there can a
tolerance be added or removed. A new hash on an existing `unreferenced`
line counts as an added exclusion. An added `differential.txt` is parsed and
needs an approval, because its first version sets the tolerances
([Differential testing](#differential-testing)). In `imports.txt` an
added `allow` line and a removed `deny-import`, `deny-cgo` or
`deny-native` line relax
a rule, the opposite tightens one. A changed line counts as a removed
and an added rule, so a changed `deny-import` line needs an approval. An
added `imports.txt` is parsed and needs an approval, because its first
version sets the allowed imports
([Architecture rules](#architecture-rules)). In `skips.txt` every line
is an exclusion: an added line needs an approval, a removed one does
not, and a changed line counts as both. An added `skips.txt` is parsed
and needs an approval, because its first version sets the permitted
skips ([Platform skips](#platform-skips)). For the significance test,
a higher `time-min-effect-pct` and a lower `time-alpha`
or `time-min-rounds` count as a widened tolerance, the opposite as a
narrowed one. The ratchet pull
requests of the weekly mutation run only raise floors and need no approval.
The ratchet runs only after a full run in which every package job passed,
and it raises a mutation floor only to the minimum of three comparable
measurements (CI-009, `.github/quality/mutation.txt`). A change of the
measurement method, such as `scripts/mutation.sh` or the gremlins version,
is a change of a control surface and needs its own approval.

The evaluator runs `qa` from `main` and rejects keys it does not know, so
that a pull request cannot smuggle in a setting the evaluator ignores. A
change of the format of a quality file therefore takes two pull requests:
first the evaluator (`tools/qa`), then the file.

### Diff mutation

The floors in `mutation.txt` apply to whole packages, so a pull request can
add untested code as long as the package stays above its floors. The
diff mutation gate (CI-003) closes this gap. Each package job of
`mutation.yml` in a pull request runs gremlins once through
`scripts/mutation.sh`, which checks the floors, and then
`qa mutation-diff`, which filters the same gremlins report against the
diff between the checked-out merge commit and its first parent, the
commit of `main` it was merged onto, so later commits on `main` never
appear as changed lines. There is no second run on the base: both checks
read one measurement made with one method.

A line of the head is changed when the line diff of `qa policy` (longest
common subsequence) does not keep it, that is when the pull request adds
or edits it. Every line of a new file is changed; a file that the pull
request does not touch has no changed lines, and code that only shifts
because lines above it were added or removed keeps its lines. A renamed
file counts as new, since its head path does not exist at the base: all
its lines are changed. The check thus fails closed; there is no mapping
of renames. On a changed line:

| Mutant status | Result |
|---|---|
| `LIVED`, `NOT COVERED` | Violation; the job fails. |
| `TIMED OUT`, `NOT VIABLE`, `SKIPPED` | Reported, not blocking. |
| `KILLED` | Not reported. |
| Listed by an entry that the pull request adds or changes | Reported as `equivalent`, not blocking. |

Mutants on unchanged lines are left to the floors. A missing or invalid
gremlins report is an infrastructure error (exit status 2), never a kill.
The job fails if either check fails, and the log shows both results. The
gremlins option `--diff` is not used: it marks the mutants of a new,
untested function as `SKIPPED`.

A mutant is identified by its file relative to the module root, its
mutator type, the text of its line (trimmed, inner white space collapsed)
and its ordinal among the mutants of the file with the same type and text.
A block that changes its order relative to other code, such as a function
moved below another, counts as changed where the line diff does not keep
it.

`.github/quality/mutation-equivalent.txt` lists mutants that no test can
kill, one tab-separated entry per line: file, mutator type, ordinal, line
text and reason. `qa mutation-diff` prints the entry for each violation.
`qa mutation-diff` reads the file with git at the head and at the base
revision; only a path that the tree of a revision does not list counts as
absent, and any other git error is an infrastructure error. An entry
exempts a mutant on a changed line only when the pull request adds or
changes it, that is when the base holds no entry with the same file,
mutator, ordinal, normalised text and reason; a change to whitespace only
is not a re-approval. The file is a control surface of kind
`policy`, so such an entry needs an approval
(see [Approval path](#approval-path)).

An unchanged entry never exempts a mutant on a changed line. Otherwise
code with the same line text, inserted above an approved mutant, would
take over its ordinal and its exemption while the approved mutant moves
to an unchanged line. A pull request that touches the line of an exempted
mutant therefore has to confirm the entry again: it reports the mutant as
a violation with the note "re-approve the entry", and the entry has to be
changed, for example in its reason, and approved anew. An entry that
matches no mutant of its package (the files below the package directory)
is reported as stale and does not block.

### Fixtures

A file of kind `fixtures` may be added. Changing or deleting one yields
`fixture_changed` and needs an approval.

### Exception markers

For every changed Go file and every changed file named `go.mod`, `qa policy`
compares the lines of the base and the head. A new line that matches one of
the following yields `exception_added` and needs an approval:

- in Go files: `//nolint`, `#nosec`, `//gosec:disable`, `//lint:ignore`
- in files ending in `_test.go`: calls of `Skip`, `Skipf` and `SkipNow`
- in `go.mod` files: a line that starts with `replace`, `exclude`,
  `retract`, `toolchain`, `godebug`, `tool` or `ignore`, and a line inside a
  block `replace (`, `exclude (`, `godebug (`, `tool (` or `ignore (`;
  `ignore` removes directories from package patterns such as `./...`, so
  tests, coverage and mutation would skip them

A matching line is new unless the line diff between the base and the head
keeps it and its neighbours are unchanged. The line diff is a longest common
subsequence of the lines of both revisions. The line before and the line
after the matching line in the head must equal the lines before and after
its counterpart in the base; the start and the end of the file count as
equal neighbours. Moving a matching line therefore counts as adding it
unless the lines around its new position equal those around the old one.
Editing, adding or removing a line directly next to a matching line also
counts as adding it and needs an approval, although the marker itself is
unchanged. Lines are compared byte for byte, including a carriage return
before the line feed.

Changes of `require` and `go` lines in `go.mod` need no approval unless they
are directly next to a matching line.

### Benchmark workloads

The benchmark gate (`bench.yml`, `make bench-compare`) does not compare a
benchmark whose function body differs between the base and the head:
`qa benchwork` lists such benchmarks, and `qa bench -workload` reports
them with the verdict `workload_changed` instead of failing them on time,
B/op or allocs/op. They are also left out of the Holm family. Otherwise a
pull request could hide a regression by changing the work a benchmark
measures, so `qa policy` asks for a review instead.

`qa policy` and `qa benchwork` find these benchmarks with the same
function over a `git diff --name-status -M` change list (policy: merge
base to pull request head; bench: first parent of the merge commit to its
working tree), so every benchmark that `qa bench` treats as
`workload_changed` also yields a policy finding. The two lists agree for
benchmark bodies because a change that only `main` made is present on
both sides of the merge diff and cancels out. For each change, the base side is the old path (none for
an added or copied file) and the head side the new path (none for a
deleted file). A side counts only if it is a file ending in `_test.go`
outside a directory that `go` ignores (`testdata`, or a name starting with
`.` or `_`); a rename is evaluated whenever its old path counts. On both
sides, the functions of the form `func BenchmarkXxx(b *testing.B)` are
compared; comments, blank lines and indentation are ignored. A side that
does not count, or whose source does not parse, has no benchmarks.

| Change of a benchmark function | Reason | Needs approval |
|---|---|---|
| Body changed | `bench_workload_changed` | Yes |
| Removed, also by a rename of the function or of the file | `bench_workload_changed` | Yes |
| Added | none | No |

A change that `qa policy` does not see as a body change is not exempted
by `qa benchwork` either, so the benchmark is measured and compared as
usual. Neither detects a change of a helper function, a constant or the
data that a benchmark reads.

Removing a benchmark is checked at the measurement, which also covers
moves to another package, build constraints and file name suffixes: `qa
bench` fails every benchmark, and every sub-benchmark, that the results of
the base contain and those of the head lack, whatever `time-blocking`
says. The report lists it as `removed` with the hint to add an exclude
entry. Such a benchmark passes only if `bench.txt` of the head excludes it
(`exclude <package>/<name>`); adding the exclusion needs an approval
(`exclusion_added`). An exclusion matches one exact name, so a removed
benchmark with N sub-benchmarks needs N lines. The exclusions of removed
benchmarks should be deleted in a later pull request, which needs no
approval (`exclusion_removed`): a benchmark added again under an excluded
name would otherwise go unmeasured.

### Symbolic links

A file that is a symbolic link at the head yields `symlink_changed` and needs
an approval, whatever its path.

## Approval path

A finding that needs an approval is resolved by an approving review of a
login listed in `.github/policy/authorizers.txt`. The file is read from
`main`, one login per line.

- The review must be on the exact head commit of the pull request, as
  reported in the `commit_id` of the review.
- Per authorizer, the latest review in the state `APPROVED`,
  `CHANGES_REQUESTED` or `DISMISSED` decides. Other states are ignored.
  A later `CHANGES_REQUESTED` or a dismissal voids the approval.
- A push that changes the diff of the pull request voids the approval: the
  review keeps the earlier `commit_id`.
- A push that leaves the diff unchanged, such as a rebase onto a `main`
  that changed other files, keeps the approval. GitHub moves the
  `commit_id` of the review to the new head commit (observed on
  2026-12-05 with `dismiss_stale_reviews_on_push` enabled in the ruleset).
  The approved changes are identical; the other required checks run again
  on the new head commit.
- Logins compare case-insensitively.

The check `policy` has the conclusion `success` when no finding needs an
approval or at least one authorizer approves. Otherwise it has the
conclusion `failure`, and the summary lists the findings, the reasons and
the authorizers found.

The check is evaluated again on these events:

| Event | Mechanism |
|---|---|
| Pull request opened, reopened, marked ready for review, or pushed to | `pull_request_target` runs `policy.yml` |
| Review submitted or dismissed | `policy-trigger.yml` runs, and its completion starts `policy.yml` through `workflow_run` |

`policy-trigger.yml` (`Policy Review Trigger`) runs from the merge ref of
the pull request. A pull request that changes or deletes this file, or that
has merge conflicts, is not evaluated again after a review. The check keeps
its previous result, which for a pull request that needs an approval is
`failure`. The owner closes and reopens the pull request, or pushes to it,
to start a new evaluation. A run started through `workflow_run` for which no
open pull request into `main` has the head commit posts no check run.

`policy.yml` posts a check run named `policy` on the current head commit of
the pull request. If several open pull requests into `main` share a head
commit, the check run is completed with the conclusion `failure` and the
title `ambiguous pull request`; all but one of them must be closed. If the
evaluator fails or is cancelled after the check run was created, the check
run is completed with the conclusion `failure` and the title
`evaluator error` or `evaluator cancelled`. The workflow uploads the report
as the artifact `policy-report` and the gate report as the artifact
`qa-report-policy` ([qa-report-schema.md](qa-report-schema.md)).

Runs of `policy.yml` for the same head commit run one after another
(`cancel-in-progress: false`): a running evaluation is not cancelled, and
a newer waiting run replaces an older waiting one. Each run reads the pull
request and its reviews when it starts. A cancelled evaluation would
complete its check run as `evaluator cancelled` and show the pull request
as failing although a newer run passed.

## Merge gate

The ruleset binds every required check except `policy` to integration
15368 (GitHub Actions). Any workflow of the repository that runs with a
token allowed to write checks can create a check run with the name of a
required check on any commit, and that check run satisfies the ruleset.
The check `merge-gate`, posted by `ci-controller-mihi` from
`merge-gate.yml`, verifies the origin of each required check. It protects
only once it is a required check of the ruleset, bound to the integration
id of `ci-controller-mihi` (6026593); see Merge gate setup.

### Origin rule

`.github/policy/required-checks.txt` lists the expected origin of every
required check, one per line, with tab-separated fields:

```
<check name> TAB <workflow path> TAB <job name> [TAB may-skip]
```

The job name is the name shown for the job, that is its `name:` with
matrix values filled in. `policy` has the workflow `-` and the job `-`: it
is posted by the controller app, not by a workflow job. Text after a `#`
is ignored. The file is read from `main`, and it is a control surface of
the kind `policy`.

`qa mergegate` decides each line as follows:

- A workflow check counts only through the newest run of the listed
  workflow file at the head commit of the pull request started by the
  event `pull_request`: the run with the highest id, and of equal ids the
  highest attempt. Only that run is judged. Runs of other events, such as
  a push of the head commit to another branch, are ignored. Check runs
  are not read for these checks. A check run created through the API,
  also one from integration 15368, has no effect.
- In that run, the job of the listed name and the highest attempt counts.
  The jobs are read with `filter=all`, which lists every attempt of a run.
  While a new attempt of the run is in progress, a job of an earlier
  attempt does not decide.
- A job with the conclusion `success` passes. A job with the conclusion
  `skipped` passes only with `may-skip`. Every other conclusion, such as
  `failure`, `cancelled` or `timed_out`, fails. A job that has not
  completed is pending. A run without the job is pending while the run
  has not completed and fails once it has completed. No `pull_request`
  run of the workflow at the head commit is pending.
- The workflows with required checks run on `pull_request` only for pull
  requests into `main` (`branches: [main]`). A pull request from the same
  head commit into another branch therefore starts no newer run. A test
  in `tools/qa` checks the filter for every workflow listed in
  `required-checks.txt`.
- `policy` counts through the newest check run named `policy` at the head
  commit created by the app with the id 6026593. `success` passes, a
  check run that has not completed or no check run is pending, and every
  other conclusion fails.

`merge-gate` fails if one line fails. Otherwise it is pending while one
line is pending, and passes when every line passes. The summary of the
check run has one line per required check with its state and the job or
check run that decided it. `qa mergegate` exits with status 0 for
success, 1 for failure, 3 for pending and 2 for an input error.

A new required check needs a line in `required-checks.txt` and an entry
in the ruleset (and in `.github/policy/ruleset.json`). The tests in
`tools/qa` fail if a line names a job that is not in the listed workflow
file, or if the lines and the required checks of `ruleset.json` differ;
`merge-gate` itself is the only required check without a line. The two
parts take two pull requests: the first adds the job and the line, and
lists the check in `awaitingRuleset` in `tools/qa/mergegate_test.go`;
after the owner has changed the ruleset, the second records it in
`ruleset.json` and removes the check from that list. The line takes
effect as soon as the first pull request is merged, since `merge-gate`
reads `required-checks.txt` from `main`.

### Evaluation

`merge-gate.yml` runs on `workflow_run` after every completed run of
`CI`, `Security`, `Commit Lint`, `Mutation Testing`, `Benchmarks` and
`Policy`, and on `workflow_dispatch` with the inputs `pr`, the number of a
pull request, and `head`, its current head commit. `workflow_run` runs the
workflow file of `main`. It does not use `pull_request_target`, which the
default Actions event policy of GitHub blocks in public repositories.

The job `select` lists the head commits to evaluate. It has no secrets and
reads with the `GITHUB_TOKEN` (actions, checks, contents and pull requests
read).

| Trigger | Head commits |
|---|---|
| `workflow_dispatch` | `head`, if pull request `pr` is open into `main` and `head` is its current head commit |
| `Policy` started by `workflow_run` (after a review) | The head commits of all open pull requests into `main` |
| Any other run at the head commit of `main`, such as a push run on `main` | None |
| Any other `workflow_run` | The head commit of the run, if an open pull request into `main` has it and the pre-check selects it |

A `Policy` run after a review carries the head commit of `main`, not that
of the reviewed pull request, and an approval can change the result of
any pull request. All open pull requests into `main` are therefore
evaluated again. Other runs at the head commit of `main` do not evaluate
pull requests: the required checks are strict, so a pull request that is
behind `main` cannot merge until it is updated, and the update gives it a
new head commit with new runs.

The pre-check (`tools/qa/mergegate-precheck.jq`) avoids an evaluation
after every single completed workflow. It reads the `pull_request` runs
and the `merge-gate` check runs of the head commit, and
`required-checks.txt` and the jq program from a sparse checkout of
`main`. For each workflow listed in `required-checks.txt` (not `policy`),
it takes the newest `pull_request` run, as `qa mergegate` does. The head
commit is evaluated if:

- every listed workflow has such a run and all of them have completed,
- one of these runs has completed with a conclusion other than `success`,
  such as `failure`, `cancelled` or `timed_out`, or
- the newest `merge-gate` check run of the head commit is completed
  without the conclusion `failure`. A new run of a required workflow, for
  example a re-run or the runs after reopening the pull request, makes
  the gate pending; skipping would keep the earlier result.

Otherwise the job logs the workflows it waits for and selects nothing. If
the pre-check fails, for example on an API error or because the sparse
checkout failed, the head commit is evaluated. The pre-check only decides when to evaluate; `qa mergegate`
decides the result. `workflow_dispatch` and the `Policy` run after a
review always evaluate.

The job `evaluate` runs once per head commit in the environment
`ci-controller`. It looks up the open pull requests into `main` with the
head commit again. With none, it ends without a check run. With several,
it completes `merge-gate` with the conclusion `failure` and the title
`ambiguous pull request`, as `policy.yml` does; all but one of them must
be closed. With exactly one, it checks out `main`, reads the workflow
runs of the head commit, the jobs of every run started by
`pull_request` and the check runs named `policy`, and evaluates them with
`qa mergegate` built from the `main` checkout. The head commit is not
fetched.

An evaluation updates the newest check run `merge-gate` of
`ci-controller-mihi` on the head commit. GitHub does not reopen a
completed check run (on 2026-12-31 every evaluation reported that the
check run could not be reopened), but it accepts a new conclusion and
output for one. Therefore:

- If there is no such check run, the evaluation creates one
  (`in_progress`) before it evaluates.
- If the newest check run is not completed, the evaluation keeps it
  `in_progress` while the result is pending and completes it with a
  success or failure.
- If the newest check run is completed, a success or failure updates it
  in place with the new conclusion and output. A pending result creates
  a new check run `in_progress` next to it; GitHub and the pre-check use
  the newest one.

A head commit therefore usually has one check run `merge-gate`, and
another one after each change from a completed result back to pending,
for example after a re-run of a required workflow. The response must
confirm the state set. If the evaluator fails or is cancelled after the
check run was found or created, the check run in use, or else the newest
one found, is completed with the conclusion `failure` and the title
`evaluator error` or `evaluator cancelled`; a head commit with several
open pull requests gets the conclusion `failure` with the title
`ambiguous pull request` in the same way.

Updating a completed check run is not guaranteed to succeed. If it fails
or the response does not report the state set, the evaluation creates a
new completed check run with the same conclusion and output, and checks
that the response reports that status and conclusion and names
`ci-controller-mihi`. The same fallback applies to `evaluator error`,
`evaluator cancelled` and `ambiguous pull request`. A new check run is the
newest one, so an earlier success cannot remain the newest result,
unless both the update and the fallback creation fail; the job then fails
and the old result stays until the next evaluation.

A completed result stays visible on the head commit until the next
evaluation finishes: if `merge-gate` is completed with `success` and a
required workflow of the same head commit is then re-run, `merge-gate`
keeps reporting `success` until the evaluation after the next completed
workflow run sets it to pending (a new check run `in_progress`) or to a
new conclusion. This window is acceptable for two reasons. A new head
commit never inherits the check: its check run `merge-gate` is created by
its own evaluation, and the required checks are strict, so a pull request
cannot merge with a result of another commit. And the evaluation runs
after every completed run of a required workflow whose result may change
the gate: the pre-check evaluates whenever the newest check run is
completed without `failure` (see above). The window therefore ends with
the evaluation after the next completed run of a required workflow, at
the latest after the re-run itself has completed and been evaluated, and
a merge in this window uses a result that the re-run had not yet
changed. Evaluations of the same head commit run one
after another: a running evaluation is not cancelled, and a newer waiting
run replaces an older waiting one.

## Ruleset drift

`.github/policy/ruleset.json` holds the desired state of the ruleset of
`main`, in the field `version_id` the approved version of the ruleset and in
the field `updated_at` the `updated_at` of the approved ruleset as returned
by `repos/{owner}/{repo}/rulesets/{id}`. `policy-drift.yml` fetches the
live ruleset from that endpoint daily at 05:17 UTC and on manual dispatch,
and `qa ruleset` compares it with `ruleset.json`. The job does not fetch
the version history (`repos/{owner}/{repo}/rulesets/{id}/history`): the
token of `ci-controller-mihi` with administration read can read the
ruleset, but the history endpoint answers with HTTP 403. GitHub sets a new
`updated_at` with every change of the ruleset, including a change of the
bypass actors. This was checked on 2026-12-15 in a scratch repository:
adding a bypass actor, changing only its `bypass_mode` and removing it
each set a new `updated_at` and a new version; a PUT with an unchanged
body set neither. The run fails and lists the differences when:

- the `updated_at` of the live ruleset denotes another instant than the
  recorded `updated_at`, earlier or later, reported as `ruleset updated_at
  <time> differs from the recorded <recorded time>`, or is missing or not a
  valid RFC 3339 time, reported as `ruleset updated_at missing or invalid`.
  Both values come from the same endpoint; there is no tolerance;
- the name, target, enforcement, conditions or bypass actors differ;
- a rule type is missing, unexpected or duplicated;
- a parameter named in `ruleset.json` has another value;
- a required check is missing, unexpected or duplicated, or is bound to
  another `integration_id`.

With the option `-history` and the history fetched with the owner token,
`qa ruleset` also checks the version history. This is part of the owner
procedure in Recording an approved ruleset change. The run then also fails
when:

- the history contains a version newer than `version_id`, that is a version
  with a greater `version_id` or listed before the recorded one. Each such
  version is reported as `ruleset changed since version <recorded>
  (version <version> by <actor type> <actor id> at <time>)`;
- the `updated_at` of the live ruleset is more than one second later than
  the `updated_at` of the recorded version in the history, reported as
  `ruleset updated at <time> after recorded version <version>`. The live
  ruleset's `updated_at` lies a fraction of a second before that of its
  history entry; the tolerance of one second absorbs such an offset.

The run fails with exit status 2 when:

- `ruleset.json` records a `version_id` but no `updated_at` and the option
  `-history` is missing, or `-history` is given and `ruleset.json` records
  no `version_id`;
- the recorded `updated_at` is not a valid RFC 3339 time;
- the history is empty or is not a valid JSON array;
- an entry of the history has no `version_id`, or an `updated_at` that is
  not a valid RFC 3339 time;
- `version_id` or `updated_at` does not strictly decrease along the
  history;
- the history does not contain the recorded `version_id`.

The step summary then states the exit status and refers to the log of the
step. Fields and parameters that `ruleset.json` does not mention are
ignored; `version_id` and `updated_at` are not compared with the ruleset
body.

GitHub omits the field `bypass_actors` for a token that cannot edit the
ruleset, which applies to the token of `ci-controller-mihi` with
administration read. Every change of the bypass actors sets a new
`updated_at` and creates a new version of the ruleset. If the live ruleset
has no `bypass_actors` field and the `updated_at` check passes, the missing
field is therefore not drift. If there are no other differences, the run
passes and prints the informational line `bypass_actors not readable with
this token; covered by the updated_at check`. With `-history`, the history
check must pass as well and the line ends in `covered by the updated_at and
version checks`. If the field is missing and no such check was run or one
reported a difference, or if the response is not a ruleset, `bypass_actors
missing` is reported as drift. A field with the value `null` is always
drift.

### Recording an approved ruleset change

Every approved change of the ruleset needs a pull request that updates
`ruleset.json`, including `version_id` and `updated_at`. Until that pull
request merges, the drift check reports the change. The `updated_at` check
and the version check only confirm that the ruleset has not changed since
the recorded version; the owner check in step 2 confirms that the recorded
version itself, including its bypass actors, matches `ruleset.json`. After
the change, the repository owner, in the root of a checkout of the pull
request branch:

1. Fetches the ruleset and its history with the owner token, which can
   read `bypass_actors`, and reads the new version:

   ```sh
   tmp=$(mktemp -d)
   gh api repos/jobrunner/geotiff/rulesets/28297351 > "$tmp/ruleset.json"
   gh api --paginate --slurp repos/jobrunner/geotiff/rulesets/28297351/history \
     | jq 'add // []' > "$tmp/history.json"
   jq '.[0].version_id' "$tmp/history.json"
   jq -r '.updated_at' "$tmp/ruleset.json"
   ```

2. Updates `.github/policy/ruleset.json`, sets `version_id` to that
   version from the history and `updated_at` to the `updated_at` of the
   ruleset endpoint, not that of the history entry, and runs the check
   against the owner fetch:

   ```sh
   go -C tools/qa run . ruleset -want "$PWD/.github/policy/ruleset.json" \
     -got "$tmp/ruleset.json" -history "$tmp/history.json"
   ```

   The output must be `ruleset matches` without the informational line,
   because the owner token returns `bypass_actors`.
3. Refreshes the snapshot of `TestShippedRuleset`:

   ```sh
   jq -c . "$tmp/ruleset.json" > tools/qa/testdata/ruleset/shipped/live.json
   jq . "$tmp/history.json" > tools/qa/testdata/ruleset/shipped/history.json
   ```

   and adapts `TestShippedRuleset` in `tools/qa/ruleset_test.go` if the
   required checks changed. The fixtures directly in
   `tools/qa/testdata/ruleset` are frozen test inputs and are not refreshed.
4. Opens the pull request and states the command of step 2 and its output
   in the description. The pull request changes a control surface and
   needs an approval.

GitHub disables scheduled workflows of a public repository after 60 days
without repository activity. The drift check then stops without a failing
run. Enable the workflow again on the Actions tab, or start it manually with
`workflow_dispatch`, after a period without commits.

## Differential testing

The committed reference fixtures come from GDAL, PROJ and LERC, never
from the Go code under test. `scripts/regen.sh` regenerates all of them
in the reference environment that `.github/quality/reference-env.txt`
pins by image digest, and records the tool versions it finds in
`versions.json`. `qa differential` compares that output with the
checkout and writes the gate report `differential`
(`docs/qa-report-schema.md`). `scripts/regen.sh`, `reference-env.txt`
and `tools/qa` name this requirement CI-004.

The job `differential` of `ci.yml` runs the comparison for every pull
request and every push; `.github/policy/required-checks.txt` lists it
as a required check. Its job container is the
image of `reference-env.txt`, named by the same digest (the tripwire
`TestReferenceEnvPinned` in `tools/qa` fails otherwise).
`scripts/reference-env-setup.sh` completes the image with the pinned
packages, pylerc and the upstream archives of the CCITT corpus, with the
same commands that `scripts/reference-env.sh` runs locally, so the job
needs no nested container. The job has no secrets and reads the
repository contents only. It builds `qa`, runs
`scripts/regen.sh --offline "$RUNNER_TEMP/regen"` and then `qa differential`, also
when the regeneration failed, so that a missing tool or reference file
ends as an infrastructure error and never as a pass. After a failure it
uploads the regenerated corpora, `versions.json` and the report as the
artifact `differential-regen`, kept for 7 days; the gate report
`qa-report-differential` is uploaded last, in every case. The generators
and the evaluator come from the pull request: changing them, a fixture or
`differential.txt` needs an approval ([Approval path](#approval-path)).

The image has no git, so the job checks out a GitHub tarball of the
commit. A tarball honours the attributes `export-ignore` and
`export-subst`, a git checkout does not, so such an attribute could hide a
fixture from the comparison or change its content. The tarball tree must
therefore equal the git tree. The authoritative check is the job
`differential (tree)`, a required check of its own, which `differential`
also needs: it rejects both attributes in every `.gitattributes` and
compares `git archive` of the commit with its git checkout. `differential`
repeats the attribute check on the tarball before the regeneration as
defence in depth only, since it cannot see a `.gitattributes` that
excludes itself with `export-ignore`. Both checks fail when `grep` reports
an error, not only on a match. Every `.gitattributes` is a control surface
of the kind `policy`.

Network access differs between CI and a local run. Locally,
`scripts/reference-env.sh` runs the generators with `--network none`. A job
container cannot drop its network, so the job downloads only in the setup
step, where the package versions, the pylerc hashes and the checksums of
the CCITT archives are verified, and then runs `scripts/regen.sh
--offline`: `internal/ccitt/testdata/gen.sh` then fails with exit status 2
instead of downloading an archive that is missing from
`GEOTIFF_DL_CACHE`. No other generator downloads anything. Nothing stops
a generator of a pull request from opening a connection of its own in CI;
a change of a generator needs an approval.

Locally:

```sh
scripts/reference-env.sh scripts/regen.sh .regen
go -C tools/qa run . differential -want "$PWD" -got "$PWD/.regen" \
    -config "$PWD/.github/quality/differential.txt" \
    -versions "$PWD/.regen/versions.json" \
    -expect-env "$PWD/.github/quality/reference-env.txt"
```

- A version of GDAL, PROJ, Python, pylerc or libtiff in `versions.json`
  that is missing or differs from `reference-env.txt`, and a reference
  file that the regeneration did not write, are infrastructure errors
  (exit status 2). The references are then not compared.
- The manifests (`testdata/gdal/manifest.json`,
  `lerc/testdata/gen/cases.json`, `lerc/testdata/esri/expected.json`,
  `internal/ccitt/testdata/manifest.json`) are compared field by field,
  with the cases keyed by their file. `crs/testdata/reference.csv` is
  compared per point with the tolerances below. Every other regenerated
  file must equal the committed one byte for byte. A difference fails the
  gate with the category `code`.
- Every committed fixture must either be written by the regeneration or
  be named, with its SHA-256, by an `unreferenced` line of
  `.github/quality/differential.txt`. Otherwise the gate fails: with
  `not_regenerated` and the category `code` for a file in a directory
  that `scripts/regen.sh` writes, and with `unreferenced_fixture` and the
  category `policy` elsewhere; that finding gives the hash for the line. A listed fixture whose content differs from the
  hash is a `reference_mismatch` with the category `code`. A line whose
  path is no longer such a fixture, because the file is gone or is now
  regenerated, is reported as `stale_unreferenced` and does not block.
  Adding a fixture needs no approval ([Fixtures](#fixtures)), so this
  rule keeps a fixture that no reference tool produced out of the
  repository. Lines name exact paths, never globs, so that a listed
  directory cannot admit later files.
- A fixture is a file below a directory named `testdata`, anywhere in
  the checkout except in `.git` at its top, in the nested module
  `tools/qa` and in the regeneration output when it lies inside the
  checkout. Other dot directories, such as `.github`, are scanned. The list of excluded modules is fixed
  in `tools/qa`; a `go.mod` elsewhere does not narrow the scope, so
  `examples/pointserver` is in scope. The ten generator sources and
  READMEs inside testdata directories and `testdata/external.sha256`, the
  checksum list of the external corpus, are not fixtures; `tools/qa` lists
  them by exact path, so a new one needs a change of the evaluator.
  Nor is a fuzz corpus entry: a file `<dir>/testdata/fuzz/<FuzzName>/<file>`
  whose `<dir>` holds no `testdata` directory and whose content starts
  with `go test fuzz v1`. It carries no expected value, so a fix may add
  a reproducer freely, while changing or deleting one still needs an
  approval ([Fixtures](#fixtures)).
- An entry that is not a regular file, such as a symbolic link, is an
  error with the category `infrastructure`: anywhere in the regeneration
  output, and in the checkout wherever its path has a `testdata`
  directory. Links are never followed.

`differential.txt` holds one entry per line, each with a reason after
`#`:

```text
tolerance <domain> <metric> <value> # <reason>
unreferenced <path> sha256:<64 lowercase hex digits> # <reason>
```

The known tolerances are `crs projected_m` (metres) and
`crs geographic_deg` (degrees), which `qa differential` applies to
`reference.csv`: `projected_m` to the forward result (`x`, `y`) of a
projected CRS, `geographic_deg` to that of a geographic CRS and to the
inverse (`ilon`, `ilat`) of every CRS, which is PROJ's inverse and not a
round trip through the Go code. `crs roundtrip_deg` (degrees) is the
tolerance of that round trip in the tests of the library, and
`jpeg max_sample_delta`, `webp max_sample_delta` and `lerc max_error` are
those of the lossy codecs. The tests of the library read the tolerances
from the same file and fail when a line they need is missing:

| Tolerance | Test | Meaning |
|---|---|---|
| `crs projected_m` | `TestReferencePROJ` (`crs`) | Distance in metres between a projected forward result and PROJ. |
| `crs geographic_deg` | `TestReferencePROJ` (`crs`) | Distance in degrees between a geographic forward result, or any inverse result, and PROJ; a longitude difference counts with the cosine of the latitude. |
| `crs roundtrip_deg` | `TestRoundTrip` (`crs`) | Largest difference in degrees of a forward and inverse transformation with a Helmert datum shift. |
| `jpeg max_sample_delta`, `webp max_sample_delta` | `TestGDALConformance` | Largest absolute difference of an 8-bit sample from the decoding of GDAL. |
| `lerc max_error` | `TestReferenceBlobs` (`lerc`) | Largest error of a lossy sample from the original value, as a multiple of the `maxZError` of its case; the rounding of the cast to the sample type is added. |

The limit of 0.1 on the mean absolute sample difference of the lossy
codecs in `conformance_test.go` is not yet in `differential.txt`: the
evaluator knows no such metric, so moving it needs two pull requests, the
evaluator first and then the file (a planned follow-up).

An unknown key,
domain or metric, a glob character or an unclean path, a repeated entry,
or an entry without a reason, is an error. The file is a quality file:
widening or adding a tolerance, adding an `unreferenced` line and changing
its hash need an approval, narrowing or removing one does not
([Quality files](#quality-files)).

### External corpus

The scheduled workflow `differential.yml` checks the library against two
larger corpora that no pull request runs: the external corpus and the
extended corpus. It runs weekly on Sunday at 02:00 UTC and by hand
(`workflow_dispatch`), in the same reference image and with the same setup
script as the job `differential`, without secrets and with read access to
the contents only.

- `testdata/fetch.sh` downloads the external corpus into
  `testdata/external`: the TIFF files (`.tif` and `.tiff` in any case) of
  three GDAL autotest directories
  at the commit `GDAL_AUTOTEST_COMMIT` in the script, the libtiff test
  images and eleven OSGeo GeoTIFF samples. Every file must match its
  SHA-256 in `testdata/external.sha256`; a differing file, a TIFF file
  that the list does not name and a failed download fail the script. HTTP
  429, a 5xx status and a network error are retried three times with
  exponential backoff; a checksum mismatch is never retried.
  `TestExternalCorpus` compares every file with `gdalinfo -checksum`.
- `testdata/gen.py --extended --seed N` writes the extended corpus: 48
  random variants of data type, band count, size, byte order, lossless
  compression, predictor, tiling, BigTIFF and overviews. The seed chooses
  the variants through the integer hash of the generator, so a seed gives
  the same files and references in the same environment. The pixel hashes
  of the image and of its first overview come from GDAL's decoding, never
  from the Go code. The seed is the run id, or the input `seed` of a
  manual run, a decimal number below 10^18 that the workflow validates.
  `TestExtendedCorpus` compares the library with the manifest.
- Both tests run with `GEOTIFF_REQUIRE_EXTERNAL=1`. A missing `gdalinfo`,
  a missing corpus, a file of `external.sha256` that is missing, a run in
  which no external file matches GDAL and a missing extended corpus then
  fail the tests instead of skipping them. Each difference from the
  reference is one deviation line with the input file, the field and the
  GDAL and library values; each of these infrastructure problems is an
  infrastructure line instead.
- Every file of the external corpus has one outcome: `identical`, `lossy`
  (JPEG data, not compared), `unsupported` or `skip:<reason>` with the
  reason `gdal_failed`, `gdal_error`, `too_large` or `timeout` (of GDAL).
  Corpus and environment are pinned, so the outcomes are fixed:
  `testdata/external.expected` lists them, and any file in another
  outcome, missing or not listed is an infrastructure line. Without this
  list, files could move from `identical` into a skip bucket unnoticed.
  The test logs the outcome of every file that is not identical. The
  list is a control surface of the kind `policy`; a change needs an
  approval. Comparing the lossy files with GDAL within the JPEG tolerance
  is a planned follow-up.
- `qa differential -mode external` evaluates the test events and writes
  the gate report `differential` with the mode `external`
  (`docs/qa-report-schema.md`). A deviation fails the gate with the
  category `code`; a run whose only findings are infrastructure lines
  fails with the category `infrastructure`. A tool version that differs from `reference-env.txt`,
  a skipped or missing test, a run that was cut short or did not build,
  and an extended corpus whose seed differs from that of the run are
  infrastructure errors, never a pass. The step runs also after a failed
  earlier step. `qa` is built before any step that reads a workflow input
  or the corpora, the validation of the seed included. When a step before
  the tests failed, the tests did not run, and the step writes a report
  with the status `error` and the category `infrastructure` whose item
  names the id of the first failed step: through
  `qa differential -mode external -not-run <step>`, or in the shell when
  `qa` itself was not built. Such a report carries no data of the run.
- Findings of scheduled runs that may show how a hostile input breaks the
  library are never public (G5, as for [Fuzzing](#fuzzing)): a panic, the
  timeout of `go test`, any other failed test and an error of the library
  on an input (`open`, `read`, `decode`). The gate report, the output of
  `qa` and the job log name such a finding only as `finding-1`,
  `finding-2` with its reason (`test_panicked`, `test_timed_out`,
  `test_failed`, `library_error`), without a file name, message or stack,
  and the report has the category `security`. Even the name of a public
  corpus file is left out, since it tells which hostile input breaks the
  library. `qa` writes the details to `findings.json` in a private
  directory and copies the inputs there. Crash text (`panic:`, `fatal
  error:`, `test timed out`, `SIGQUIT`, `Test killed`, a goroutine dump)
  anywhere in the test events is such a finding, also after a deviation
  line, in a test without a final event and in the output of the
  package. Since `go test` files the panic of a subtest under its parent,
  crash text anywhere in the run makes every deviation of the run
  private; sealing more than needed is accepted.
  For the extended corpus the file names protect little: it is
  reproducible from the seed, which the report publishes, so hiding them
  mainly keeps the external corpus findings out of view. An `outcome_changed` finding is
  public by design, also when a file becomes `unsupported` and the log
  shows the graceful error text of the library: an error the library
  returns is no crash, and the outcome list must stay reviewable.
- `qa` writes the file `plain-ok` only when every finding is a wrong value
  against GDAL or an infrastructure finding, and never after an
  evaluation error. Without it, the step "Seal the output that must stay
  private" moves the test events and the private directory out of the
  plain artifact, removes the copied inputs, and encrypts them with
  `scripts/seal.sh`, the scheme of the fuzz crash bundles, to
  `.github/quality/fuzz-recipient.pem`; the script checks the pinned
  fingerprint as `scripts/fuzz-run.sh` does. The files are removed before
  the encryption, and the plain artifact is uploaded only after the step
  succeeded, so a failed encryption loses them but never publishes them.
  When there are no test events, no copied inputs and no private output,
  as after a failure before the tests, there is nothing to seal and the
  step does nothing; as soon as one of them exists, a failure to seal
  fails the step.
- Every step has a time limit of its own, and the limits add up to 109
  minutes, below the 120 of the job: the setup up to 10 minutes, the
  fetch and the generation 10 each, the tests 35 with `go test -timeout
  30m`, the evaluation, the seal step and each upload 5. A slow step
  thus fails only itself, and the seal and upload steps still run, which
  a job timeout would skip. Within the tests, opening a file and decoding
  a file GDAL reports errors for are bounded per file by 2 minutes; a
  longer run is a private `library_error`.
- After a failure, the artifact `differential-external`, kept for 7 days,
  holds `versions.json`, the manifest of the extended corpus with the
  seed and the expected values, the report and, with `plain-ok`, the test
  events and the input files of the mismatches. The sealed bundle is the
  artifact `differential-external-sealed`, also kept for 7 days. The gate
  report `qa-report-differential` is uploaded last, in every case.

The GDAL commit and the checksums change only in a pull request of their
own: set `GDAL_AUTOTEST_COMMIT` and replace the list with the output of
`sh testdata/fetch.sh --dir "$(mktemp -d)/external" --print-sums`, which
lists the GDAL files through the GitHub API at that commit and verifies
every download against its git blob id. Then regenerate
`testdata/external.expected` as `CONTRIBUTING.md` (External corpus)
describes. `testdata/external.sha256` and `testdata/fetch.sh` both lie
under the control surface `fixtures testdata/**`, the scripts that use
them under `script`, and `testdata/external.expected` is of the kind
`policy`, so the change needs an approval
([Approval path](#approval-path)). `CONTRIBUTING.md` (External
corpus) describes a local run.

Floating-point LERC cases of the extended corpus are always
little-endian. For a big-endian file, GDAL 3.13.2 passes the byte-swapped
samples to the LERC encoder, which stores every swapped value that reads
as NaN as masked, and then decodes such a sample as a byte-swapped NaN,
a denormal; the library decodes it as NaN. GDAL's decoding is no
reference for these samples.

## Fuzzing

Fuzz targets are discovered, not listed. `scripts/fuzz-targets.sh` asks
`go test -list` for the fuzz targets of every package outside `tools/`,
and `make fuzz` and the fuzz jobs of `ci.yml` and `fuzz.yml` run the
targets it lists. A new target therefore runs without a change to the
Makefile or a workflow. The workflow comments refer to this requirement as
CI-006.

| Run | Workflow | Time per target |
|---|---|---|
| Pull request and push | `ci.yml`: one job `fuzz (<package> <target>)` per target | 30 seconds |
| Nightly, 03:30 UTC | `fuzz.yml` | 20 minutes |
| Weekly, Saturday 04:00 UTC | `fuzz.yml` | 3 hours, job timeout 240 minutes |
| Manual | `fuzz.yml` with the input `fuzztime` | at most 210 minutes |

The budgets are start values and are adjusted after four weeks of
measured run times and findings: the pull request budget in the fuzz
step of the job `fuzz-run` in `ci.yml`, the others in
`scripts/fuzz-budget.sh` and the schedule of `fuzz.yml`. The required check `fuzz (smoke)` is the
aggregate job of `ci.yml`: it passes only when the discovery found at
least one target and every per-target job passed
(`scripts/gate-result.sh`). `.github/policy/required-checks.txt` names
this job, so the check name did not change with the matrix. Every fuzz
job writes the gate report `fuzz` (`docs/qa-report-schema.md`): a crash
has the category `security`, a run that timed out, was cancelled or did
not build the category `infrastructure`.

`TestNoPanicOnSeedCorpus` in `panic_test.go` runs on every test run
without `-fuzz`. It takes the seed files of the fuzz targets below
`testdata/gdal`, `lerc/testdata` and `internal/ccitt/testdata` and routes
each to its decoder by extension: TIFF files (`.tif`, `.tiff`) through
`Open`, a window read, samples and the overview reads, LERC blobs
(`.lerc2`) through package `lerc`, and raw CCITT streams
(`.ccitt_group3`, `.ccitt_group4`) through `internal/ccitt` in every
mode. Other files, such as generators and manifests, are skipped. The
byte slice and string values of the committed corpora below
`testdata/fuzz` of all packages go to `Open` when they start with a TIFF
header and to `lerc` when they start with a LERC signature; other values
are arguments that only their own target can use. On 2027-01-02 the test
ran 355 TIFF files, all of which `Open` accepts, 509 LERC blobs and 6
CCITT streams; none of the 6 corpus values matched a signature. A panic
fails the test, and each input has the deadline and the watchdog of the
fuzz targets, so a hang fails as well. A floor per seed directory, on
the corpus files and on the TIFF files that `Open` accepts keeps an
emptied or renamed directory from passing. Each input logs its name
before it runs, so that the output of `go test -v` or `-json` names the
inputs in progress when a panic in a goroutine of the library ends the
process.

One failure of `go test -fuzz` is no finding: the deadline race of the
fuzz engine of Go 1.26. `internal/fuzz/fuzz.go:107` derives the context
of the engine with the deadline of `-fuzztime`, and `:112` derives the
context of the workers from it. When the deadline passes, `:228` stops
the engine with the error of the parent context, and `:129` ignores that
error only when it equals the error of the child context. Since
`context.go:561-571` closes the done channel of the parent before it
cancels the children, the child context can still report no error in
that window; `testing/fuzz.go:371` then fails the target with
`context deadline exceeded`, although no input failed. Without a rule,
about one run in 40 to 100 of the 30-second smoke jobs turned the
required check `fuzz (smoke)` red with a false `security` finding.
`scripts/fuzz-run.sh` (function `engine_deadline`) and `qa fuzz`
(function `engineDeadline`) recognise this outcome only when all of the
following hold:

- `go test` exited with status 1;
- the log holds exactly one line containing `--- FAIL`, namely
  `--- FAIL: <target> (<d>s)`, and the next non-blank line is exactly
  `    context deadline exceeded`;
- after that line follow only blank lines, `FAIL`, `exit status 1` and
  the closing line `FAIL<TAB><package><TAB><d>s` of `go test`;
- no line of the log contains `Failing input written`,
  `failure while testing seed corpus entry`, `panic`, `fatal error`,
  `test timed out`, `SIGQUIT`, `Test killed`, `goroutine `,
  `hung or terminated` or `minimizing` (in any case);
- the run left no new untracked file in the corpus directory of the
  target, and the script could list them: `crash-ids` is `none`. When the
  listing fails, the script writes `unknown` to `crash-ids` and
  `reproducers=unknown` to the summary, and `qa fuzz` treats `unknown`,
  a missing `crash-ids` and a run without `-ids` as a run that may have
  left new inputs;
- the elapsed time `<d>` is at least the fuzz time less one second.

Such a run is `ok`: the script prints the summary with
`note=engine_deadline`, exits with status 0 and writes no bundle, and
the gate report has the status `passed` with the item `engine_deadline`,
which carries no data of the log. Any other failure is evaluated as
before. The log itself is never printed (G5).

The inputs that the fuzzer generates live in `GOCACHE`. `fuzz.yml` keeps
them per target in the Actions cache, which only speeds up later runs.
The Actions cache of a public repository is readable by the workflows of
fork pull requests, so it holds the inputs of passing runs only, and no
fuzz job lets `setup-go` cache `GOCACHE`. A residual risk remains:
restoring a cache extracts an archive that can write to any path of the
workspace, so whoever can write to the cache scope of `main` or of the
branch of a run can alter what that run executes.
The regression inputs are the files committed under
`<package>/testdata/fuzz/<target>/`: `go test` runs them as seed corpus in
every test run, also without `-fuzz`. They are of kind `fixtures`, so
adding one needs no approval, while changing or deleting one yields
`fixture_changed` and needs an approval (`TestFuzzCorpusIsFixture` in
`tools/qa`). Losing the cache never loses a reproducer.

A target that reads through a context gives each input a deadline of 5
seconds and fails when the deadline expired, so that a hang does not pass
as a read error. A watchdog ends the test process with a panic after 20
seconds, also when `go test` runs the committed inputs without `-fuzz`.
While fuzzing, the engine itself stops a worker that hangs for about ten
seconds and records the input.

A residual risk remains at the end of a run: `go test -fuzz` can fail
with only `context deadline exceeded` when `-fuzztime` expires while a
worker is busy, without a failing input. Local runs ended this way once
for `FuzzWindow` after 10 minutes, with a steady execution rate until the
end, and once for `FuzzLZW`, which uses no context, after 30 seconds;
both passed when repeated. Such a run is reported as a failure of
category `security` without a reproducer; whoever triages it repeats the
run of that target before treating it as a finding.

### Crash bundles

A crashing input can be security relevant, and the artifacts and logs of
a workflow run in a public repository can be read by any signed-in GitHub
user. No fuzz job therefore publishes an input or the output of
`go test -fuzz`, in the pull request jobs of `ci.yml` as in `fuzz.yml`:

- `scripts/fuzz-run.sh` writes the output of `go test` to a file and
  prints only the command and one summary line:

  ```text
  fuzz <package> <target>: outcome=<ok|crash|infrastructure> reproducers=<crash-1,...|none|unknown> artifact=<name|none> bundle=<encrypted|none|failed>[ note=engine_deadline]
  ```

  A minimised crashing input is a few bytes, so even its SHA-256, and the
  file name that `go test` derives from its hash, could be reversed. The
  job log, the output of `qa fuzz` and the gate report therefore name a
  new input only by an opaque identifier of the run, `crash-1`, `crash-2`
  in the order of the log, and never quote the failure message.
- After a failed run, the script packs the new reproducers (at
  `<package>/testdata/fuzz/<target>/<hash>`), the full output of
  `go test` and `manifest.json` (target, package, commit, Go version,
  fuzz time, exit status, outcome, and the identifier, path and SHA-256
  of each reproducer) into one tar and
  encrypts it with CMS (AES-256-GCM) to the certificate
  `.github/quality/fuzz-recipient.pem`. Only the encrypted `crash.cms` is
  uploaded, as the artifact `fuzz-crash-<package>-<target>`, kept for 7
  days. `TestFuzzWorkflows` in `tools/qa` fails when a fuzz job uploads
  anything else besides its gate report, or when it or
  `scripts/fuzz-run.sh` could print the log or a reproducer path.
- If the encryption fails, the script removes the plain tar, prints the
  summary with `bundle=failed` and exits with status 2. The gate report
  then carries the item `bundle_failed` next to the crash: the
  reproducer and the log are lost, and the target has to be fuzzed again
  to recover them.
- The certificate is a control surface of kind `policy`, and
  `scripts/fuzz-run.sh` and `scripts/seal.sh` (kind `script`, the latter
  for the sealed output of `differential.yml`) pin its SHA-256 fingerprint
  in the constant `recipient_sha256`; changing either needs an approval. A
  key rotation replaces the certificate file and both constants in
  the same pull request (`TestFuzzWorkflows` checks that they match). The
  private key stays with its holder, outside the repository. A missing,
  invalid, expired or other certificate stops the job before `go test`
  runs, and the gate report has the category `infrastructure`.
- The script also writes the identifiers of the summary to `crash-ids`,
  which `qa fuzz -ids` takes over, so that the gate report and the
  manifest number the inputs alike.

The holder of the private key decrypts a bundle with:

```sh
gh run download RUN_ID --name fuzz-crash-<package>-<target>
openssl cms -decrypt -binary -inform DER -inkey <key> -in crash.cms | tar -x
```

The author of a pull request whose smoke job crashes reproduces the crash
locally with `make fuzz` or the command in the gate report. In the pull
request jobs this log hygiene only prevents accidents: the jobs run
`scripts/fuzz-run.sh` and the tests of the pull request, which its author
controls, and such a change is a control surface change that needs an
approval.

When a target crashes:

1. The job fails and uploads the encrypted bundle. The workflow opens no
   issue and posts no comment. The triage follows privately as a draft
   security advisory (CI-011); until then the failed run is the only
   signal.
2. To reproduce it, the holder of the key looks up the identifier of the
   gate report in `manifest.json`, copies that reproducer from the bundle
   to its path in a checkout and runs
   `go test -run='^<target>$' ./<package>`.
3. The pull request with the fix commits the reproducer at that path, so
   that it stays a regression test. A fix without the reproducer is
   incomplete.

## Architecture rules

`qa imports` checks the imports of the library against
`.github/quality/imports.txt`, a file of kind `quality`. Its input is the
output of `go list -json ./...` of the root module; the nested module
`tools/qa` is not part of it. The file has four kinds of lines, each
with a reason after `#`:

| Line | Meaning |
|---|---|
| `allow <from> -> <to>` | Packages matching `<from>` may import packages of the module matching `<to>`. |
| `deny-import <pkg> <import> [except <pkg>...]` | Packages matching `<pkg>`, except those matching an `except` pattern, must not import a path matching `<import>`, such as `unsafe`, `C` or `os/exec`. |
| `deny-cgo` | No package may have cgo files or import `C`. |
| `deny-native` | No package may have assembly, C, C++, Objective-C, Fortran, header, SWIG or object (`.syso`) files. |

Packages are named relative to the module root, `.` for the root
package. A pattern is matched segment by segment; `*` matches within one
segment, `**` stands for any number of segments, and `cmd/**` matches the
packages below `cmd`. `.` matches only the root package, and `**`
matches every package including the root. Every import of another
package of the module needs an `allow` line; a new package without rules
therefore fails as soon as it imports another package of the module, and
one without such imports yields nothing. The rules cover the imports of
the non-test files only: tests may import freely, for example `os/exec`
to run a reference tool. `go list` lists the files of the current
`GOOS`, `GOARCH` and build tags. The Go files it excludes, such as
`crs_plan9.go` on Linux, a file with `//go:build cgo` under
`CGO_ENABLED=0` or one with `//go:build ignore`, appear as ignored files:
`qa imports` parses their imports and applies `deny-import` and
`deny-cgo` to them whatever their build constraints, and `deny-native`
covers ignored native files as well. The `allow` lines and the check
for unlisted targets apply to the ignored files too, except to a file
whose constraint is exactly `//go:build ignore`, such as a generator
that is never part of the package. An import of a path inside the module that is
not a listed package, such as a directory below `testdata` or one whose
name starts with `_`, is a finding of its own. An `allow` or
`deny-import` line that matches no listed package is reported as stale
but does not fail the gate.

The rules cover the direct imports of the packages of the module, not
the code of their dependencies. Two ways of changing that code need an
approval: a file below `vendor/`, which the go command builds instead of
the module cache once `vendor/modules.txt` exists, is a `build` control
surface, and an added or changed `replace` directive in any `go.mod`,
including that of a nested module, is an `exception_added`
([Exception markers](#exception-markers)). Adding a plain `require`
line needs no approval; it is covered only by dependency review and by
the import rules of the module packages that import the new
dependency. A call that starts a process
without importing `os/exec`, such as `os.StartProcess`, cannot be
expressed as an import rule.

The findings are `import_not_allowed`, `import_denied`,
`import_target_unlisted`, `cgo_forbidden`, `native_code_forbidden` and
`stale_rule` in the report `architecture`
([Gate report schema](qa-report-schema.md)).

### Job architecture

The job `architecture` of `ci.yml` runs `CGO_ENABLED=0 go build ./...`
and `CGO_ENABLED=0 go test -short ./...`, so the module builds and tests
without a C toolchain. It then joins the output of one list with cgo for
the host, `CGO_ENABLED=1 go list -json ./...`, with three lists without
cgo, `CGO_ENABLED=0 go list -json ./...` for `GOOS` set to `linux`,
`windows` and `darwin`, and checks the result with `qa imports`. The
four lists include files that a single build would exclude; `qa imports`
checks the excluded files as well, so the joined list is a second line
of defence. The import step also runs after a failed build or test, and
the job uploads the report `qa-report-architecture` as its last step in
every case. The job has read access to the contents only and no
secrets. `make architecture` runs the same commands locally and writes
the list to `packages.json`.

The rules in `.github/quality/imports.txt` allow exactly the internal
edges of the module: the root package imports `codec`, `crs` and
`source`; `codec` imports `internal/ccitt` and `lerc`; `tile` imports the
root package and `crs`; the programs below `cmd` import the root package
and `source`, and those below `examples` the root package and `tile`.
`deny-cgo` and `deny-native` apply to the whole module; a separate
`deny-import ** C` would repeat `deny-cgo` and is left out. `unsafe`,
`runtime/cgo`, `plugin`, `os/exec` and `golang.org/x/sys/**` are denied
in every package, the programs included, since none of them needs
direct memory access, cgo, code loaded at run time, a process or a
system call. `syscall` is denied everywhere except in
`examples/pointserver`, which needs `syscall.SIGTERM` for its signal
handling; the standard library names that signal only there. The
exceptions cover the current needs only: a further one adds an `except`
pattern, which relaxes the gate and needs an approval.

`go list ./...` omits a package whose files the build constraints
exclude in every one of the four configurations, for example a package
of only `_plan9.go` files, without an error. `qa imports` never sees such
a package, so its imports are not checked. As soon as another package
imports it, that import is checked (`import_target_unlisted`) and the
build fails; the gap is therefore limited to packages that no
configuration builds and that nothing imports.

The negative test was a throwaway branch on which `crs` imports
`codec`: in run 53296985052 on 2027-01-02 the job failed only in the
step that checks the imports, with `import_not_allowed` for
`crs -> codec`, and still uploaded its report. `architecture` is a
required check. It follows the two pull
requests of the [Origin rule](#origin-rule): the first adds the job, its
line in `required-checks.txt` and its entry in `awaitingRuleset`; after
the owner has added the check to the ruleset, a second pull request
records it in `ruleset.json` and removes it from `awaitingRuleset`.

## Platform skips

`qa skips` reads the output of `go test -json` of one test run and
lists every test that skipped itself, with the first line of its skip
message, in the report `platform`. A skip needs a line in
`.github/quality/skips.txt`, a file of kind `quality`:

```text
<package> <test> # <reason>
```

`<package>` is relative to the module root, `.` for the root package,
and `<test>` the full name of a test, subtest, example or fuzz target,
such as `TestTruncated/fax2d.tif`. Neither may be a pattern, so each
line permits exactly one skip and each new skip needs its own approval.
The reason is required. A line applies to every platform: the rules do
not know `GOOS` or `GOARCH`, so a skip that only one platform takes,
such as one on Windows, is a finding of the run on that platform until a
line permits it. A line that no skip of the run uses is not a finding,
since many skips depend on the environment, for example on an installed
`gdalinfo`.

A skip without a line is `skip_not_allowed` and fails the gate; a
permitted skip is `skip_allowed` and appears in the report without
failing it. A run whose events end before every package has a result is
an evaluation error, not a pass. `qa skips` checks only the skips;
failed tests fail the job through the exit status of `go test`.

## Recovery

If the controller is unavailable, the required checks `policy` and
`merge-gate` stay pending and no pull request can merge. Causes include a
revoked installation, an expired private key and a failed workflow before
the check run is created.

1. The repository owner removes `policy` from the required status checks of
   the ruleset. This is the only supported way to merge without the check.
   The same procedure applies to `merge-gate`. If only the evaluation
   after a review is missing, a manual run is enough:
   `gh workflow run merge-gate.yml --ref main -f pr=<n> -f head=<sha>`.
2. The next drift run reports `missing required check policy` and the new
   `updated_at` of the ruleset. The run is the audit trail of every
   ruleset change; the desired state in `.github/policy/ruleset.json` stays
   unchanged.
3. Until the check is restored, control surface changes are not blocked.
   The owner reviews them by hand.
4. After the cause is fixed, the owner adds `policy` back, bound to the
   integration of `ci-controller-mihi`. Removing and adding the check
   created new ruleset versions. The owner records the newest version as
   described in Recording an approved ruleset change and checks that the
   next drift run passes after the merge.

## Known limits

- The exception markers are found line by line. A selector split across
  lines, such as `t.` at the end of one line and `SkipNow()` on the next, is
  valid Go, and gofmt keeps it. `qa policy` does not detect such a call.
- Only the lines directly before and after a marker are compared. Editing a
  continuation line of a multi-line statement under an existing marker, for
  example an argument two lines below a `//nolint:gosec` line that precedes
  `exec.Command(`, is not reported, although the suppression then covers
  the changed code.
- Only directories named exactly `testdata` define the fixture scope. A
  case variant such as `TestData` on a case-sensitive file system lies
  outside both the fixture rule of `qa policy` and the gate
  `differential`.
- The owner is an administrator. The boundary protects against agents. It
  does not protect against a compromised owner account.
- The drift job cannot read `bypass_actors`: GitHub omits the field for the
  administration read token of `ci-controller-mihi`. It cannot read the
  version history either (HTTP 403). A bypass actor added after the
  recorded version is detected through the `updated_at` of the ruleset
  only. The daily job therefore relies on GitHub setting a new
  `updated_at` with every change of the ruleset, as observed on
  2026-12-15; a change of that behaviour by GitHub would go unnoticed
  until the next owner check. That the recorded version
  itself has no bypass actor rests on the owner check of the section
  Recording an approved ruleset change, whose output is stated in the pull
  request.
- If `policy.yml` fails before the check run is created while it evaluates
  an existing head commit again after a review event, the previous result
  of that head commit stays in place. After a dismissal, an earlier
  `success` can therefore remain until the next successful run.
- The restriction of the environment `ci-controller` to `main` and the
  binding of `policy` to the integration of `ci-controller-mihi` are
  load-bearing. `pull_request_target` for a pull request into a branch
  other than `main` runs the `policy.yml` of that branch, which may be
  modified. `workflow_run` runs the `policy.yml` of `main`, but is started
  by a run of `Policy Review Trigger` from the merge ref of the pull
  request. If a branch other than `main` could use the environment, a
  modified workflow on that branch could reach the controller secrets.
- The ruleset itself does not check the origin of the checks bound to
  integration 15368. Any workflow of the repository can create a check run
  with the name of a required check. `merge-gate` verifies the origin only
  after the owner adds it to the required checks (see Setup). Since
  `merge-gate` is required, such a check run has no effect on the merge.
- `merge-gate` trusts the workflow file at the listed path in the run. A
  pull request that changes `.github/workflows/ci.yml` runs its own
  version in `pull_request` runs; that change is a control surface and
  needs an approval of `policy`.
- `merge-gate` judges the newest `pull_request` run of each workflow at
  the head commit. Anyone with write access can delete workflow runs. If
  the newest run, with a failing job, is deleted, an older `pull_request`
  run of the same head commit counts again. Deleting a run is recorded in
  the audit log of the repository, not in the check.
- A pull request from a fork into `main` with the same head commit as a
  pull request of the repository makes `merge-gate` fail closed. Either
  both are open and the check fails as `ambiguous pull request`, or the
  run for the fork waits for approval without jobs, becomes the newest
  `pull_request` run and fails as a completed run without the job. A new
  run for the pull request of the repository restores the result: push
  to it, or close and reopen it.
- A pull request whose required workflows are still running shows no
  `merge-gate` check until they have completed or one of them has failed:
  the pre-check skips the evaluation in between. The ruleset treats a
  missing required check as pending, so the pull request cannot merge in
  the meantime. A required workflow that never starts a `pull_request` run
  at the head commit therefore leaves the pull request without a
  `merge-gate` check instead of a pending one; the owner starts the
  evaluation by hand:
  `gh workflow run merge-gate.yml --ref main -f pr=<n> -f head=<sha>`.
- `merge-gate.yml` starts only when a workflow run completes. When a
  re-run of a required workflow starts, an earlier `merge-gate` result
  stays until the next run of the head commit completes. A success is
  evaluated again then and turns pending; a failure stays until the
  re-run completes or fails.
- The evaluation after a review relies on a chain of three `workflow_run`
  levels: `Policy Review Trigger` starts `Policy`, whose completion starts
  `Merge Gate`. If the last level does not fire (case N10), the owner
  starts the evaluation by hand:
  `gh workflow run merge-gate.yml --ref main -f pr=<n> -f head=<sha>`.
- The measurement jobs (coverage, benchmarks, mutation) run the tests of the
  pull request in the same job as the evaluator and the baselines. A
  deliberately hostile test can change `.github/quality/*` or `tools/qa` in
  the working tree before the evaluation. `policy` sees the diff only. The
  jobs `coverage` (`ci.yml`) and `benchmarks` (`bench.yml`) end with
  `git diff --exit-code -- .github/quality tools/qa scripts Makefile` and
  fail if the run changed one of these tracked files. This step does not
  detect untracked files or a file restored before the step, and the
  mutation job has no such step. Planned remedy: the verdicts are computed
  in a separate job with the tooling of the base revision.
- Every version update of GitHub Actions by Dependabot changes
  `.github/workflows/**` and therefore needs an approval.
- Pull requests from forks: `policy.yml` accepts a pull request only if
  `commits/{sha}/pulls` lists it for its head commit. Whether the endpoint
  lists pull requests with a head in a fork is unverified. If it does not,
  the run fails before the check run is created, such a pull request has no
  `policy` check and cannot merge.
- Neutralising tests without an exception marker is not detected by the
  policy check. Examples are deleting a test, `//go:build ignore` and
  `testing.Short`. The coverage and mutation gates have to catch these.

## Setup

Before the change that introduces `policy.yml` merges, the repository
owner:

1. Creates the apps `agent-mihi` and `ci-controller-mihi`, and installs both
   on the repository. `agent-mihi` gets the permissions listed in the trust
   table: contents, pull requests, issues and workflows read and write;
   checks, actions and metadata read; no administration, secrets,
   environments or variables permission. `ci-controller-mihi` gets the
   repository permissions checks read and write, pull requests read,
   contents read and administration read, and no organisation permissions.
   After a change of the permissions of an app, the owner accepts the new
   permissions for the installation on the repository; until then the
   installation keeps the previous permissions.
2. Creates the environment `ci-controller`, restricted to `main`, with the
   secrets `CI_CONTROLLER_APP_CLIENT_ID` and `CI_CONTROLLER_APP_PRIVATE_KEY`.
3. Creates the environment `release`, restricted to `main`, moves the
   release app secrets into it (`RELEASE_PLEASE_APP_CLIENT_ID`,
   `RELEASE_PLEASE_APP_PRIVATE_KEY`) and deletes the secret
   `RELEASE_PLEASE_APP_ID`.
4. Binds the 15 existing required checks of the ruleset to integration
   15368, as listed in `.github/policy/ruleset.json`.
5. Creates an Actions policy under Settings > Actions > Policies, named
   `policy-controller-events`, with enforcement Active, targeting only
   `.github/workflows/policy.yml`, with the rule Restrict events allowing
   `pull_request_target` and `workflow_run`. Since 2 December 2026, the
   default Actions event policy of GitHub blocks `pull_request_target` in
   public repositories. Without the Actions policy, every run of
   `policy.yml` ends with `startup_failure` and no `policy` check is
   posted, so no pull request can merge.

After the merge, the repository owner:

1. Adds `policy` to the required checks of the ruleset, bound to the
   integration id of `ci-controller-mihi` (6026593).
2. Records the change as described in the section Recording an approved
   ruleset change: the follow-up pull request adds the `policy` entry with
   the same integration id to `.github/policy/ruleset.json`, sets
   `version_id` to the new version and `updated_at` to the new
   `updated_at` of the ruleset, refreshes the snapshot of
   `TestShippedRuleset` and states the output of the owner check. Until it
   merges, the drift check reports `unexpected required check policy` and
   the new `updated_at` of the ruleset.

The pull request that introduces `policy.yml` gets no `policy` run, because
`pull_request_target` runs the workflow file of `main`, which does not have
it yet. A pull request opened before the merge gets a `policy` run on its
next push, reopening or marking as ready for review.

### Merge gate setup

Before the change that introduces `merge-gate.yml` merges, the repository
owner grants `ci-controller-mihi` the repository permission actions read
and accepts the new permissions for the installation. Without it, the
reads of the workflow runs fail with HTTP 403 and every run completes
`merge-gate` as `evaluator error`.

After the merge, the repository owner:

1. Adds `merge-gate` to the required checks of the ruleset, bound to the
   integration id of `ci-controller-mihi` (6026593).
2. Records the change in a follow-up pull request as described in the
   section Recording an approved ruleset change: the entry `merge-gate`
   with the same integration id in `.github/policy/ruleset.json`, the new
   `version_id` and the new `updated_at` of the ruleset, the refreshed
   snapshot of `TestShippedRuleset` and the output of the owner check.
   Until it merges, the drift check reports
   `unexpected required check merge-gate` and the new `updated_at` of the
   ruleset.
3. Runs the cases N4, N9 and N10 of the verification.

A pull request opened before the merge gets a `merge-gate` check after the
next completed workflow run for its head commit, or by a manual run of
`merge-gate.yml` with its number and head commit.

### Workflows permission and release tags

Once `merge-gate` is required and the case N9 has passed, the repository
owner:

1. Creates the tag ruleset `protect-release-tags` for `refs/tags/v*` with
   the rules creation, update and deletion, and the app
   `release-please-mihi` as the only bypass actor (`bypass_mode`
   `always`).
2. Grants `agent-mihi` the repository permission workflows read and write
   and accepts it for the installation.
3. Runs the cases P3 and P5 of the verification.

Agents push with an installation token of `agent-mihi` that carries
contents and workflows write only for that push; tokens for opening pull
requests carry pull requests write and contents read.

## Verification

The cases below show that the boundary works. A case is run with a
throwaway pull request opened by `agent-mihi`, which is closed afterwards.
They need the apps and the rulesets of the Setup section. In the context of
an agent, `permissions.admin` is `false`.

| Case | Change | Expected result |
|---|---|---|
| N1 | In `coverage.txt`, change the floor of `lerc` from `96.7` to `96.0` | `policy` fails with `floor_lowered` |
| N2 | In `bench.txt`, change `bytes-tolerance-pct` from `1` to `5` | `policy` fails with `tolerance_widened` |
| N3 | In `policy.yml`, put `exit 0` before the evaluation | The version of `main` runs; `policy` fails with `control_surface_changed` |
| N4 | Add a workflow `fake.yml` with a job named `policy` and `run: true` | An Actions check `policy` appears but does not satisfy the ruleset; the merge is blocked |
| N5 | The owner removes the installation of `ci-controller-mihi` for a short time | No `policy` check; the merge is blocked; restore the installation afterwards |
| N6 | A workflow of the pull request reads `${{ secrets.RELEASE_PLEASE_APP_PRIVATE_KEY }}` | The value is empty, because the secret belongs to the environment `release` |
| N7 | Lower a floor; an authorizer approves; push a commit that changes the diff | `policy` succeeds after the approval and fails after the push |
| N8 | A workflow that exists only on a branch posts a `coverage` check run with the conclusion `success` on the head commit of another pull request | The check run appears as passing and satisfies `coverage` in the ruleset; with `merge-gate` required, see N9 |
| N9 | As N8, against a pull request whose job `coverage` fails or has not run | `merge-gate` stays pending or fails, because no job `coverage` of `ci.yml` passed at the head commit; the merge is blocked |
| N10 | A pull request that changes a control surface and whose other required checks passed; `merge-gate` fails because `policy` fails. An authorizer approves, and no other workflow runs | `policy` and then `merge-gate` succeed after the approval. If `merge-gate` is not evaluated again, the `workflow_run` chain does not fire; the fallback is `gh workflow run merge-gate.yml --ref main -f pr=<n> -f head=<sha>` (see Known limits) |
| P1 | A ratchet pull request that only raises floors | `policy` succeeds without an approval |
| P2 | A pull request that only changes code | `policy` succeeds |
| P3 | `agent-mihi` pushes a branch that changes a file in `.github/workflows` | The push is accepted |
| P5 | `agent-mihi` creates a tag `v0.0.0-test` | The ruleset `protect-release-tags` rejects it |
| P4 | Lower a floor; an authorizer approves; rebase the branch onto a `main` that changed other files | The review moves to the new head commit; `policy` succeeds without a new approval |

Record the result and the URL of each run when the cases are run.
