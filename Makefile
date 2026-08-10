VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
COMMIT  := $(shell git rev-parse --short HEAD 2>/dev/null || echo "none")
DATE    := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

# ldflags inject build info into internal/version (see internal/version/version.go).
LDFLAGS := -s -w \
	-X github.com/atop0914/golimiter/internal/version.Version=$(VERSION) \
	-X github.com/atop0914/golimiter/internal/version.GitCommit=$(COMMIT) \
	-X github.com/atop0914/golimiter/internal/version.BuildDate=$(DATE)

# Every Go module in the repository (root + optional submodules).
MODULES := . metrics otel store/redis middleware/gin middleware/echo middleware/fiber middleware/grpc

# gofmt may not be on PATH even when go is (e.g. /usr/bin/go wrapper).
GOFMT := $(shell go env GOROOT)/bin/gofmt

.PHONY: build build-all test test-short vet fmt lint clean

## build: compile the basic example with version info injected
build:
	go build -ldflags "$(LDFLAGS)" -o bin/basic ./examples/basic
	@./bin/basic >/dev/null && echo "OK: bin/basic (version: $(VERSION) @ $(COMMIT))"

## build-all: compile every module and every example
build-all:
	@set -e; for m in $(MODULES); do \
		echo "==> go build $$m"; \
		(cd $$m && go build ./...) || exit 1; \
	done
	@echo "build-all: all modules OK"

## test: race-enabled tests across all modules (short mode, no containers needed)
test:
	@set -e; for m in $(MODULES); do \
		echo "==> go test -short -race $$m"; \
		(cd $$m && go test -short -race -count=1 ./...) || exit 1; \
	done
	@echo "test: all modules OK"

## test-short: fast test pass (no race detector)
test-short:
	@set -e; for m in $(MODULES); do \
		echo "==> go test -short $$m"; \
		(cd $$m && go test -short -count=1 ./...) || exit 1; \
	done

## vet: static analysis across all modules
vet:
	@set -e; for m in $(MODULES); do \
		echo "==> go vet $$m"; \
		(cd $$m && go vet ./...) || exit 1; \
	done
	@echo "vet: all modules OK"

## fmt: check gofmt formatting across all modules
fmt:
	@set -e; for m in $(MODULES); do \
		echo "==> gofmt -l $$m"; \
		out=$$(cd $$m && $(GOFMT) -l .); \
		if [ -n "$$out" ]; then echo "unformatted files in $$m:"; echo "$$out"; exit 1; fi; \
	done
	@echo "fmt: all modules formatted"

## lint: run golangci-lint on the root module
lint:
	golangci-lint run ./...

## clean: remove build artifacts
clean:
	rm -rf bin/
