# Contributing

Thank you for your interest in improving geotiff.

## Reporting problems

Open an issue with the file (or a link to it) and the output you expected.
`gdalinfo -checksum file.tif` from GDAL is a good reference for what a file
should decode to. Security issues are reported privately, see
[SECURITY.md](SECURITY.md).

## Changes

- Run `make test lint vuln` before submitting; changes to the decoding
  pipeline should also pass `make race` and `make fuzz`. `make mutation`
  runs the mutation tests that CI runs weekly.
- New features need tests. Decoding changes are verified against GDAL: add a
  case to `testdata/gen.py` and regenerate the fixtures as described in
  [Reference fixtures](#reference-fixtures).
- Write code, comments and documentation in English.

## Reference fixtures

The GDAL corpus (`testdata/gdal`), the PROJ reference points
(`crs/testdata/reference.csv`), the LERC blobs (`lerc/testdata/gen`,
`lerc/testdata/esri/expected.json`) and the CCITT corpus
(`internal/ccitt/testdata`) are produced by the generators next to them.
They are regenerated only in the pinned reference environment, never with
locally installed tools:

```sh
scripts/reference-env.sh scripts/regen.sh .regen
```

`scripts/reference-env.sh` runs a command in the container image named in
`.github/quality/reference-env.txt`, pinned by digest and platform
(`linux/amd64`, emulated on other hosts), with the packages listed there and
in `testdata/requirements.txt`. PROJ has no optional grids there, so
datum shifts such as OSGB36 or NAD83 use a Helmert transformation; the
probes of `british_grid.tif` and `userdefined_lcc_usft.tif` lie about 1.8 m
and 0.5 m from a grid-based result. It needs Docker or Podman. Only the
preparation of the image has network access; the generators run without it.
`scripts/regen.sh` writes all four corpora into the given directory, which
must be new or empty, in the same layout as the repository, together with
`versions.json`, the tool versions it found. Copy the results over the
committed files and explain every changed reference value in the pull
request. Two runs in the same environment produce identical output. Changing
the environment requires a pull request of its own that regenerates the
fixtures. The CI job `differential` repeats the regeneration for every pull
request and fails when a committed fixture differs from it, or when a new
fixture is neither written by a generator nor listed in
`.github/quality/differential.txt` (`docs/ci-policy.md`, Differential
testing).

## External corpus

The external corpus (GDAL autotest files, libtiff test images and OSGeo
GeoTIFF samples) and the extended corpus are not committed. The scheduled
workflow `differential.yml` tests them weekly (`docs/ci-policy.md`,
External corpus). `testdata/fetch.sh` downloads the external corpus into
`testdata/external` and checks every file against
`testdata/external.sha256`; the checksums make the download independent
of the environment, so it runs on the host:

```sh
sh testdata/fetch.sh
```

`TestExternalCorpus` and `TestExtendedCorpus` need GDAL 3.13.2 on `PATH`
and are skipped without it, unless `GEOTIFF_REQUIRE_EXTERNAL=1` is set,
as in the workflow. To run them as the workflow does, generate the
extended corpus in the reference environment and run a test binary built
for it there (the library needs no cgo, so the binary cross-compiles):

```sh
scripts/reference-env.sh python3 -I testdata/gen.py --extended --seed 42 --out .extended
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o .refenv-bin/geotiff.test .
scripts/reference-env.sh env GEOTIFF_REQUIRE_EXTERNAL=1 GEOTIFF_EXTENDED_DIR=/repo/.extended \
    .refenv-bin/geotiff.test -test.run '^(TestExternalCorpus|TestExtendedCorpus)$' -test.v
```

A deviation in the gate report of the workflow names its seed; the same
seed in the same environment gives the same extended corpus.

`testdata/external.expected` holds the outcome of every file of the
external corpus in the reference environment. After a change of the
corpus or of the library that changes an outcome, regenerate it with the
same test binary and explain every change in the pull request:

```sh
scripts/reference-env.sh env GEOTIFF_EXTERNAL_EXPECTED_OUT=/repo/testdata/external.expected \
    .refenv-bin/geotiff.test -test.run '^TestExternalCorpus$'
```

## Staged checks

The Makefile groups the checks in four tiers, from fast to thorough. CI
runs the same scripts and tool versions; some CI steps call these targets
directly.

| Target | Contents |
|---|---|
| `make check-fast` | `gofmt`, `go vet`, `go build`, the tests of `tools/qa`, `go test -short` of the selected packages and a preview of the policy check |
| `make check-changed BASE=main` | `check-fast`, `go test -race` of the selected packages and `make coverage` |
| `make check` | all tests, race tests, coverage, API compatibility, the architecture rules, lint, vulnerabilities and dependency licenses |
| `make check-deep` | `make mutation-changed` and `make bench-compare` against `BASE`; differential testing will be added here |

`BASE` defaults to `main`. The selected packages are those that `qa
select` chooses for the tracked files changed between the merge base of
`BASE` and `HEAD` and the working tree, with the rules of
`.github/quality/mutation-select.txt`; uncommitted changes count. Only
packages listed in `.github/quality/mutation.txt` can be selected.

The policy preview runs `qa policy` on the commits since the merge base,
with the surfaces file of the merge base, no reviews and no authorizers.
It lists the changes that will need an approving review of an authorizer
and ends with `policy: NEEDS APPROVAL`, but it does not fail
`check-fast`: a local run cannot provide the approval, and the required
check `policy` enforces it on the pull request. Failing here would make
every legitimate change of a control surface fail locally. An error of
`qa policy` itself fails `check-fast`.

Measured run times of these targets and of the CI jobs are recorded in
[docs/ci-timings.md](docs/ci-timings.md).

## Commit messages

Commit messages follow [Conventional Commits](https://www.conventionalcommits.org):
`<type>(<optional scope>): <description>`, for example
`fix(codec): handle truncated LZW strips`. Allowed types are `build`,
`chore`, `ci`, `docs`, `feat`, `fix`, `perf`, `refactor`, `revert`, `style`
and `test`; a `!` after the type, or a `BREAKING CHANGE:` footer, marks a
breaking change. A commit that changes the exported API incompatibly must
carry this marker. CI checks every commit with commitlint
(`.commitlintrc.yml`).

## Pull requests

Every commit of a pull request reaches `main` unchanged, so each one has to
stand on its own as a Conventional Commit. Before the merge the branch must
be rebased onto the current `main` (locally with `git rebase`, or with
"Update branch" and "Update with rebase" on GitHub); merging `main` into the
branch fails the `rebased` check. Pull requests are merged with a merge
commit; squash merges are disabled.

## Quality gates

Pull requests are checked against the floors and tolerances in
`.github/quality`: coverage per package (`make coverage`), mutation testing
of the changed packages (`make mutation`), API compatibility with the latest
release (`make apicheck`) and benchmarks against the base
(`make bench-compare BASE=main`). The floors rise automatically after the
weekly full mutation run. Mutation testing on pull requests also runs for
changed tests, fixtures and QA configuration; `qa select` chooses the
packages (rules in `.github/quality/mutation-select.txt`).

Lowering a floor, widening a tolerance or changing any other control surface
(`.github/policy/surfaces.txt`) needs an approving review of an authorizer,
as described in [docs/ci-policy.md](docs/ci-policy.md). The reason still
belongs in the commit message.

## Code derived from other projects

The library must stay free of cgo and bindings to C, C++ or Rust. Code that
is translated from or closely follows another project's source must keep that
project's license: add a header comment naming the origin, copyright and
license (see `crs/sterea.go` for an example), list it in [NOTICE](NOTICE),
add the license text to [LICENSES](LICENSES) and register the file in
`derivedFiles` in `licensing_test.go`; the test fails when one of these is
missing.

New dependencies must use a license compatible with the Apache License 2.0;
`make licenses` (and CI) rejects everything outside the list in the
Makefile, in particular GPL, LGPL and AGPL.

## License

By contributing you agree that your contributions are licensed under the
[Apache License 2.0](LICENSE).
