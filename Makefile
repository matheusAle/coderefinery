# coderefinery build. Source harness/env.sh first (or let the targets do it) so
# every Go cache stays inside the repo folder.
SHELL := /bin/bash
ENV := source harness/env.sh &&
PY_CORPUS ?= testdata/python fixtures/python upstream/crapper/src upstream/crapper/tests upstream/dryer/src upstream/mutator/src

.PHONY: build test vet deps ci treediff dist clean

# CGO_ENABLED=0 as in the release: the SQLite driver is pure Go.
build:
	$(ENV) CGO_ENABLED=0 go build -o bin/coderefinery ./cmd/coderefinery

# go vet for every release OS, not only this machine's: a syscall one OS
# lacks (Linux has no syscall.Getsid) fails here, not first on the runner.
vet:
	$(ENV) gofmt -l cmd internal tools testdata | (! grep .) && \
	  for os in $(sort $(foreach t,$(RELEASE_TARGETS),$(firstword $(subst /, ,$(t))))); do GOOS=$$os go vet ./... || exit 1; done

test:
	$(ENV) go test -timeout 30m ./...

# The one third-party module (modernc.org/sqlite, docs/design-cli.md §3.1)
# and its dependencies must match go.sum. Who may import it is checked by
# internal/store/imports_test.go (part of `make test`).
deps:
	$(ENV) go mod verify

ci: vet deps test build

treediff:
	$(ENV) go run ./tools/treediff -q $(PY_CORPUS)

# Release archives and SHA256SUMS in dist/, named as the skill's launcher
# (skills/coderefinery/scripts/coderefinery) downloads them. make dist VERSION=v1.2.3
# No Windows build: internal/mutate uses Unix process groups (syscall.Kill).
RELEASE_TARGETS := darwin/amd64 darwin/arm64 linux/amd64 linux/arm64
dist:
	@test -n "$(VERSION)" || { echo "usage: make dist VERSION=v1.2.3" >&2; exit 2; }
	$(ENV) set -euo pipefail; mkdir -p dist; \
	for t in $(RELEASE_TARGETS); do \
	  name=coderefinery_$(VERSION:v%=%)_$${t%/*}_$${t#*/}; \
	  mkdir -p dist/$$name; \
	  CGO_ENABLED=0 GOOS=$${t%/*} GOARCH=$${t#*/} go build -trimpath \
	    -ldflags "-s -w -X main.version=$(VERSION)" -o dist/$$name/coderefinery ./cmd/coderefinery; \
	  tar -czf dist/$$name.tar.gz -C dist/$$name coderefinery; \
	done; \
	cd dist && shasum -a 256 coderefinery_$(VERSION:v%=%)_*.tar.gz > SHA256SUMS

clean:
	rm -rf bin dist
