ENV_FILE ?= .env.dev

.PHONY: tools up up-all down migrate-status migrate-up migrate-down sqlc openapi gen test lint run-api run-worker

tools:
	go install github.com/sqlc-dev/sqlc/cmd/sqlc@latest
	go install github.com/pressly/goose/v3/cmd/goose@latest
	go install github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@latest

up:
	docker compose --env-file $(ENV_FILE) up -d postgres redis

up-all:
	docker compose --env-file $(ENV_FILE) up --build

down:
	docker compose --env-file $(ENV_FILE) down

migrate-status:
	docker compose --env-file $(ENV_FILE) --profile migrate run --rm migrate status

migrate-up:
	docker compose --env-file $(ENV_FILE) --profile migrate run --rm migrate up

migrate-down:
	docker compose --env-file $(ENV_FILE) --profile migrate run --rm migrate down

sqlc:
	sqlc generate

openapi:
	mkdir -p internal/platform/openapi
	oapi-codegen -config api/oapi-codegen.yaml api/openapi.yaml

gen: sqlc openapi

test:
	go test -race -v ./...

lint:
	go vet ./...

run-api:
	ENV_FILE=$(ENV_FILE) go run ./cmd/api

run-worker:
	ENV_FILE=$(ENV_FILE) go run ./cmd/worker