.PHONY: all build check fmt fmt-check test race vet image

VERSION := $(shell cat VERSION)
LDFLAGS := -s -w -X main.version=$(VERSION)

all: check build

fmt:
	gofmt -w $$(find . -name '*.go' -type f -not -path './web/*')

fmt-check:
	test -z "$$(gofmt -l $$(find . -name '*.go' -type f -not -path './web/*'))"

vet:
	go vet ./...

test:
	go test -p 2 ./...

race:
	go test -race -p 2 ./...

check: fmt-check vet test race

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o bin/skills-mcp ./cmd/skills-mcp

image:
	docker build -t skills-mcp:local .
