# Development tasks. Tools run with pinned versions through `go run`, so
# nothing has to be installed besides Go.

GOLANGCI_LINT_VERSION ?= v2.15.0
GOVULNCHECK_VERSION   ?= v1.10.0
GREMLINS_VERSION      ?= v0.6.0
CYCLONEDX_VERSION     ?= v1.12.0
FUZZTIME              ?= 1m

.PHONY: all test race lint vuln fuzz mutation sbom

all: test lint vuln

test: ## Run all tests
	go test -count=1 ./...

race: ## Run all tests with the race detector
	go test -race -count=1 ./...

lint: ## Run golangci-lint (includes gosec)
	go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run ./...

vuln: ## Report known vulnerabilities reachable from the code
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

fuzz: ## Run every fuzz target for FUZZTIME
	go test -run=^$$ -fuzz=^FuzzOpen$$ -fuzztime=$(FUZZTIME) .
	go test -run=^$$ -fuzz=^FuzzLZW$$ -fuzztime=$(FUZZTIME) ./codec
	go test -run=^$$ -fuzz=^FuzzDecode$$ -fuzztime=$(FUZZTIME) ./lerc
	go test -run=^$$ -fuzz=^FuzzDecode$$ -fuzztime=$(FUZZTIME) ./internal/ccitt

sbom: ## Write the CycloneDX SBOM of the module to sbom.cdx.json
	go run github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@$(CYCLONEDX_VERSION) mod -licenses -json -output sbom.cdx.json .

mutation: ## Mutation testing per package with the thresholds in scripts/mutation.sh
	bash scripts/mutation.sh
