.PHONY: build web test release

GOBUILD = CGO_ENABLED=0 go build -trimpath -ldflags="-s -w"

build: web
	$(GOBUILD) -o bin/ ./cmd/...

web:
	cd web && npm ci && npm run build

test:
	go vet ./...
	go test -race ./...

# 交叉编译 Linux 服务端和常见平台的 agent
release: web
	GOOS=linux GOARCH=amd64 $(GOBUILD) -o bin/nodewatch-server-linux-amd64 ./cmd/nodewatch-server
	GOOS=linux GOARCH=arm64 $(GOBUILD) -o bin/nodewatch-server-linux-arm64 ./cmd/nodewatch-server
	GOOS=linux GOARCH=amd64 $(GOBUILD) -o bin/nodewatch-agent-linux-amd64 ./cmd/nodewatch-agent
	GOOS=linux GOARCH=arm64 $(GOBUILD) -o bin/nodewatch-agent-linux-arm64 ./cmd/nodewatch-agent
	GOOS=windows GOARCH=amd64 $(GOBUILD) -o bin/nodewatch-agent-windows-amd64.exe ./cmd/nodewatch-agent
