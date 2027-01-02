# CI timings

This document records measured durations of the CI jobs and of the local
staged checks (CONTRIBUTING.md, Staged checks), so that changes to the
pipeline can be compared with an earlier state. It states measurements
only; it sets no target values.

## Refreshing the measurements

`scripts/ci-timings.sh [N]` prints the tables below for the last `N`
completed runs of each pull request workflow (default 20). It reads the
GitHub API with `gh` and changes nothing. A job's duration is the time
between its start and its completion in the newest attempt of a run;
skipped jobs are left out. The runner time of a run is the sum of the
durations of its jobs. `Policy` runs on `pull_request_target`, the other
workflows on `pull_request`; the merge gate runs on `workflow_run` and is
not included. A refresh adds a new dated section and keeps the earlier
ones.

## Before the staged checks (2026-12-31)

The last 20 completed pull request runs of each workflow, measured on
2026-12-31 with `scripts/ci-timings.sh`, before the staged check targets
were introduced. The runs date from 2026-12-28 to 2026-12-31; those of
`mutation.yml` from 2026-12-21 to 2026-12-31. Jobs that run only for some
pull requests, such as the per-package mutation jobs `gremlins pr`, have
fewer than 20 runs. `gremlins (changed packages)` only aggregates the
results of the `gremlins pr` jobs.

| Workflow | Job | Runs | Median | Maximum |
|---|---|---:|---:|---:|
| bench.yml | benchmarks | 20 | 2 min 28 s | 2 min 38 s |
| ci.yml | SBOM | 20 | 0 min 33 s | 0 min 42 s |
| ci.yml | api compatibility | 20 | 0 min 22 s | 0 min 27 s |
| ci.yml | coverage | 20 | 0 min 28 s | 0 min 34 s |
| ci.yml | fuzz (smoke) | 20 | 2 min 47 s | 2 min 57 s |
| ci.yml | golangci-lint | 20 | 0 min 26 s | 0 min 34 s |
| ci.yml | licenses | 20 | 0 min 23 s | 0 min 27 s |
| ci.yml | test (Go 1.26.x) | 20 | 1 min 44 s | 2 min 14 s |
| ci.yml | test (Go 1.27.x) | 20 | 1 min 54 s | 2 min 13 s |
| commitlint.yml | commitlint | 20 | 0 min 14 s | 0 min 20 s |
| commitlint.yml | rebased | 20 | 0 min 5 s | 0 min 8 s |
| mutation.yml | gremlins (changed packages) | 20 | 0 min 4 s | 0 min 7 s |
| mutation.yml | gremlins pr (.) | 12 | 30 min 21 s | 38 min 39 s |
| mutation.yml | gremlins pr (codec) | 12 | 4 min 54 s | 6 min 9 s |
| mutation.yml | gremlins pr (crs) | 13 | 3 min 25 s | 4 min 46 s |
| mutation.yml | gremlins pr (internal/ccitt) | 12 | 2 min 28 s | 3 min 8 s |
| mutation.yml | gremlins pr (lerc) | 12 | 14 min 5 s | 20 min 34 s |
| mutation.yml | gremlins pr (source) | 12 | 3 min 33 s | 4 min 2 s |
| mutation.yml | gremlins pr (tile) | 12 | 4 min 33 s | 5 min 50 s |
| mutation.yml | mutation selection | 20 | 0 min 18 s | 0 min 23 s |
| policy.yml | evaluate policy | 20 | 0 min 24 s | 0 min 29 s |
| security.yml | dependency-review | 20 | 0 min 7 s | 0 min 9 s |
| security.yml | gitleaks | 20 | 0 min 10 s | 0 min 14 s |
| security.yml | govulncheck | 20 | 0 min 15 s | 0 min 33 s |
| security.yml | zizmor | 20 | 0 min 20 s | 0 min 24 s |

| Workflow | Runs | Median runner time per run | Maximum runner time per run |
|---|---:|---:|---:|
| bench.yml | 20 | 2 min 28 s | 2 min 38 s |
| ci.yml | 20 | 8 min 49 s | 9 min 20 s |
| commitlint.yml | 20 | 0 min 19 s | 0 min 26 s |
| mutation.yml | 20 | 60 min 3 s | 76 min 27 s |
| policy.yml | 20 | 0 min 24 s | 0 min 29 s |
| security.yml | 20 | 0 min 52 s | 1 min 7 s |

## Local staged checks (2026-12-31)

Measured once on an Apple M5 with 10 cores and warm Go build caches, on
the branch that introduced the targets. Its changes select all seven
packages listed in `.github/quality/mutation.txt`, which is the slowest
case of the selection.

| Target | Duration |
|---|---:|
| `make check-fast` | 8 s |
| `make check-changed BASE=main` | 57 s |

## Job differential (2027-01-01)

The first run of the job `differential` of `ci.yml` (CI-004), run
53082316184 on 2027-01-01, took 2 min on `ubuntu-latest`, including the
setup of the reference environment and the regeneration of all four
corpora. That is one run, not a median; later refreshes replace it. For
comparison, `scripts/reference-env.sh scripts/regen.sh .regen` took 12 min
on an Apple M5 with the prepared image, and 13 min 34 s including the
preparation of the image, under `linux/amd64` emulation.

## Job architecture (2027-01-02)

The job `architecture` of `ci.yml` (CI-007) has not run in CI yet. Its
commands, `make architecture`, took 4 s on an Apple M5 with warm Go build
caches: a build and the short tests without cgo, four `go list` runs and
`qa imports`. `TestNoPanicOnSeedCorpus`, which runs 870 committed fuzz
seeds (355 TIFF files, 509 LERC blobs, 6 CCITT streams) and is part of
every test run, takes less than 1 s there. A later
refresh adds the CI duration of the job.
