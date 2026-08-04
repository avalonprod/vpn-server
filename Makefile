.PHONY: run build test lint mongo up down db-clean logs prod-up prod-down prod-logs docker-build

run:
	go run ./cmd/api

build:
	go build -o bin/api ./cmd/api

test:
	go test ./tests/...

lint:
	gofmt -l .
	go vet ./...

# --- локальная разработка: API + Mongo ---

# Только база — для запуска приложения через `make run`
mongo:
	docker compose up -d mongo

up:
	docker compose up -d --build

down:
	docker compose down

# Остановить контейнеры и удалить том с данными MongoDB
db-clean:
	docker compose down -v

logs:
	docker compose logs -f api

# --- продакшен: только API, база внешняя ---

prod-up:
	docker compose -f docker-compose.prod.yml up -d --build

prod-down:
	docker compose -f docker-compose.prod.yml down

prod-logs:
	docker compose -f docker-compose.prod.yml logs -f api

docker-build:
	docker build -t vpn-server:latest .
