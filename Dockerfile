# --- сборка ---
FROM golang:1.25-alpine AS builder

WORKDIR /src

# Зависимости отдельным слоем: пересобираются только при изменении go.mod/go.sum
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# Статический бинарник без CGO, без отладочной информации
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api

# --- запуск ---
FROM alpine:3.21

# ca-certificates нужны для TLS: SMTP (Gmail) и MongoDB Atlas
RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 10001 app

COPY --from=builder /out/api /usr/local/bin/api

USER app
EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/api"]
