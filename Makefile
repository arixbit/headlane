# Headlane build entry points. Packaging is `mygo build`
# (see mygo.json + docs/releasing.md); these targets are thin
# wrappers so the commands are discoverable and identical
# everywhere. Signing is ad-hoc/unsigned by decision — see
# scripts/release.sh header.

VERSION ?= $(shell sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' mygo.json | head -1)
PLATFORMS ?= darwin/universal,windows/amd64,linux/amd64,linux/arm64

.PHONY: build test vet race release release-dry-run crosscheck clean

build:
	go build -trimpath -o dist/headlane ./cmd/headlane

test:
	go test ./...

vet:
	go vet ./...

race:
	go test -race ./internal/version/ ./internal/update/ ./internal/config/ ./internal/graph/

# Cross-compile every release target (compile-only check; the
# GUI is not run). CGO off: MyGo needs no cgo.
crosscheck:
	@for t in darwin/arm64 darwin/amd64 windows/amd64 linux/amd64 linux/arm64; do \
		echo "== $$t"; \
		GOOS=$${t%/*} GOARCH=$${t#*/} CGO_ENABLED=0 \
			go build -trimpath -o /dev/null ./cmd/headlane || exit 1; \
	done

release:
	bash scripts/release.sh $(VERSION) $(PLATFORMS)

release-dry-run:
	bash scripts/release.sh --dry-run $(VERSION) $(PLATFORMS)

clean:
	rm -rf dist
