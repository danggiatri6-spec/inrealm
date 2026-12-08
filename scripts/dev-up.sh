#!/usr/bin/env bash
set -euo pipefail
docker compose up -d postgres
ready=false
for _ in $(seq 1 30); do
  if docker compose exec -T postgres pg_isready -U inrealm -d inrealm >/dev/null 2>&1; then ready=true; break; fi
  sleep 1
done
if [ "$ready" != true ]; then echo "PostgreSQL did not become ready within 30 seconds" >&2; exit 1; fi
export DATABASE_URL="${DATABASE_URL:-postgres://inrealm:inrealm-local@localhost:5432/inrealm?sslmode=disable}"
export INREALM_DEV_AUTH="${INREALM_DEV_AUTH:-true}"
export INREALM_HTTP_ADDR="${INREALM_HTTP_ADDR:-127.0.0.1:8080}"
exec go run ./cmd/inrealm
