.PHONY: run build migrate-up migrate-down migrate-status vet test test-unit test-integration tidy

ENV_FILE ?= .env

run:
	@if [ -f "$(ENV_FILE)" ]; then set -a && . "./$(ENV_FILE)" && set +a; fi; \
	go run ./cmd/server

build:
	@mkdir -p bin
	go build -o bin/server ./cmd/server
	go build -o bin/migrate ./cmd/migrate

migrate-up:
	@if [ -f "$(ENV_FILE)" ]; then set -a && . "./$(ENV_FILE)" && set +a; fi; \
	go run ./cmd/migrate up

migrate-down:
	@if [ -f "$(ENV_FILE)" ]; then set -a && . "./$(ENV_FILE)" && set +a; fi; \
	go run ./cmd/migrate down

migrate-status:
	@if [ -f "$(ENV_FILE)" ]; then set -a && . "./$(ENV_FILE)" && set +a; fi; \
	go run ./cmd/migrate status

vet:
	go vet ./...

test-unit:
	go test -race -short -v ./...

test-integration:
	@if [ -f "$(ENV_FILE)" ]; then set -a && . "./$(ENV_FILE)" && set +a; fi; \
	if [ -z "$$TEST_DATABASE_URL" ]; then echo "ERROR: TEST_DATABASE_URL must be set for integration tests"; exit 1; fi; \
	go test -race -v ./internal/store/postgres/... ./internal/httpapi/...

test:
	@if [ -f "$(ENV_FILE)" ]; then set -a && . "./$(ENV_FILE)" && set +a; fi; \
	go test -race -v ./...

tidy:
	go mod tidy
