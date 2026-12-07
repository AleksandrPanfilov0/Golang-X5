.PHONY: run build test cover fmt vet check

run:
	go run ./cmd/api

build:
	go build ./...

test:
	go test ./...

cover:
	go test ./... -coverprofile=coverage.out
	go tool cover -func=coverage.out

fmt:
	gofmt -w .

vet:
	go vet ./...

check: fmt vet test build

.PHONY: migrate-up migrate-down migrate-status test-race test-integration

migrate-up:
	go run ./cmd/api -migrate=up

migrate-down:
	go run ./cmd/api -migrate=down

migrate-status:
	goose -dir migrations postgres "$(DATABASE_URL)" status

test-race:
	go test -race ./...

test-integration:
	go test -v ./internal/repository/postgres/...
