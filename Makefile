GO ?= go
BASE ?= HEAD
ATAGO ?= atago
CLI_ARTIFACTS ?= plan/verify/cli-artifacts
E2E_ARTIFACTS ?= $(CURDIR)/plan/verify/e2e-artifacts
GOLANGCI_LINT ?= golangci-lint
ATAGO_VERSION ?= latest
.PHONY: test coverage lint build e2e e2e-cli e2e-cli-core deadcode complexity arch atago-vocabulary website website-serve

test:
	$(GO) test ./...
# Unit-test coverage into cover.out, which .octocov.yml reports.
coverage:
	$(GO) test -count=1 -coverprofile=cover.out ./...
build:
	$(GO) build -o bin/kago ./cmd/kago
e2e: build
	$(GO) build -o bin/kago-testapp ./internal/dev/testapp
	KAGO_E2E_ARTIFACTS=$(E2E_ARTIFACTS) KAGO_BIN=$(CURDIR)/bin/kago KAGO_TESTAPP=$(CURDIR)/bin/kago-testapp $(GO) test -tags=e2e -count=1 -timeout=5m ./internal/dev/integration
lint: arch deadcode complexity
	KAGO_LINT_TOOLS=1 $(GO) tool kagodev lint
	$(GO) tool kagodev scan-shots
	$(GOLANGCI_LINT) run ./...
	$(GOLANGCI_LINT) fmt --diff
	$(GO) mod tidy -diff
	$(GO) -C tools mod tidy -diff
	@if [ -d .github/workflows ]; then actionlint && zizmor --offline .github/workflows; fi
arch:
	$(GO) tool -modfile=tools/go.mod go-arch-lint check
deadcode:
	$(GO) tool kagodev deadcode
complexity:
	$(GOLANGCI_LINT) run -c .golangci-complexity.yml --new-from-merge-base=$(BASE) ./...
	$(GOLANGCI_LINT) run -c .golangci-complexity.yml ./internal/spec/... ./internal/engine/...

# Build the documentation website into website/public and check that every
# generated entry reached it (requires hugo on PATH; not part of make test).
website:
	PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s website/tools -p 'test_*.py'
	cd website && hugo --gc --minify --cleanDestinationDir
	python3 -I website/tools/check-site.py

website-serve:
	cd website && hugo server

# Refresh the atago vocabulary snapshot the K023 alignment rule compares against.
atago-vocabulary:
	$(GO) tool kagodev atago-vocabulary $(ATAGO_VERSION)

e2e-cli-core: build
	$(ATAGO) run --parallel 4 --artifacts-dir $(CLI_ARTIFACTS)/cli e2e/atago/cli.atago.yaml

e2e-cli: e2e-cli-core
	$(GO) build -o bin/kago-testapp ./internal/dev/testapp
	$(ATAGO) run --parallel 1 --artifacts-dir $(CLI_ARTIFACTS)/gui e2e/atago/gui.atago.yaml

.PHONY: thirdparty
thirdparty: build
	$(GO) test ./internal/dev/hygiene -run Thirdparty -count=1
	PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s e2e/thirdparty -p '*_test.py'
	PYTHONDONTWRITEBYTECODE=1 python3 e2e/thirdparty/run.py --app "$(APP)"
