BINARY := build/drams
CMD    := ./cmd/

.PHONY: build fmt vet lint test test-v tidy clean run up down logs help

## build: compile the binary to build/drams
build:
	go build -o $(BINARY) $(CMD)

## fmt: format all Go source files
fmt:
	go fmt ./...

## vet: run go vet static analysis
vet:
	go vet ./...

## lint: alias for vet
lint: vet

## test: run all tests with race detector
test:
	go test -race ./...

## test-v: run all tests with race detector (verbose)
test-v:
	go test -race -v ./...

## tidy: clean up go.mod and go.sum
tidy:
	go mod tidy

## clean: remove build artifacts
clean:
	rm -rf build/

## run: run locally without building first
run:
	go run $(CMD) config.yaml

## up: build and start containers
up:
	docker compose up -d --build

## down: stop containers
down:
	docker compose down -v

## logs: tail container logs
logs:
	docker compose logs -f

## help: print this help message
help:
	@echo "Usage: make <target>"
	@echo ""
	@grep -E '^## ' Makefile | sed 's/## /  /'
