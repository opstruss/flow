SCRIPTS := $(wildcard tests/*.txtar)

.PHONY: build test scripts lint check snapshot $(SCRIPTS)

build:
	go build -o bin/opstruss-flow ./cmd/opstruss-flow

test:
	go test -race ./...

# No script leaves this machine: what it calls without the proxy of the
# fake services goes to a proxy that is not there.
DEAD := http://127.0.0.1:9
OFFLINE := -e HTTPS_PROXY=$(DEAD) -e HTTP_PROXY=$(DEAD) -e https_proxy=$(DEAD) -e http_proxy=$(DEAD) -e ALL_PROXY=$(DEAD)

# scripts runs each tests/*.txtar with the binary of build, the fake
# services, and the opstruss in PATH. Each has a daemon and services of its
# own, so they run side by side.
scripts: build
	go build -o bin/fake-services ./tests/fake-services
	@$(MAKE) --no-print-directory -j $(SCRIPTS)

$(SCRIPTS):
	PATH="$(CURDIR)/bin:$$PATH" testscript -e FLOW=$(CURDIR) $(OFFLINE) $@

lint:
	golangci-lint run
	go mod tidy -diff
	goreleaser check

check: lint test scripts

snapshot:
	goreleaser release --snapshot --clean
