# Gate report schema

Every command of `tools/qa` that evaluates a quality gate can write a
machine-readable report of its result. The report states which gate ran,
on which revision, with which tool, whether it passed and, if not, why and
in which category the failure falls. The human-readable output of the
commands is unchanged. The workflow comments refer to this requirement as
CI-005.

## Writing a report

The commands `bench`, `breaking`, `coverage`, `differential`, `fuzz`,
`imports`, `listed`, `mergegate`, `mutation`, `mutation-diff`, `policy`,
`ruleset`, `select` and `skips` accept two flags:

| Flag | Meaning |
|---|---|
| `-report FILE` | Write the report to FILE. Optional; without it, nothing is written. |
| `-commit SHA` | The revision the gate evaluated, as a full lowercase hex commit id. Required with `-report`. For `policy`, `mergegate` and `mutation-diff` it must equal `-head`; for the other commands it is the checked-out commit. |

`go -C tools/qa run .` changes the working directory to `tools/qa`, so a
relative FILE is resolved there. Pass an absolute path.

The targets `make coverage`, `make ratchet` and `make bench-compare` pass
`QA_REPORT=FILE` through to qa together with the commit of the working
tree:

```sh
make coverage QA_REPORT="$PWD/report-coverage.json"
```

A report is written for every outcome once the flags are parsed: a passed
or failed gate, a pending merge gate and an evaluation error. A usage error
in the flags themselves, or a failure before qa runs, leaves no report; the
upload in CI then fails, see [Missing reports](#missing-reports).

## Fields

Schema version 1 has the following fields. All of them except `mode`
are always present.

| Field | Type | Meaning |
|---|---|---|
| `schema_version` | integer | Always `1`. A consumer rejects other values. |
| `gate` | string | The command that wrote the report: `architecture`, `bench`, `breaking`, `coverage`, `differential`, `fuzz`, `listed`, `mergegate`, `mutation`, `mutdiff`, `platform`, `policy`, `report`, `ruleset` or `select`. `report` is `qa report check`, `mutdiff` is `qa mutation-diff`, `architecture` is `qa imports`, `platform` is `qa skips`. |
| `mode` | string | Optional. Only `external`, only for the gate `differential`: the report of `qa differential -mode external` on a run of the external and the extended corpus. Omitted for the comparison with a regeneration and for every other gate. |
| `status` | string | `passed`, `failed`, `error` or `pending` (only for `mergegate`), see [Status](#status). |
| `category` | string | `code`, `quality_regression`, `infrastructure`, `flaky`, `policy` or `security`, see [Category](#category). |
| `commit_sha` | string | The revision the gate evaluated (`-commit`). |
| `tool_version` | string | The module version of `tools/qa` and the Go version it was built with, for example `devel go1.26.0`; `devel` without build information. Never empty. |
| `items` | array | The findings, see [Items](#items). Empty when there is nothing to report. |
| `reproduce` | string | A command that repeats the gate in a local checkout, or empty when the gate needs data that only the CI run has, such as API responses. |
| `artifacts` | array of strings | File names of raw data the gate read or wrote, uploaded next to the report where CI keeps them. |
| `complete` | boolean | `false` when the report is shortened (see [Limits](#limits)), the gate stopped with an error or, for `mutation`, a measurement of the current run is missing or unusable. |

### Items

Each item describes one finding. Only `reason` is always present; the other
fields are omitted when they do not apply.

| Field | Type | Meaning |
|---|---|---|
| `package` | string | Package relative to the module root, `.` for the root package. |
| `file` | string | Path relative to the repository root, for example a workflow file or a changed file. |
| `line` | integer | Line in `file`, 1-based. |
| `name` | string | The identifier of a check (`mergegate`), a benchmark (`bench`) or a mutant. |
| `reason` | string | A lower-case code such as `below_baseline`, made of letters, digits and underscores. |
| `expected` | string | What the gate required. |
| `actual` | string | What it found. |

`name`, `expected` and `actual` can quote paths and content of a pull request, log
lines and API responses. A consumer treats them as untrusted data: it does
not execute them, does not interpret them as workflow commands and escapes
them before rendering.

### Status

| Status | Exit status | Meaning |
|---|---|---|
| `passed` | 0 | The gate passed. |
| `failed` | 1 | The gate was violated. |
| `error` | 2 | The gate could not be evaluated, for example because an input file is missing or malformed, or its report was rejected. The items hold one entry with the reason `evaluation_error` or `report_rejected` and the message. |
| `pending` | 3 | Only `mergegate`: a required check has not completed yet. |

If the report cannot be written, for example because its directory does
not exist, qa exits with status 2 whatever the result of the gate; the
error message names that result.

### Category

The category says where the cause of a failure lies. A passed report
carries the category that a failure of the same gate would have.

| Gate | Category |
|---|---|
| `coverage`, `bench`, `mutation`, `mutdiff`, `listed`, `select` | `quality_regression` |
| `mutation` with a missing or unusable measurement of the current run | `infrastructure` |
| `policy`, `ruleset`, `breaking`, `platform` | `policy` |
| `fuzz` | `security` |
| `architecture` | `code` |
| `differential` | `code` for a difference from the regenerated references; `policy` when the only findings are unreferenced fixtures; in the mode `external` `security` when a finding must stay private (G5), otherwise `code`, or `infrastructure` when the only findings are `outcome_changed` and `reference_unavailable` |
| `mergegate` | `policy`; `infrastructure` when the gate fails only because completed runs lack an expected job |
| `report` | `infrastructure` |
| any gate with status `error` | `infrastructure` |
| any gate whose report was rejected for a secret | `security` |

`flaky` is reserved for gates that evaluate test results; no command of
qa writes it yet.

## Reasons by gate

| Gate | Reasons |
|---|---|
| `coverage` | `below_baseline`, `not_measured`, `missing_from_baseline`, `no_tests` |
| `bench` | `allocs_increased`, `bytes_increased`, `time_increased`, `removed` (a benchmark of the base, or one of its sub-benchmarks, is missing from the head results and not excluded in `bench.txt`; `expected` says to add an approved exclude entry); and `workload_changed` for a benchmark whose function body changed (`qa benchwork`), which is reported but not compared. A `workload_changed` item alone leaves the status `passed`. |
| `mutation` | `no_report`, `no_metadata`, `invalid_metadata`, `invalid_report`, `incomplete`, `wrong_sha` (the measurement of the current run does not count) and `unconfirmed` (fewer comparable measurements than required). The floors of the package stay unchanged; the status stays `passed`. |
| `mutdiff` | `mutant_lived` and `mutant_not_covered` (violations: the gate fails), `mutant_timed_out`, `mutant_not_viable` and `mutant_skipped` (not blocking), `equivalent` (listed by an entry that the pull request adds or changes) and `stale_equivalent` (an entry of the equivalents file matches no mutant; not blocking). `name` is the mutator type, `actual` the status, column, ordinal and line text of the mutant; a violation that an unchanged entry matches carries the note "re-approve the entry". |
| `listed` | `floors_missing` |
| `architecture` | `import_not_allowed` (an import of another package of the module that no `allow` line permits, also in a file that the build constraints exclude unless its constraint is exactly `//go:build ignore`), `import_target_unlisted` (an import of a path inside the module that `go list` does not list as a package, with the same scope), `import_denied` (an import that a `deny-import` line forbids, also in a file that the build constraints exclude), `cgo_forbidden` (a package with cgo files or an import of `C`, also in an excluded file, while the rules contain `deny-cgo`), `native_code_forbidden` (an assembly, C, C++, Objective-C, Fortran, header, SWIG or object file while the rules contain `deny-native`) and `stale_rule` (an `allow` or `deny-import` line that matches no listed package; not blocking, without `package`). `package` is the module-relative importing package, `.` for the root, and `name` the import, module-relative when it is internal and followed by ` in <file>` for an excluded file, the cgo or native file, or the rule. |
| `platform` | `skip_not_allowed` (a test skipped itself, and no line of `skips.txt` names its package and its full name) and `skip_allowed` (a skip that a line permits; not blocking). `package` is the module-relative package, `.` for the root, `name` the full name of the test, `actual` the first line of its skip message, or `(no message)` after `t.SkipNow`; `expected` gives the line that would permit the skip. |
| `fuzz` | `crash` (the fuzzer found a failing input; `actual` names the inputs by identifiers such as `crash-1`), `corpus_failure` (an entry of the seed corpus fails: a committed reproducer or a value of `f.Add`) and `bundle_failed` (next to a crash: the encrypted crash bundle is missing, so the reproducer and the log are lost; the category stays `security`); and `engine_deadline` (not blocking: the fuzz engine reported its own deadline as a failure, docs/ci-policy.md, Fuzzing; the status stays `passed`) |
| `differential` | `reference_mismatch` (a value, a manifest field or the SHA-256 of a file differs from the regenerated one), `not_regenerated` (a committed case, field, row or file that the regeneration no longer writes, including an unlisted file in a directory that `scripts/regen.sh` writes), `not_committed` (a regenerated case, field, row or file that is not committed), `unreferenced_fixture` (a committed fixture that no generator writes and no `unreferenced` line of `differential.txt` names; `actual` gives its SHA-256 for the line) and `stale_unreferenced` (an `unreferenced` line whose path is no longer a committed fixture outside the regenerated ones; not blocking). A listed fixture whose content differs from the hash of its line is a `reference_mismatch` of its SHA-256. `file` is the repository-relative path, `name` the domain (`tiff`, `crs`, `lerc`, `ccitt`), the case and the field or tolerance; a missing side reads `(absent)`. In the mode `external`: `reference_mismatch` (a value of the library differs from the reference; `file` is the input, below `testdata/external` or `extended/` for the extended corpus, `name` the test, the case and the field, `expected` the GDAL value and `actual` that of the library) `library_error` (the library failed on an input; `open`, `read` or `decode`), `test_panicked`, `test_timed_out` and `test_failed` (a failed test without a deviation: a panic, the timeout of `go test`, any other failure), which are never public: their items carry only `name` (`finding-1`, `finding-2`, in the order of the run) and `reason`, `outcome_changed` (a file of the external corpus whose outcome differs from `testdata/external.expected`, is missing or is not listed there; a missing side reads `(absent)`) and `reference_unavailable` (the test found a reference tool or data missing, or no external file identical to GDAL). |
| `policy` | the reason of each finding that needs an approval, as in the policy report: `control_surface_changed`, `floor_lowered`, `exception_added` and others |
| `mergegate` | `check_failed`, `check_pending`, `job_missing` |
| `ruleset` | `ruleset_drift` |
| `breaking` | `breaking_marker_missing` |
| `report` | `report_missing`, `report_invalid` |
| any | `evaluation_error`, `report_rejected` |

`mutation` is the ratchet of the mutation floors after a full run. It
raises a floor only to the minimum of `-confirm` comparable measurements
(three in CI): the measurement of the current run, which must name the
commit `-sha`, and the newest comparable ones of the earlier full runs in
`-history`. A measurement is comparable when its metadata file marks it
complete, names the head commit of its run and has the `config_sha256` of
the current measurement, so only measurements with the same method count;
`.github/quality/mutation.txt` explains the hash. A missing or unusable measurement of the current run is an
infrastructure failure: the report has the category `infrastructure` and
`complete` is `false`. Earlier runs that do not count, for example
because their reports predate the metadata, only lead to `unconfirmed`.
The floor check of a pull request runs gremlins through
`scripts/mutation.sh` and writes no report.

`fuzz` evaluates one run of `go test -fuzz` for one fuzz target: its
log (`-log`) and its exit status (`-exit`), a file that the CI step writes
once `go test` returns. `-package` is the directory of the package
relative to the module root and `-target` the name of the target. A
failure of the target fails the gate with the category `security`; the
item names the package and the target, and `actual` the new inputs by
opaque identifiers of the run, `crash-1`, `crash-2` in the order of the
log, which the encrypted crash bundle maps to their paths and SHA-256.
The log can carry input bytes in a panic message or a stack trace, and
even the hash of a minimised input of a few bytes could be reversed, so
neither the report nor the output of qa quotes the log, a file name or a
hash. With `-ids FILE` (`crash-ids` of `scripts/fuzz-run.sh`), the
identifiers are those the script printed and wrote into the manifest,
or `unknown` when the script could not list the new inputs;
without the file they follow the log. With `-bundle FILE`, a failed run
without that file, the encrypted bundle of `scripts/fuzz-run.sh`, adds
the item `bundle_failed`. A run without an exit status file (timed out, cancelled or not
started), a non-zero exit status without a failure of the target (a build
or setup error, or the timeout of `go test`) and a run that matched no
fuzz target are evaluation errors with the category `infrastructure`,
never a pass. `docs/ci-policy.md` (Fuzzing) describes the jobs.

`differential` compares the committed reference fixtures (`-want`, the
checkout) with the output of `scripts/regen.sh` in the reference
environment (`-got`), as `docs/ci-policy.md` (Differential testing)
describes. `-config` is `.github/quality/differential.txt`, `-versions`
the `versions.json` of the regeneration and `-expect-env`
`.github/quality/reference-env.txt`. A tool version that is missing from
`versions.json` or differs from the reference environment, a reference
file that the regeneration lacks and a missing `versions.json` are
evaluation errors with the category `infrastructure`, never a pass; the
message names every missing or differing version. The artifact is
`versions.json`.

In the mode `external`, `differential` evaluates a run of the scheduled
workflow `differential.yml` (`docs/ci-policy.md`, External corpus):
`-events` is the output of `go test -json` for `TestExternalCorpus` and
`TestExtendedCorpus`, `-extended` the extended corpus with its manifest,
`-seed` the seed of the run, `-versions` the output of
`scripts/reference-versions.sh` and `-expect-env` `reference-env.txt`;
`-copy-inputs DIR` copies the input file of every public deviation into
DIR, but only regular files below `testdata/external` of the checkout
(`-want`) or in the extended corpus, reached without a symbolic link.
The details of the private findings go to `findings.json` in
`-private-dir DIR`, which is required, their inputs below `DIR/inputs`.
Crash text (`panic:`, `fatal error:`, `test timed out`, `SIGQUIT`,
`Test killed`, a goroutine dump) in the output of any test, also one
without a final event, or of the package is a `test_panicked` or
`test_timed_out` finding whatever else the test printed. go test files
the panic of a subtest under its parent, so crash text anywhere in the
run makes every deviation of the run private; the findings are then returned even
when a test did not finish or the package has no result. `-plain-ok FILE` is written only
when there is no private finding, no evaluation error and no crash text
in the output of any event,
and `differential.yml` encrypts the events and DIR without it
(`docs/ci-policy.md`, External corpus). A tool version that differs from the
reference environment, a test that was skipped or did not run, events
without a result for the package, a package that failed without a failed
test, a missing manifest and a seed other than that of the manifest are
evaluation errors with the category `infrastructure`, never a pass.
`reproduce` names the seed. The artifacts are `versions.json`,
`manifest.json`, the events file and, after a deviation, the directory of
the copied inputs.

`architecture` checks the imports of the packages of the module against
`.github/quality/imports.txt` (`docs/ci-policy.md`, Architecture rules).
`-list` is the output of `go list -json ./...`, several JSON objects one
after the other; lists of several runs, for example one per `GOOS`, can
be concatenated, and the entries of a package are merged. `-config` is
the rules file and `-module` the module path, by default
`github.com/jobrunner/geotiff`. Only the imports of the non-test files
count. An unreadable or malformed rules file, a missing or empty list, a
package that `go list` could not load, a test variant (`go list -test`),
a package outside the module, a package whose `Dir` lies outside the
`Dir` of its module or has no module `Dir`, and an excluded Go file
that cannot be read or parsed are evaluation errors with the
category `infrastructure`, never a pass. The artifacts are the base names
of the rules file and the list.

`platform` lists the tests that skipped themselves in one test run, such
as the run of one platform or one under a memory limit
(`docs/ci-policy.md`, Platform skips). `-json` is the output of
`go test -json`, `-allow` the file `.github/quality/skips.txt` and
`-module` the module path, by default `github.com/jobrunner/geotiff`.
Every skip is an item, so the report shows each skip of the run with
its message; a skip that no line permits fails the gate. An unreadable
or malformed rules file, a missing or empty events file, a line that is
not a JSON event, such as the plain output of a build failure, an event
without a package or with a package outside the module, and a package
without a result, the sign of a run that was cut short, are evaluation
errors with the category `infrastructure`, never a pass. `qa skips`
does not judge failed tests; the exit status of `go test` does. The
artifacts are the base names of the rules file and the events file.

`mutdiff` is the diff mutation gate of a pull request, one report per
selected package. `qa mutation-diff` reads the gremlins report of the
package and the base and head revisions with git and reports every mutant
on a line that the pull request adds or changes; `docs/ci-policy.md`
describes the rule. A missing or invalid gremlins report, an unknown
mutant status or a report that does not fit the head revision is an
evaluation error with the category `infrastructure`; such a mutant never
counts as killed.

## Secrets

qa validates every report before it writes it. A report whose serialised
form contains text that looks like a GitHub token (`ghp_`, `gho_`, `ghs_`,
`ghu_`, `ghr_` followed by at least 20 characters), a fine-grained personal
access token (`github_pat_`), the start of a PEM block (`-----BEGIN`) or a
JSON Web Token (`eyJ<header>.eyJ<payload>.`) is not written. qa writes
an error report of the category `security` with the reason
`report_rejected` in its place, which does not repeat the text, and exits
with status 2; the error message names the result of the gate.
`qa report check` also scans the decoded text, so a secret behind JSON
escapes such as `\u0067hp_` is rejected as well.

## Limits

A report holds at most 200 items, and each text field at most 2048 bytes.
Longer fields are cut at a character boundary and further items are
dropped; `complete` is then `false`. The complete data stays in the
artifacts and in the log of the run.

## Missing reports

The CI jobs in the table below upload their report as the artifact
`qa-report-<gate>` with `if: always()` and `if-no-files-found: error`, so a
job that ends without a report fails. The merge gate runs once per head
commit and names its artifact `qa-report-mergegate-<head>`; the job `pr`
runs once per selected package and names its artifact
`qa-report-mutdiff-<package>`, with `/` in the package replaced by `-` and
`root` for the root package. The fuzz jobs run once per fuzz target and
name their artifact `qa-report-fuzz-<package>-<target>`, with the same
package name. `listed` and `breaking` can write reports,
but CI does not upload them: `listed` runs before `select` in the same
job, and `breaking` runs inside `scripts/apicheck.sh`.

| Gate | Workflow | Job |
|---|---|---|
| `coverage` | `ci.yml` | `coverage` |
| `bench` | `bench.yml` | `bench` |
| `select` | `mutation.yml` | `select` |
| `mutation` | `mutation.yml` | `ratchet` |
| `mutdiff` | `mutation.yml` | `pr` |
| `policy` | `policy.yml` | `evaluate` |
| `mergegate` | `merge-gate.yml` | `evaluate` |
| `ruleset` | `policy-drift.yml` | `drift` |
| `fuzz` | `ci.yml`, `fuzz.yml` | `fuzz-run`, `fuzz` |
| `differential` | `ci.yml`, `differential.yml` | `differential`, `external` |

In `policy.yml` and `merge-gate.yml` the upload is the last step of the
job and runs only when the job evaluated a head commit, so that a failed
upload cannot change the check run. In the jobs `select`, `pr`, `ratchet`,
`drift`, `fuzz-run`, `fuzz`, `differential` and `external` it is the last step as well; in `coverage` and `bench` it
comes just before the gate file tripwire, which stays last.

`qa report check` searches a directory tree for files named
`report-<gate>.json`, validates each one and fails with status 1 when an
expected report is missing or a report is invalid. Without `-expect` it
expects the ten gates of the table. Which reports exist depends on the
context, so a caller passes the gates of the runs it checks: the runs of a
pull request produce `coverage`, `bench`, `select`, `policy`, `fuzz`,
`differential` and `mergegate`, and `mutdiff` when the selection names a
package;
`mutation` comes only from the ratchet job after a full mutation run on
`main`, and `ruleset` only from the scheduled or manual drift check.
The scheduled and manual fuzz runs produce `fuzz` as well, and the runs
of `differential.yml` produce `differential` in the mode `external`.
After downloading the artifacts of the runs of a pull request:

```sh
gh run download RUN_ID --dir reports
go -C tools/qa run . report check -dir "$PWD/reports" -expect coverage,bench,select
```

With `-report FILE -commit SHA`, the check writes a report of its own with
the gate `report`.

## Raw data

Besides the reports, CI keeps the raw data as artifacts:

| Artifact | Content |
|---|---|
| `test-<go>` | The events of `go test -race -json` of the job `test` for each Go release. The log of the job shows the output of the failed tests and packages. |
| `coverage-profile` | `coverage.out` of the job `coverage`. |
| `bench-results` | `bench-base.txt` and `bench-head.txt` of the job `bench`. |
| `mutation-selection` | `selection.json` of the job `select`. |
| `mutation-pr-<package>`, `mutation-<package>` | The gremlins reports and logs, and `mutation-<package>.meta.json` with `package`, `commit_sha`, `gremlins_version`, `config_sha256`, `complete` and `category` of the measurement. The reports of full runs are kept for 90 days, since the ratchet of later runs reads them. |
| `policy-report` | The policy report with all findings. |
| `differential-regen` | Only after a failed job `differential`: the output of `scripts/regen.sh` with `versions.json`, and `report-differential.json`. Kept for 7 days. |
| `differential-external` | Only after a failed job `external` of `differential.yml`: `versions.json`, the manifest of the extended corpus with the seed and the expected values and `report-differential.json`; the test events and the input files of the deviations only when no finding must stay private. Kept for 7 days. |
| `differential-external-sealed` | Only after a failed job `external` with a finding that must stay private or an evaluation error: `sealed.cms`, the test events, `findings.json` and the inputs of the private findings, encrypted to `.github/quality/fuzz-recipient.pem` by `scripts/seal.sh`. Kept for 7 days. |
| `fuzz-crash-<package>-<target>` | Only after a failed fuzz job: `crash.cms`, the new failing inputs, the output of `go test -fuzz` and a manifest that maps the identifiers of the gate report to paths and SHA-256, encrypted to `.github/quality/fuzz-recipient.pem` (`docs/ci-policy.md`, Fuzzing). Kept for 7 days. No fuzz job uploads its log or a reproducer in plain text. |

## Example

A failed coverage gate (`tools/qa/testdata/report/report-coverage.json`):

```json
{
  "schema_version": 1,
  "gate": "coverage",
  "status": "failed",
  "category": "quality_regression",
  "commit_sha": "3f786850e387550fdab836ed7e6dc881de23001b",
  "tool_version": "devel go1.26.0",
  "items": [
    {
      "package": "codec",
      "reason": "below_baseline",
      "expected": ">= 80.0 %",
      "actual": "79.4 %"
    }
  ],
  "reproduce": "make coverage",
  "artifacts": [
    "coverage.out"
  ],
  "complete": true
}
```

`tools/qa/testdata/report` holds one example for each gate that CI
uploads. The tests decode each example strictly, validate it and check that
encoding it again yields the same bytes, so the examples follow the schema.

## Changing the schema

A change that removes or renames a field, changes the meaning of a value
or adds a required field raises `schema_version`. Adding a reason or an
optional item field does not. The examples and this document change in the
same commit as the code.
