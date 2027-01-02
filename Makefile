# Development tasks. Tools run with pinned versions through `go run`, so
# nothing has to be installed besides Go.

GOLANGCI_LINT_VERSION ?= v2.15.0
GOVULNCHECK_VERSION   ?= v1.10.0
GREMLINS_VERSION      ?= v0.6.0
CYCLONEDX_VERSION     ?= v1.12.0
GO_LICENSES_VERSION   ?= v2.0.1
X_EXP_VERSION         ?= v0.0.0-20261128033645-f63ec7c7eed0
# Licenses dependencies may use: compatible with distributing the module under
# the Apache License 2.0 (no GPL, LGPL, AGPL, SSPL or unknown licenses).
ALLOWED_LICENSES      ?= Apache-2.0,MIT,BSD-2-Clause,BSD-3-Clause,ISC,Zlib,CC0-1.0,Unlicense,MPL-2.0
FUZZTIME              ?= 1m
# Packages with test files; go test -cover needs the covdata tool for the
# others, which a toolchain downloaded through GOTOOLCHAIN may lack.
TESTED_PACKAGES = $$(go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./...)
# Directory with the mutation-<package>.json reports and metadata of a full
# run, the directory with the reports of earlier full runs (one subdirectory
# <run id>-<head commit> each), the number of comparable measurements a raise
# needs and the points below their minimum the mutation floors are set to;
# see .github/quality/mutation.txt.
MUTATION_REPORTS      ?= .
MUTATION_HISTORY      ?=
MUTATION_CONFIRM      ?= 3
MUTATION_MARGIN       ?=
# Base of make bench-compare, mutation-changed and the staged checks.
BASE                  ?= main

QA = go -C tools/qa run .
# Coverage of the packages with tests; TestExternalCorpus needs gdalinfo and
# the downloaded corpus and does not run in CI.
MEASURE_COVERAGE = go test -count=1 -skip '^TestExternalCorpus$$' -coverprofile=coverage.out $(TESTED_PACKAGES)
COVERAGE_ARGS = -profile "$(CURDIR)/coverage.out" -baseline "$(CURDIR)/.github/quality/coverage.txt" \
	-packages "$$(go list ./...)" -tested "$(TESTED_PACKAGES)"
# With QA_REPORT=FILE, the gate of make coverage, make ratchet (the mutation
# floors) and make bench-compare also writes its report for the checked-out
# commit to FILE (docs/qa-report-schema.md).
REPORT_ARGS = $(if $(QA_REPORT),-report "$(abspath $(QA_REPORT))" -commit "$$(git rev-parse HEAD)")

.PHONY: all test race lint vuln licenses fuzz mutation sbom apicheck coverage ratchet bench-compare mutation-changed \
	fmt-check vet build qa-test check-fast check-changed check check-deep architecture

all: test lint vuln licenses

# Staged checks (CONTRIBUTING.md, Staged checks): check-changed includes
# check-fast. check-fast and check-changed test only the
# packages that the changes since BASE select (scripts/check-changed.sh).

check-fast: fmt-check vet build qa-test ## Formatting, vet, build, tools/qa tests, short tests of the selected packages, policy preview
	bash scripts/check-changed.sh fast "$(BASE)"

check-changed: check-fast ## check-fast, race tests of the selected packages and the coverage gate
	bash scripts/check-changed.sh race "$(BASE)"
	$(MAKE) --no-print-directory coverage

check: test race coverage apicheck architecture lint vuln licenses ## Correctness: all tests, race, coverage, API, architecture, lint, vulnerabilities, licenses

# Differential testing joins this tier when it exists (CI-010, Phase 3).
check-deep: mutation-changed bench-compare ## Deep validation: mutation testing of the selected packages and benchmarks against BASE

fmt-check: ## Fail if a Go file is not gofmt formatted
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then echo "gofmt needed on: $$unformatted"; exit 1; fi

vet: ## Run go vet
	go vet ./...

build: ## Build all packages
	go build ./...

qa-test: ## Vet and test the tools/qa module and the download of the external corpus
	go -C tools/qa vet ./...
	go -C tools/qa test -count=1 ./...
	bash scripts/fetch_test.sh
	bash scripts/seal_test.sh

test: ## Run all tests
	go test -count=1 ./...

race: ## Run all tests with the race detector
	go test -race -count=1 ./...

lint: ## Run golangci-lint (includes gosec)
	go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run ./...

vuln: ## Report known vulnerabilities reachable from the code
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

licenses: ## Fail if a dependency has a license outside ALLOWED_LICENSES
	go run github.com/google/go-licenses/v2@$(GO_LICENSES_VERSION) check ./... --allowed_licenses=$(ALLOWED_LICENSES)

# The targets come from scripts/fuzz-targets.sh, so a new fuzz target runs
# without a change here.
fuzz: ## Run every fuzz target for FUZZTIME
	@targets=$$(bash scripts/fuzz-targets.sh) || exit 1; \
	printf '%s\n' "$$targets" | sed -E 's/^\{"package":"([^"]+)","target":"([^"]+)"\}$$/\1 \2/' | \
	while read -r pkg target; do \
		echo "go test -run='^\$$' -fuzz='^$$target\$$' -fuzztime=$(FUZZTIME) ./$$pkg"; \
		go test -run='^$$' -fuzz="^$$target\$$" -fuzztime=$(FUZZTIME) "./$$pkg" < /dev/null || exit 1; \
	done

sbom: ## Write the CycloneDX SBOM of the module to sbom.cdx.json
	go run github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@$(CYCLONEDX_VERSION) mod -licenses -json -output sbom.cdx.json .

mutation: ## Mutation testing per package with the thresholds in .github/quality/mutation.txt
	bash scripts/mutation.sh

mutation-changed: ## Mutation testing of the packages that the changes since BASE (default main) select
	git diff --name-status -M -z "$(BASE)"...HEAD > changes.z
	pkgs=$$($(QA) select -changes "$(CURDIR)/changes.z" -rules "$(CURDIR)/.github/quality/mutation-select.txt" \
		-baseline "$(CURDIR)/.github/quality/mutation.txt" -module "$(CURDIR)" -out "$(CURDIR)/selection.json") && \
	if [ -z "$$pkgs" ]; then echo "No package selected."; else bash scripts/mutation.sh $$pkgs; fi

# The commands of the CI job architecture (docs/ci-policy.md, Architecture
# rules): the module builds and tests without cgo, and the imports of a cgo
# build of the host and of builds without cgo for three GOOS values follow
# .github/quality/imports.txt.
architecture: ## Build and test without cgo and check the imports against .github/quality/imports.txt
	CGO_ENABLED=0 go build ./...
	CGO_ENABLED=0 go test -short -count=1 ./...
	CGO_ENABLED=1 go list -json ./... > packages.json
	for goos in linux windows darwin; do GOOS=$$goos CGO_ENABLED=0 go list -json ./... >> packages.json || exit 1; done
	$(QA) imports -config "$(CURDIR)/.github/quality/imports.txt" -list "$(CURDIR)/packages.json" $(REPORT_ARGS)

apicheck: ## Fail on incompatible API changes since the last release without a breaking change marker
	APIDIFF_VERSION=$(X_EXP_VERSION) bash scripts/apicheck.sh

coverage: ## Check the statement coverage per package against .github/quality/coverage.txt
	$(MEASURE_COVERAGE)
	$(QA) coverage $(COVERAGE_ARGS) $(REPORT_ARGS)

ratchet: ## Raise the floors in .github/quality to the measurements (MUTATION_REPORTS, MUTATION_HISTORY, MUTATION_CONFIRM, MUTATION_MARGIN)
	$(if $(MUTATION_MARGIN),,$(error MUTATION_MARGIN is required))
	@test -d "$(MUTATION_REPORTS)" || { echo "MUTATION_REPORTS: no such directory: $(MUTATION_REPORTS)"; exit 1; }
	$(MEASURE_COVERAGE)
	$(QA) coverage -update $(COVERAGE_ARGS)
	$(QA) mutation -reports "$$(cd "$(MUTATION_REPORTS)" && pwd)" -sha "$$(git rev-parse HEAD)" \
		$(if $(MUTATION_HISTORY),-history "$(abspath $(MUTATION_HISTORY))") -confirm $(MUTATION_CONFIRM) \
		-margin $(MUTATION_MARGIN) -baseline "$(CURDIR)/.github/quality/mutation.txt" $(REPORT_ARGS)

bench-compare: ## Compare the benchmarks with BASE (default main) against .github/quality/bench.txt
	QA_REPORT="$(if $(QA_REPORT),$(abspath $(QA_REPORT)))" bash scripts/bench-compare.sh "$(BASE)"
