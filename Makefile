.PHONY: build build-windows serve install test test-install check check-full fmt-check lint-go deadcode lint-web test-web check-web provider-add memory-eval skill-eval docs-serve docs-build

# The build version comes from the VERSION file. A checkout without one builds
# as "dev", and "dev" turns the update check off.
VERSION ?= $(or $(shell tr -d '[:space:]' < VERSION 2>/dev/null),dev)

build:
	mkdir -p ./bin
	go build -ldflags "-X main.version=$(VERSION)" -o bin/nusashell ./cmd/nusashell

build-windows:
	mkdir -p ./bin
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$(VERSION)" -o bin/nusashell.exe ./cmd/nusashell
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-H=windowsgui" -o bin/nusashellw.exe ./cmd/nusashellw

serve: build
	./bin/nusashell serve

# On Windows the installed service runs the GUI launcher nusashellw.exe,
# which `serve install` requires beside the CLI — only build-windows makes
# both, and the binary carries .exe.
ifeq ($(OS),Windows_NT)
install: build-windows
	./bin/nusashell.exe serve install
else
install: build
	./bin/nusashell serve install
endif

test: build
	go fix ./...
	go vet ./...
	go test ./...

# One read-only gate over the whole tree: host build, vet, tests, Go
# unused/deadcode, the WebUI checks, strict
# documentation validation, and a cross-compile of every package for the
# platforms the roadmap claims.
# Separate from `test` because `test` runs `go fix`, which rewrites
# sources — a check that mutates its subject cannot report on it.
# A failing platform names itself in the output; `GOOS=X go build ./...`
# leaves no binary behind because it covers more than one package.
check: artifacts fmt-check lint-go check-web docs-build test-install
	go build ./...
	go vet ./...
	go vet -tags memoryeval ./cmd/nusashell/
	go test ./...
	GOOS=windows go build ./...
	GOOS=darwin go build ./...

fmt-check:
	gofmt -w $$(go list -f '{{.Dir}}' ./... | grep -v /vendor/)
	@files=$$(gofmt -l $$(go list -f '{{.Dir}}' ./... | grep -v /vendor/)); \
	if [ -n "$$files" ]; then echo "$$files"; exit 1; fi

# unused (golangci-lint) catches package-local dead symbols; deadcode uses
# RTA from mains/tests with the same build tags the binary ships. Both must
# stay green: golangci-lint is on PATH (CI installs it); deadcode is a
# module tool (`go tool deadcode`).
# Nothing generated lives in the tree — see AGENTS.md, "Artifacts". A binary is
# built into bin/ (ignored once, for every cmd) or outside the repository. This
# fails on a binary that is tracked OR that git would offer to add, which is the
# class that once committed a 7.2 MB fake-acp-agent. Deliberately not a list of
# filenames in .gitignore: a new cmd must not need a new rule.
artifacts:
	@bad=$$(git ls-files -z --cached --others --exclude-standard \
	  | xargs -0 file 2>/dev/null \
	  | grep -E ': +(ELF|Mach-O|PE32)' \
	  | cut -d: -f1); \
	if [ -n "$$bad" ]; then \
	  echo "a generated binary is in the tree (build it into bin/ instead):"; \
	  echo "$$bad"; \
	  exit 1; \
	fi

# Both analyze a single GOOS build graph, and the graph the service ships
# and CI gates on is linux — so golangci-lint pins GOOS=linux/CGO_ENABLED=0
# everywhere. deadcode executes a helper compiled for the analyzed GOOS, so
# it can only evaluate the linux graph on a linux host; elsewhere the
# golangci pass is the dead-code gate and per-OS stubs would read as dead.
lint-go: deadcode
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 golangci-lint run ./...

# deadcode runs only on a linux host: it analyzes the linux build graph and
# executes a helper compiled for that GOOS, which a Windows or macOS host
# cannot run.
deadcode:
ifeq ($(shell go env GOOS),linux)
	go tool deadcode -test -filter=github.com/jahrulnr/nusashell ./...
else
	@echo "deadcode skipped: $(shell go env GOOS) host cannot evaluate the linux build graph"
endif

# Limit concurrent Node test files so a large suite does not starve the
# render timers it is exercising on a shared development machine.
WEB_TEST_CONCURRENCY ?= 4

# Bound the test runner's own memory and runtime so a runaway test fails
# bounded instead of OOM-killing the host. NODE_OPTIONS reaches each
# test-file child --test spawns: worst-case V8 heap is
# WEB_TEST_CONCURRENCY x WEB_TEST_HEAP_MB (4 GiB at the defaults).
# --test-timeout fails a hung test; Node does not allow it in NODE_OPTIONS,
# so it stays on the command line. Both are soft V8 heap limits, not a
# process RSS cap.
WEB_TEST_HEAP_MB ?= 1024
WEB_TEST_TIMEOUT_MS ?= 60000

# Stubbed tests for scripts/install.sh — flags, the Desktop offer, the
# APT path — with no network, root, or package manager.
test-install:
	bash scripts/install_test.sh

# Syntax-checks the WebUI sources (vendored files excluded), then runs the
# controller and projection tests under Node's built-in runner.
test-web:
	@for f in web/app.js web/document.js web/theme.js web/lib/*.js web/lib/tool-view/*.js web/components/*.js web/components/toolcard/*.js; do node --check "$$f" || exit 1; done
	NODE_OPTIONS="--max-old-space-size=$(WEB_TEST_HEAP_MB)$${NODE_OPTIONS:+ $${NODE_OPTIONS}}" \
		node --import ./web/tests/register.mjs --test --test-timeout=$(WEB_TEST_TIMEOUT_MS) --test-concurrency=$(WEB_TEST_CONCURRENCY) web/tests/*.test.mjs

# Biome unused-import/var lint + Knip module-graph dead code. DevDependencies
# live under web/ only — runtime still has no npm/build step (see web/README.md).
lint-web:
	@test -d web/node_modules || (cd web && npm ci)
	cd web && npm run check

check-web: test-web lint-web

# Runs the memory-consolidation prompt against the utility model assigned
# in the config `serve` reads (CONFIG_PATH), over the synthetic threads in
# cmd/nusashell/testdata/memory-eval. It calls the real model, so it is
# not part of `test` or `check`; those only compile it.
memory-eval:
	go test -tags memoryeval -run TestMemoryConsolidationEval -count=1 -v ./cmd/nusashell/

# skill-eval runs the candidate pass with the real utility model over
# cmd/nusashell/testdata/skill-eval. It calls the real model, so it is
# manual like memory-eval, never part of check.
skill-eval:
	go test -tags skilleval -run TestSkillCandidateEval -count=1 -v ./cmd/nusashell/

docs-serve:
	zensical serve

# Zensical keeps its cache beside the config and only writes site/ inside the
# project root, so build a disposable copy: the strict check must not leave
# .cache/ or site/ artifacts in the repository tree.
docs-build:
	@command -v zensical >/dev/null 2>&1 || { \
		echo "zensical not found; install the pinned documentation toolchain (see docs/README.md)" >&2; \
		exit 1; \
	}
	@set -eu; \
	tmp=$$(mktemp -d "$${TMPDIR:-/tmp}/nusashell-docs.XXXXXX"); \
	trap 'rm -rf "$$tmp"' EXIT HUP INT TERM; \
	cp -a docs zensical.toml "$$tmp"/; \
	if [ -f README.md ]; then cp -a README.md "$$tmp"/; fi; \
	cd "$$tmp"; \
	zensical build --clean --strict

provider-add: build
	./bin/nusashell provider add \
	opencode --style completion \
	--endpoint https://opencode.ai/zen/v1 \
	--models big-pickle --key-stdin

# check-full runs the same gate without Go's test cache (-count=1). Use it before a
# commit; plain `check` is for the inner loop, where a cached pass is fine.
check-full: artifacts fmt-check lint-go check-web docs-build
	go build ./...
	go vet ./...
	go vet -tags memoryeval ./cmd/nusashell/
	go test -count=1 ./...
	GOOS=windows go build ./...
	GOOS=darwin go build ./...
