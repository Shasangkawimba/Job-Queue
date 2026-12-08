GO      ?= go
DATABASE_URL ?= postgres://jobs:jobs@localhost:5432/jobs?sslmode=disable

.PHONY: up down migrate api worker run test test-race vet fmt build tidy

up: ## jalankan Postgres
	docker compose up -d --wait

down: ## hentikan Postgres (data tetap di volume)
	docker compose down

migrate: ## terapkan migrasi SQL
	DATABASE_URL="$(DATABASE_URL)" $(GO) run ./cmd/migrate

api: ## jalankan HTTP API di :8080
	DATABASE_URL="$(DATABASE_URL)" $(GO) run ./cmd/api

worker: ## jalankan worker pool
	DATABASE_URL="$(DATABASE_URL)" $(GO) run ./cmd/worker

run: ## api + worker bersamaan (Ctrl-C menghentikan keduanya)
	$(MAKE) -j2 api worker

test: ## unit + integration test (butuh TEST_DATABASE_URL)
	$(GO) test ./...

test-race: ## sama seperti test, dengan race detector (yang dipakai CI)
	$(GO) test -race -count=1 ./...

vet:
	$(GO) vet ./...

fmt:
	gofmt -l -w .

build:
	$(GO) build ./...

tidy:
	$(GO) mod tidy
