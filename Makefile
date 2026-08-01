.PHONY: run build test lint infra mongo

run:
	go run ./cmd/api

build:
	go build -o bin/api ./cmd/api

test:
	go test ./...

lint:
	gofmt -l .
	go vet ./...

# MongoDB + MailHog (почта на http://localhost:8025)
infra:
	docker compose up -d

mongo:
	docker compose up -d mongo
