.PHONY: build web test release

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null | sed s/^v//)
GOBUILD = CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X nodewatch/internal/version.Version=$(VERSION)"

build: web
	$(GOBUILD) -o bin/ ./cmd/...

web:
	cd web && npm ci && npm run build

test:
	go vet ./...
	go test -race ./...

# 打包各架构的发布文件到 dist/，例如 make release TAG=v0.5.0
release: web
	deploy/release.sh $(TAG)
