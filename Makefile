GO ?= go
BASE ?= HEAD
ATAGO ?= atago
CLI_ARTIFACTS ?= plan/verify/cli-artifacts
E2E_ARTIFACTS ?= $(CURDIR)/plan/verify/e2e-artifacts
GOLANGCI_LINT ?= golangci-lint
ATAGO_VERSION ?= latest
.PHONY: test coverage coverage-unit coverage-e2e coverage-e2e-cli coverage-e2e-wayland coverage-merge lint build build-cover e2e e2e-cli e2e-cli-core e2e-wayland e2e-windows e2e-macos deadcode dupl complexity arch atago-vocabulary website website-serve
# Extra go build flags for bin/kago; build-cover and make coverage set them.
BUILD_FLAGS ?=
# Extra go test flags and test-binary arguments for make e2e.
E2E_TEST_FLAGS ?=
E2E_TEST_ARGS ?=
COVERAGE_DIR := $(CURDIR)/.coverage
# Every package of the module except two outside the kago binary: the
# application the GUI tests drive, a fixture, and kagodev, the command that
# runs the repository-rule tests (it has none of its own and no test reaches a
# main package).
COVER_PKGS = $(shell $(GO) list ./... | grep -v -e '/internal/dev/testapp$$' -e '/cmd/internal/kagodev$$' | paste -sd, -)
COVER_FLAGS = -cover -covermode=atomic -coverpkg=$(COVER_PKGS)

test:
	$(GO) test ./...
# Merged unit, make e2e and make e2e-cli coverage into cover.out, which
# .octocov.yml reports. The tests and every bin/kago they start are cover
# builds writing binary coverage data under $(COVERAGE_DIR)/data; CI adds the
# data of thirdparty.yml and rosier.yml there before coverage-merge. Needs
# what make e2e and make e2e-cli need. bin/kago is rebuilt plain afterwards.
coverage:
	rm -rf $(COVERAGE_DIR)/data
	$(MAKE) coverage-unit $(addprefix coverage-,$(COVER_E2E))
	$(MAKE) build
	$(MAKE) coverage-merge
# The parts of make coverage, which coverage.yml runs as parallel jobs. Each
# writes its data to $(COVERAGE_DIR)/data/<part>.
COVER_E2E = e2e e2e-cli e2e-wayland
coverage-unit:
	mkdir -p $(COVERAGE_DIR)/data/unit
	$(GO) test -count=1 $(COVER_FLAGS) ./... -args -test.gocoverdir=$(COVERAGE_DIR)/data/unit
$(addprefix coverage-,$(COVER_E2E)): coverage-%:
	mkdir -p $(COVERAGE_DIR)/data/$*
	GOCOVERDIR=$(COVERAGE_DIR)/data/$* $(MAKE) $* CLI_PARALLEL=1 BUILD_FLAGS='$(COVER_FLAGS)' E2E_TEST_FLAGS='$(COVER_FLAGS)' E2E_TEST_ARGS='-args -test.gocoverdir=$(COVERAGE_DIR)/data/$*'
# Merge every coverage data directory under $(COVERAGE_DIR)/data into cover.out.
coverage-merge:
	rm -rf $(COVERAGE_DIR)/merged
	mkdir -p $(COVERAGE_DIR)/merged
	$(GO) tool covdata merge -i=$$(find $(COVERAGE_DIR)/data -name 'covmeta.*' -printf '%h\n' | sort -u | paste -sd, -) -o=$(COVERAGE_DIR)/merged
	$(GO) tool covdata textfmt -i=$(COVERAGE_DIR)/merged -o=cover.out
	$(GO) tool cover -func=cover.out | tail -n 1
build:
	$(GO) build $(BUILD_FLAGS) -o bin/kago ./cmd/kago
# A bin/kago that writes coverage data to $$GOCOVERDIR, which must be set.
build-cover:
	$(MAKE) build BUILD_FLAGS='$(COVER_FLAGS)'
e2e: build
	$(GO) build -o bin/kago-testapp ./internal/dev/testapp
	KAGO_E2E_ARTIFACTS=$(E2E_ARTIFACTS) KAGO_BIN=$(CURDIR)/bin/kago KAGO_TESTAPP=$(CURDIR)/bin/kago-testapp $(GO) test -tags=e2e -count=1 -timeout=5m -skip '^TestWayland' $(E2E_TEST_FLAGS) ./internal/dev/integration $(E2E_TEST_ARGS)
lint: arch deadcode dupl complexity
	KAGO_LINT_TOOLS=1 $(GO) tool kagodev lint
	$(GO) tool kagodev scan-shots
	$(GOLANGCI_LINT) run ./...
	GOOS=windows $(GOLANGCI_LINT) run ./...
	GOOS=darwin $(GOLANGCI_LINT) run ./...
	$(GOLANGCI_LINT) fmt --diff
	$(GO) mod tidy -diff
	$(GO) -C tools mod tidy -diff
	@if [ -d .github/workflows ]; then actionlint && zizmor --offline .github; fi
# go-arch-lint loads the packages of one system, so the levels are checked
# for the Linux, the Windows and the macOS builds; the tool is built for this
# machine.
arch:
	$(GO) build -modfile=tools/go.mod -o bin/go-arch-lint github.com/fe3dback/go-arch-lint
	bin/go-arch-lint check
	GOOS=windows bin/go-arch-lint check
	GOOS=darwin bin/go-arch-lint check
deadcode:
	$(GO) tool kagodev deadcode
# Copies between the product sources of every system at once, which
# golangci-lint's dupl, one system's build at a time, does not compare.
dupl:
	$(GO) tool kagodev dupl
complexity:
	$(GOLANGCI_LINT) run -c .golangci-complexity.yml --new-from-merge-base=$(BASE) ./...
	GOOS=windows $(GOLANGCI_LINT) run -c .golangci-complexity.yml --new-from-merge-base=$(BASE) ./...
	GOOS=darwin $(GOLANGCI_LINT) run -c .golangci-complexity.yml --new-from-merge-base=$(BASE) ./...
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

# Cover builds of kago run one at a time: two finishing together raced on the
# coverage metadata file and one failed to rename its own temporary file
# (coverage.yml run 48957228377).
CLI_PARALLEL ?= 4
e2e-cli-core: build
	$(ATAGO) run --parallel $(CLI_PARALLEL) --artifacts-dir $(CLI_ARTIFACTS)/cli e2e/atago/cli.atago.yaml

# The native Wayland driver under headless sway; needs sway and foot. The
# integration tests run the Wayland tests and the X11 ones that hold for both
# drivers against the test application's Wayland client.
WAYLAND_ARTIFACTS ?= $(CURDIR)/plan/verify/wayland-artifacts
# "snapshot update" approves instead of comparing.
WAYLAND_RUN ?= run
WAYLAND_E2E = ^(TestWayland.*|TestHeadless(Contracts|AnimationAfterInput|ApplicationExit|Exec|BusyApplicationReadsInputLate|Stop|DoubleClickGap|Measurements|ActiveWhileSubjectHidden|InputThatHidesTheSubject|FenceReachesTheFocusedHelper|WindowLifecycle|LateReactionToInput))$$
e2e-wayland: build
	$(GO) build -o bin/kago-testapp ./internal/dev/testapp
	bin/kago $(WAYLAND_RUN) --display wayland --debug-steps --artifacts-dir $(WAYLAND_ARTIFACTS) e2e/wayland/foot.kago.yaml
	KAGO_E2E_DISPLAY=wayland KAGO_E2E_ARTIFACTS=$(WAYLAND_ARTIFACTS)/integration KAGO_BIN=$(CURDIR)/bin/kago KAGO_TESTAPP=$(CURDIR)/bin/kago-testapp $(GO) test -tags=e2e -count=1 -timeout=8m -run '$(WAYLAND_E2E)' $(E2E_TEST_FLAGS) ./internal/dev/integration $(E2E_TEST_ARGS)

# The Windows driver on the interactive desktop of a Windows machine, as on
# the windows-2025 runner; it takes over the keyboard and mouse while it
# runs, so use a CI runner, a virtual machine or Windows Sandbox. Run it from
# Git Bash. WINDOWS_ROOT is the repository as a Windows path with forward
# slashes, which the specs and Go read alike. The driver's package tests and
# the integration tests that hold on Windows run against the test
# application's Win32 client; e2e/driver.kago.yaml is approved and compared
# again with every frame kept, as evidence of what real input did. The tests
# run verbose, so the log shows which ran and which skipped.
WINDOWS_ROOT ?= $(shell cygpath -m '$(CURDIR)' 2>/dev/null || echo '$(CURDIR)')
WINDOWS_ARTIFACTS ?= $(WINDOWS_ROOT)/plan/verify/windows-artifacts
WINDOWS_E2E = ^(TestWindows.*|TestHeadless(Contracts|AnimationAfterInput|ApplicationExit|Exec|Stop|DoubleClickGap|Measurements|MeasuredAnimation|NoVisibleChangeMeasurement|BusyApplicationReadsInputLate|WindowLifecycle|SubjectWindow|ActiveWhileSubjectHidden|InputThatHidesTheSubject))$$
e2e-windows:
	$(GO) build $(BUILD_FLAGS) -o bin/kago.exe ./cmd/kago
	$(GO) build -ldflags=-H=windowsgui -o bin/kago-testapp.exe ./internal/dev/testapp
	KAGO_TESTAPP=$(WINDOWS_ROOT)/bin/kago-testapp.exe $(GO) test -v -count=1 $(E2E_TEST_FLAGS) ./internal/driver/windows $(E2E_TEST_ARGS)
	$(GO) test -v -count=1 -run '^Test(FileWait|Observe|Idle|ProbeHeld)' $(E2E_TEST_FLAGS) ./internal/engine $(E2E_TEST_ARGS)
	$(GO) test -v -count=1 -run 'Windows' $(E2E_TEST_FLAGS) ./internal/cli ./internal/process ./internal/fsutil $(E2E_TEST_ARGS)
	rm -rf '$(WINDOWS_ARTIFACTS)/driver' && mkdir -p '$(WINDOWS_ARTIFACTS)/driver'
	sed 's|command: kago-testapp|command: $(WINDOWS_ROOT)/bin/kago-testapp.exe|' e2e/driver.kago.yaml > '$(WINDOWS_ARTIFACTS)/driver/driver.kago.yaml'
	cp e2e/displays.kago-vars.yaml '$(WINDOWS_ARTIFACTS)/driver/'
	bin/kago.exe snapshot update --debug-steps --keep-shots --artifacts-dir '$(WINDOWS_ARTIFACTS)/driver/approve' '$(WINDOWS_ARTIFACTS)/driver/driver.kago.yaml'
	bin/kago.exe run --debug-steps --keep-shots --artifacts-dir '$(WINDOWS_ARTIFACTS)/driver/run' '$(WINDOWS_ARTIFACTS)/driver/driver.kago.yaml'
	KAGO_E2E_ARTIFACTS=$(WINDOWS_ARTIFACTS)/integration KAGO_BIN=$(WINDOWS_ROOT)/bin/kago.exe KAGO_TESTAPP=$(WINDOWS_ROOT)/bin/kago-testapp.exe $(GO) test -v -tags=e2e -count=1 -timeout=12m -run '$(WINDOWS_E2E)' $(E2E_TEST_FLAGS) ./internal/dev/integration $(E2E_TEST_ARGS)

# The macOS driver on the desktop of the logged-in user, as on the macos-15
# runner; it takes over the keyboard and mouse while it runs, so use a CI
# runner or a virtual machine. kago, the terminal or the shell that runs it
# needs the Accessibility and Screen Recording permissions, which the runner
# grants to bash and osascript. The integration tests that hold on macOS run
# against the test application's Cocoa client; e2e/driver.kago.yaml is
# approved and compared again with every frame kept, as evidence of what
# real input did. The tests run verbose, so the log shows which ran and
# which skipped.
MACOS_ARTIFACTS ?= $(CURDIR)/plan/verify/macos-artifacts
MACOS_E2E = ^(TestMacOS.*|TestHeadless(Contracts|AnimationAfterInput|ApplicationExit|Exec|Stop|DoubleClickGap|Measurements|MeasuredAnimation|NoVisibleChangeMeasurement|BusyApplicationReadsInputLate|WindowLifecycle|SubjectWindow|ActiveWhileSubjectHidden|InputThatHidesTheSubject))$$
e2e-macos:
	$(GO) build $(BUILD_FLAGS) -o bin/kago ./cmd/kago
	$(GO) build -o bin/kago-testapp ./internal/dev/testapp
	KAGO_TESTAPP=$(CURDIR)/bin/kago-testapp $(GO) test -count=1 $(E2E_TEST_FLAGS) ./internal/driver/macos ./internal/cli ./internal/process $(E2E_TEST_ARGS)
	rm -rf '$(MACOS_ARTIFACTS)/driver' && mkdir -p '$(MACOS_ARTIFACTS)/driver'
	sed 's|command: kago-testapp|command: $(CURDIR)/bin/kago-testapp|' e2e/driver.kago.yaml > '$(MACOS_ARTIFACTS)/driver/driver.kago.yaml'
	cp e2e/displays.kago-vars.yaml '$(MACOS_ARTIFACTS)/driver/'
	KAGO_E2E_ARTIFACTS=$(MACOS_ARTIFACTS)/integration KAGO_BIN=$(CURDIR)/bin/kago KAGO_TESTAPP=$(CURDIR)/bin/kago-testapp $(GO) test -v -tags=e2e -count=1 -timeout=12m -run '$(MACOS_E2E)' $(E2E_TEST_FLAGS) ./internal/dev/integration $(E2E_TEST_ARGS)
	bin/kago snapshot update --debug-steps --keep-shots --artifacts-dir '$(MACOS_ARTIFACTS)/driver/approve' '$(MACOS_ARTIFACTS)/driver/driver.kago.yaml'
	bin/kago run --debug-steps --keep-shots --artifacts-dir '$(MACOS_ARTIFACTS)/driver/run' '$(MACOS_ARTIFACTS)/driver/driver.kago.yaml'

e2e-cli: e2e-cli-core
	$(GO) build -o bin/kago-testapp ./internal/dev/testapp
	KAGO_GUI_EVIDENCE=$(abspath $(CLI_ARTIFACTS))/gui-kago $(ATAGO) run --parallel 1 --artifacts-dir $(CLI_ARTIFACTS)/gui e2e/atago/gui.atago.yaml

.PHONY: thirdparty
thirdparty: build
	$(GO) test ./internal/dev/hygiene -run Thirdparty -count=1
	PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s e2e/thirdparty -p '*_test.py'
	PYTHONDONTWRITEBYTECODE=1 python3 e2e/thirdparty/run.py --app "$(APP)"
