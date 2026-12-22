VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/tejus-devstree/carbon/cmd.version=$(VERSION) -X github.com/tejus-devstree/carbon/cmd.commit=$(shell git rev-parse --short=12 HEAD 2>/dev/null)

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/carbon .

test:
	gofmt -l . | (! grep .) && go vet ./... && go test ./...

# both server CPU types, for copying to a server by hand
dist:
	for arch in amd64 arm64; do CGO_ENABLED=0 GOOS=linux GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS)" -o dist/carbon-linux-$$arch . ; done

.PHONY: build test dist
