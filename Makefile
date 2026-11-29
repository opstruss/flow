.PHONY: build test scripts lint check snapshot

build:
	go build -o bin/opstruss-flow ./cmd/opstruss-flow

test:
	go test -race ./...

# scripts runs each tests/*.txtar with the binary of build and the
# opstruss in PATH.
scripts: build
	PATH="$(CURDIR)/bin:$$PATH" testscript -e FLOW=$(CURDIR) tests/*.txtar

lint:
	golangci-lint run
	go mod tidy -diff
	goreleaser check

check: lint test scripts

snapshot:
	goreleaser release --snapshot --clean
