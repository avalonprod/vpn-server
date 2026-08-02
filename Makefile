.PHONY: run build test lint mongo up down logs docker-build

run:
	go run ./cmd/api

build:
	go build -o bin/api ./cmd/api

test:
	go test ./...

lint:
	gofmt -l .
	go vet ./...

# Только база — для локального запуска через `make run`
mongo:
	docker compose up -d mongo

# Собрать образ и поднять всё приложение в docker
up:
	docker compose up -d --build

down:
	docker compose down

logs:
	docker compose logs -f api

docker-build:
	docker build -t vpn-server:latest .
