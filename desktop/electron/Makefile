# NusaShell Desktop (Electron shell) developer tooling.
#
# Run from this directory (`make test`) or from the repository root:
#   make -C desktop/electron test
#
# The shell is a UI wrapper only: the Go core is built separately by the root
# Makefile into bin/ and installed by scripts/install.sh, never bundled here.

REPO_ROOT := $(abspath ../..)
VERSION := $(shell tr -d '[:space:]' < "$(REPO_ROOT)/VERSION")
GO_LDFLAGS ?= -X main.version=$(VERSION)

.PHONY: deps test build-backend dev package dist

## deps: install the pinned Electron shell dependencies.
deps:
	npm ci

## test: run the Electron shell unit tests without starting a GUI.
test:
	npm test

## build-backend: build the Go core the shell launches in development.
build-backend:
	cd "$(REPO_ROOT)" && go build -ldflags "$(GO_LDFLAGS)" -o bin/nusashell ./cmd/nusashell

## dev: run the shell against a checkout-built core.
dev: build-backend deps
	npm run dev

## package: create an unpacked Electron shell in bin/desktop.
package: deps
	npm run package:dir

## dist: create native Electron shell artifacts in bin/desktop.
dist: deps
	npm run dist
