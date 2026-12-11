GO      ?= go
DATABASE_URL ?= postgres://jobs:jobs@localhost:5432/jobs?sslmode=disable

.PHONY: up down infra migrate api worker run web-install web-dev dev test test-race vet fmt build tidy

up: ## build image + seluruh stack (postgres, migrate, api, worker, prometheus)
	docker compose up -d --build --wait

down: ## hentikan seluruh stack (data tetap di volume)
	docker compose down

infra: ## hanya Postgres + Prometheus (untuk `make run` di host)
	docker compose up -d --wait postgres prometheus

migrate: ## terapkan migrasi SQL
	DATABASE_URL="$(DATABASE_URL)" $(GO) run ./cmd/migrate

api: ## jalankan HTTP API di :8080
	DATABASE_URL="$(DATABASE_URL)" $(GO) run ./cmd/api

worker: ## jalankan worker pool
	DATABASE_URL="$(DATABASE_URL)" $(GO) run ./cmd/worker

run: ## api + worker bersamaan (Ctrl-C menghentikan keduanya)
	$(MAKE) -j2 api worker

web-install: ## install dependency dashboard
	cd web && npm ci

web-dev: ## dashboard di :3000 (proxy ke API di :8080)
	cd web && npm run dev -- -H 0.0.0.0 -p 3000

dev: ## api + worker + dashboard
	$(MAKE) -j3 api worker web-dev

# -p 1: package store/api berbagi TEST_DATABASE_URL yang sama dan saling
# TRUNCATE, jadi test binary antar-package harus jalan sekuensial.
# Package e2e memakai database _e2e sendiri agar tidak ikut berebut.
test: ## unit + integration test (butuh TEST_DATABASE_URL)
	$(GO) test -p 1 ./...

test-race: ## sama seperti test, dengan race detector (yang dipakai CI)
	$(GO) test -race -count=1 -p 1 ./...

vet:
	$(GO) vet ./...

fmt:
	gofmt -l -w .

build:
	$(GO) build ./...

tidy:
	$(GO) mod tidy
