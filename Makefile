.PHONY: help build fmt vet lint test self-check check

BINARY := bin/go-hygiene

help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'

build: ## Compile go-hygiene binary
	go build -o $(BINARY) ./cmd/go-hygiene

fmt: ## Format Go source with gofmt
	gofmt -w .

vet: ## Run go vet
	go vet ./...

lint: ## Run golangci-lint (complexity, dupl, forbidigo, gocritic, staticcheck, unused)
	golangci-lint run

test: ## Run unit tests with race detector
	go test -race -count=1 ./...

self-check: ## Run go-hygiene against itself
	go run ./cmd/go-hygiene check --allow-const-file cmd/go-hygiene/main.go .

check: vet lint test self-check ## Run full verification suite
