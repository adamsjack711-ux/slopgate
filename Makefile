BINARY   := phantompkg
PKG      := ./cmd/phantompkg
VERSION  := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS  := -s -w -X main.version=$(VERSION)
PREFIX   ?= /usr/local
PLATFORMS := darwin/arm64 darwin/amd64 linux/amd64 linux/arm64

.PHONY: help build test vet fmt install uninstall dist clean

help: ## show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | \
		awk 'BEGIN{FS=":.*?## "}{printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'

build: ## build the phantompkg binary (needs the hookshot sibling repo)
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) $(PKG)

test: ## run the test suite with the race detector
	go test -race ./...

vet: ## static checks
	go vet ./...

fmt: ## format the code
	gofmt -l -w .

install: build ## install to $(PREFIX)/bin (needs write access)
	install -d $(PREFIX)/bin
	install -m 0755 $(BINARY) $(PREFIX)/bin/$(BINARY)

uninstall: ## remove the installed binary
	rm -f $(PREFIX)/bin/$(BINARY)

dist: ## cross-compile release binaries for all platforms into dist/
	@rm -rf dist && mkdir -p dist
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		echo "  -> $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch \
			go build -trimpath -ldflags "$(LDFLAGS)" \
			-o dist/$(BINARY)_$${os}_$${arch} $(PKG); \
	done

clean: ## remove build artifacts
	rm -f $(BINARY)
	rm -rf dist
