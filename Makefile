VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -ldflags "-X main.version=$(VERSION)"

.PHONY: build build-linux test lint deploy

build:
	go build $(LDFLAGS) -o bin/hermes-bridge ./cmd/hermes-bridge

build-linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(LDFLAGS) -o bin/hermes-bridge-linux-amd64 ./cmd/hermes-bridge

test:
	go test ./...

lint:
	CGO_ENABLED=0 go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run ./...

deploy:
	deploy/deploy.sh
