# CI policy boundary

The check `policy` decides whether a pull request changes a file that steers
or weakens the CI quality gates without an approval. This document describes
the identities, the files under control, the approval path and the recovery
procedure. The requirement is CI-001.

## Trust boundary

| Identity | Used for | Permissions |
|---|---|---|
| App `agent-mihi` | Agents that open pull requests and push branches | Write access; no administration |
| App `ci-controller-mihi` | Evaluation of the policy, ruleset drift check | Checks write, pull requests read, contents read (`policy.yml`); administration read (`policy-drift.yml`) |
| Release app | `release-please.yml` and the ratchet job of `mutation.yml` | Secrets in the environment `release` |
| Repository owner | Rulesets, environments, apps | Administration |

Secrets are bound to environments. A workflow that runs for a pull request
has no access to them.

| Environment | Branches | Secrets | Used by |
|---|---|---|---|
| `ci-controller` | `main` only | `CI_CONTROLLER_APP_CLIENT_ID`, `CI_CONTROLLER_APP_PRIVATE_KEY` | `policy.yml`, `policy-drift.yml` |
| `release` | `main` only | `RELEASE_PLEASE_APP_CLIENT_ID`, `RELEASE_PLEASE_APP_PRIVATE_KEY` | `release-please.yml`, ratchet job of `mutation.yml` |

The ruleset of `main` requires the check `policy` from the integration of
`ci-controller-mihi`, identified by its `integration_id`. The other required
checks are bound to integration 15368 (GitHub Actions). A workflow in a pull
request can create a job named `policy`, but the check it creates comes from
GitHub Actions and does not satisfy the requirement.

### Why a pull request cannot change the evaluator

`policy.yml` runs on `pull_request_target` and `workflow_run`. Both events
run the workflow file of the default branch, so a pull request cannot change
the workflow, `tools/qa` or `.github/policy` for its own evaluation. The
workflow checks out `main`. The head commit of the pull request is fetched
as git objects and is never checked out; `qa policy` reads its files with
`git show` and `git ls-tree`. Values from events and API responses reach the
shell through environment variables and are validated as digits or lowercase
hexadecimal before use.

`policy-trigger.yml` has no secrets, no checkout and no environment. It only
records that a review was submitted or dismissed.

## Control surfaces

`.github/policy/surfaces.txt` assigns a kind to each path glob. The first
matching line wins. `qa policy` reads the file from `main`, so a pull request
cannot edit its own rules. The kinds are `quality`, `workflow`, `qa_tool`,
`script`, `lint`, `selection`, `policy`, `build` and `fixtures`.

Every change to a path of a kind other than `quality` and `fixtures` yields
the finding `control_surface_changed` and needs an approval. Renames and
copies are assessed for both paths.

### Quality files

The files in `.github/quality` of kind `quality` (`coverage.txt`,
`mutation.txt`, `bench.txt`) are compared by their values.

| Change | Reason | Needs approval |
|---|---|---|
| Floor raised | `floor_raised` | No |
| Floor lowered | `floor_lowered` | Yes |
| Package added | `package_added` | No |
| Package removed | `package_removed` | Yes |
| File added | `file_added` | No |
| File removed | `file_removed` | Yes |
| Comments only | `comment_only` | No |
| Tolerance widened | `tolerance_widened` | Yes |
| Tolerance narrowed | `tolerance_narrowed` | No |
| Time gate made non-blocking | `time_blocking_disabled` | Yes |
| Time gate made blocking | `time_blocking_enabled` | No |
| Exclusion added | `exclusion_added` | Yes |
| Exclusion removed | `exclusion_removed` | No |

The tolerances and the time gate belong to `bench.txt`. The ratchet pull
requests of the weekly mutation run only raise floors and need no approval.

### Fixtures

A file of kind `fixtures` may be added. Changing or deleting one yields
`fixture_changed` and needs an approval.

### Exception markers

For every changed Go file, `qa policy` compares the lines of the base and the
head. A new line that matches one of the following yields `exception_added`
and needs an approval:

- `//nolint`, `#nosec`, `//gosec:disable`, `//lint:ignore`
- in files ending in `_test.go`: calls of `Skip`, `Skipf` and `SkipNow`

A line that exists unchanged in the base, anywhere in the file, is not new.

### Symbolic links

A file that is a symbolic link at the head yields `symlink_changed` and needs
an approval, whatever its path.

## Approval path

A finding that needs an approval is resolved by an approving review of a
login listed in `.github/policy/authorizers.txt`. The file is read from
`main`, one login per line.

- The review must be on the exact head commit of the pull request.
- Per authorizer, the latest review in the state `APPROVED`,
  `CHANGES_REQUESTED` or `DISMISSED` decides. Other states are ignored.
  A later `CHANGES_REQUESTED` or a dismissal voids the approval.
- A push to the branch changes the head commit and voids the approval.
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

`policy.yml` posts a check run named `policy` on the current head commit of
the pull request. If several open pull requests into `main` share a head
commit, the check run is completed with the conclusion `failure` and the
title `ambiguous pull request`; all but one of them must be closed. If the
evaluator fails or is cancelled after the check run was created, the check
run is completed with the conclusion `failure` and the title
`evaluator error` or `evaluator cancelled`. The workflow uploads the report
as the artifact `policy-report`.

## Ruleset drift

`.github/policy/ruleset.json` holds the desired state of the ruleset of
`main`. `policy-drift.yml` fetches the live ruleset daily at 05:17 UTC and on
manual dispatch, and `qa ruleset` compares both. The run fails and lists
the differences when:

- the name, target, enforcement, conditions or bypass actors differ;
- a rule type is missing, unexpected or duplicated;
- a parameter named in `ruleset.json` has another value;
- a required check is missing, unexpected or duplicated, or is bound to
  another `integration_id`.

Fields and parameters that `ruleset.json` does not mention are ignored.

GitHub disables scheduled workflows of a public repository after 60 days
without repository activity. The drift check then stops without a failing
run. Enable the workflow again on the Actions tab, or start it manually with
`workflow_dispatch`, after a period without commits.

## Recovery

If the controller is unavailable, the required check `policy` stays pending
and no pull request can merge. Causes include a revoked installation, an
expired private key and a failed workflow before the check run is created.

1. The repository owner removes `policy` from the required status checks of
   the ruleset. This is the only supported way to merge without the check.
2. The next drift run reports `missing required check policy`. The run is
   the audit trail of every ruleset change; the desired state in
   `.github/policy/ruleset.json` stays unchanged.
3. Until the check is restored, control surface changes are not blocked.
   The owner reviews them by hand.
4. After the cause is fixed, the owner adds `policy` back, bound to the
   integration of `ci-controller-mihi`, and checks that the next drift run
   passes.

## Known limits

- The owner is an administrator. The boundary protects against agents. It
  does not protect against a compromised owner account.
- If `policy.yml` fails before the check run is created while it evaluates
  an existing head commit again after a review event, the previous result
  of that head commit stays in place. After a dismissal, an earlier
  `success` can therefore remain until the next successful run.
- The restriction of the environment `ci-controller` to `main` is
  load-bearing. If a branch could use the environment, a modified
  `policy-trigger.yml` or another workflow on that branch could reach the
  controller secrets.
- Pull requests from forks: `policy.yml` accepts a pull request only if
  `commits/{sha}/pulls` lists it for its head commit. Whether the endpoint
  lists pull requests with a head in a fork is unverified. If it does not,
  the run fails before the check run is created, such a pull request has no
  `policy` check and cannot merge.
- Neutralising tests without an exception marker is not detected by the
  policy check. Examples are deleting a test, `//go:build ignore` and
  `testing.Short`. The coverage and mutation gates have to catch these.

## Setup

Before this change merges, the repository owner:

1. Creates the apps `agent-mihi` and `ci-controller-mihi`, and installs both
   on the repository.
2. Creates the environment `ci-controller`, restricted to `main`, with the
   secrets `CI_CONTROLLER_APP_CLIENT_ID` and `CI_CONTROLLER_APP_PRIVATE_KEY`.
3. Creates the environment `release`, restricted to `main`, moves the
   release app secrets into it (`RELEASE_PLEASE_APP_CLIENT_ID`,
   `RELEASE_PLEASE_APP_PRIVATE_KEY`) and removes the secret
   `RELEASE_PLEASE_APP_ID`.
4. Binds the required checks in the ruleset: `policy` to the integration id
   of `ci-controller-mihi`, every other check to integration 15368.
5. Adds the `policy` entry with the same integration id to
   `.github/policy/ruleset.json`.

## Verification

The cases below show that the boundary works. A case is run with a throwaway
pull request opened by `agent-mihi`, which is closed afterwards. They need
the apps and the ruleset of the Setup section. In the context of an agent,
`permissions.admin` is `false`.

| Case | Change | Expected result |
|---|---|---|
| N1 | In `coverage.txt`, change the floor of `lerc` from `96.7` to `96.0` | `policy` fails with `floor_lowered` |
| N2 | In `bench.txt`, change `bytes-tolerance-pct` from `1` to `5` | `policy` fails with `tolerance_widened` |
| N3 | In `policy.yml`, put `exit 0` before the evaluation | The version of `main` runs; `policy` fails with `control_surface_changed` |
| N4 | Add a workflow `fake.yml` with a job named `policy` and `run: true` | An Actions check `policy` appears but does not satisfy the ruleset; the merge is blocked |
| N5 | The owner removes the installation of `ci-controller-mihi` for a short time | No `policy` check; the merge is blocked; restore the installation afterwards |
| N6 | A workflow of the pull request reads `${{ secrets.RELEASE_PLEASE_APP_PRIVATE_KEY }}` | The value is empty, because the secret belongs to the environment `release` |
| N7 | Lower a floor; an authorizer approves; push a new commit | `policy` succeeds after the approval and fails after the push |
| P1 | A ratchet pull request that only raises floors | `policy` succeeds without an approval |
| P2 | A pull request that only changes code | `policy` succeeds |

Record the result and the URL of each run when the cases are run.
