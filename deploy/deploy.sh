#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

COMPOSE=(docker compose)
FILE=docker-compose.prod.yml
BLUE_PORT=${BLUE_PORT:-18081}
GREEN_PORT=${GREEN_PORT:-18082}
HEALTH_TIMEOUT=${HEALTH_TIMEOUT:-180}
CADDY_DETECT=${CADDY_DETECT:-8}
STOP_TIMEOUT=${STOP_TIMEOUT:-60}

port_of() {
	case "$1" in
	blue) echo "$BLUE_PORT" ;;
	green) echo "$GREEN_PORT" ;;
	*)
		echo "unknown slot: $1" >&2
		exit 2
		;;
	esac
}

compose_slot() {
	local slot=$1
	shift
	HTTP_PORT="$(port_of "$slot")" "${COMPOSE[@]}" -p "vpn-$slot" -f "$FILE" "$@"
}

container_of() {
	compose_slot "$1" ps -q api 2>/dev/null || true
}

slot_running() {
	local cid
	cid=$(container_of "$1")
	[ -n "$cid" ] || return 1
	[ "$(docker inspect -f '{{.State.Running}}' "$cid" 2>/dev/null || echo false)" = true ]
}

port_busy() {
	if command -v lsof >/dev/null 2>&1; then
		lsof -iTCP:"$1" -sTCP:LISTEN -n -P >/dev/null 2>&1
	elif command -v ss >/dev/null 2>&1; then
		ss -ltnH "sport = :$1" 2>/dev/null | grep -q .
	else
		return 1
	fi
}

probe() {
	local url=$1
	if command -v curl >/dev/null 2>&1; then
		curl -fsS -m 5 "$url" >/dev/null
	else
		wget -q -O /dev/null -T 5 "$url"
	fi
}

health_of() {
	docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' "$1"
}

show_status() {
	local slot cid
	for slot in blue green; do
		cid=$(container_of "$slot")
		if [ -z "$cid" ]; then
			printf '%-6s :%-5s —\n' "$slot" "$(port_of "$slot")"
			continue
		fi
		printf '%-6s :%-5s %s %s %s\n' "$slot" "$(port_of "$slot")" \
			"$(docker inspect -f '{{.State.Status}}' "$cid")" \
			"$(health_of "$cid")" \
			"$(docker inspect -f '{{.Config.Image}}' "$cid")"
	done
}

active_slot() {
	local slot
	for slot in blue green; do
		if slot_running "$slot"; then
			echo "$slot"
			return 0
		fi
	done
	return 1
}

case "${1:-}" in
--status)
	show_status
	exit 0
	;;
--logs)
	slot=$(active_slot) || {
		echo "ни один слот не запущен" >&2
		exit 1
	}
	shift
	compose_slot "$slot" logs -f --tail "${1:-200}" api
	exit 0
	;;
--down)
	for slot in blue green; do
		slot_running "$slot" || continue
		echo "==> остановка слота $slot"
		compose_slot "$slot" down --timeout "$STOP_TIMEOUT"
	done
	exit 0
	;;
--*)
	echo "использование: deploy.sh [образ] | --status | --logs [строк] | --down" >&2
	exit 2
	;;
esac

if slot_running blue; then
	target=green
else
	target=blue
fi

if [ -n "${1:-}" ]; then
	image=$1
	if ! docker image inspect "$image" >/dev/null 2>&1; then
		echo "образа $image нет: соберите его или укажите существующий тег" >&2
		exit 1
	fi
else
	rev=$(git rev-parse --short HEAD 2>/dev/null || echo nogit)
	[ -z "$(git status --porcelain 2>/dev/null)" ] || rev="$rev-dirty"
	image="vpn-server:$rev-$(date -u +%Y%m%d%H%M%S)"
	echo "==> сборка $image"
	docker build -t "$image" .
fi
export API_IMAGE="$image"

previous=""
for slot in blue green; do
	if [ "$slot" = "$target" ]; then
		continue
	fi
	slot_running "$slot" || continue
	previous=$(docker inspect -f '{{.Config.Image}}' "$(container_of "$slot")")
done

if [ -z "$previous" ]; then
	echo "==> ни один слот не запущен: это первый выкат, простой неизбежен"
fi

if ! slot_running "$target" && port_busy "$(port_of "$target")"; then
	echo "порт $(port_of "$target") занят другим процессом: освободите его или задайте" >&2
	echo "другие порты через BLUE_PORT и GREEN_PORT, не забыв про апстримы в Caddyfile" >&2
	exit 1
fi

echo "==> слот $target (:$(port_of "$target")) поднимается на $image"
compose_slot "$target" up -d --no-build api

cid=$(container_of "$target")
if [ -z "$cid" ]; then
	echo "слот $target не создал контейнер" >&2
	exit 1
fi

abort() {
	echo "!!! $1" >&2
	echo "--- последние строки лога слота $target:" >&2
	compose_slot "$target" logs --tail 50 api >&2 || true
	compose_slot "$target" down --timeout 30 >/dev/null 2>&1 || true
	if [ -n "$previous" ]; then
		echo "!!! выкат отменён, прежняя версия продолжает работать" >&2
	fi
	exit 1
}

echo "==> ожидание готовности (до ${HEALTH_TIMEOUT}s)"
started=$SECONDS
deadline=$((SECONDS + HEALTH_TIMEOUT))
while :; do
	state=$(docker inspect -f '{{.State.Status}}' "$cid" 2>/dev/null || echo gone)
	restarts=$(docker inspect -f '{{.RestartCount}}' "$cid" 2>/dev/null || echo 0)
	health=$(health_of "$cid" 2>/dev/null || echo none)

	case "$state:$health" in
	gone:*) abort "контейнер исчез" ;;
	*:unhealthy) abort "проба не проходит" ;;
	*:healthy) break ;;
	*:none)
		if [ $SECONDS -gt $((started + 15)) ]; then
			abort "у контейнера нет пробы: healthcheck в $FILE потерян"
		fi
		;;
	esac
	if [ "$restarts" -gt 0 ]; then
		abort "приложение падает на старте (перезапусков: $restarts)"
	fi
	if [ $SECONDS -ge $deadline ]; then
		abort "не поднялся за ${HEALTH_TIMEOUT}s"
	fi
	sleep 2
done

probe "http://127.0.0.1:$(port_of "$target")/health" ||
	abort "проба изнутри проходит, а через порт хоста нет: проброс порта не работает"

echo "==> слот $target готов, ждём ${CADDY_DETECT}s пока Caddy заметит апстрим"
sleep "$CADDY_DETECT"

for slot in blue green; do
	if [ "$slot" = "$target" ]; then
		continue
	fi
	slot_running "$slot" || continue
	echo "==> остановка слота $slot (до ${STOP_TIMEOUT}s на дозакрытие запросов)"
	compose_slot "$slot" down --timeout "$STOP_TIMEOUT"
done

if [ -n "$previous" ] && [ "$previous" != "$image" ]; then
	docker tag "$previous" vpn-server:previous
fi
docker tag "$image" vpn-server:latest

echo "==> выкат завершён"
show_status
