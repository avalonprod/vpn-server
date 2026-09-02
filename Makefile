.PHONY: run build test lint mongo up down db-clean logs prod-deploy prod-rollback prod-status prod-down prod-logs docker-build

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

# Бесшовный выкат: новая версия поднимается вторым слотом, старая работает,
# пока новая не ответит на пробу. Прежней цели prod-up здесь нет намеренно:
# `up -d --build` останавливал старый контейнер на время сборки и старта.
prod-deploy:
	./deploy/deploy.sh

prod-rollback:
	./deploy/deploy.sh vpn-server:previous

prod-status:
	./deploy/deploy.sh --status

prod-down:
	./deploy/deploy.sh --down

prod-logs:
	./deploy/deploy.sh --logs

docker-build:
	docker build -t vpn-server:latest .
