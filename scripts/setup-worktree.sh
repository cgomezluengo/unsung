#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

WORKTREE_NAME="$(basename "$ROOT_DIR")"
SLUG="$(printf '%s' "$WORKTREE_NAME" | tr '[:upper:]' '[:lower:]' | tr -cs 'a-z0-9' '-' | sed 's/^-//;s/-$//')"
if [ -z "$SLUG" ]; then
  SLUG="dev"
fi

# Deterministic per-worktree port offsets avoid host collisions when Orca runs parallel workspaces.
HASH_VAL="$(printf '%s' "$ROOT_DIR" | cksum | awk '{print $1}')"
APP_PORT=$((18000 + (HASH_VAL % 900)))
POSTGRES_PORT=$((15400 + (HASH_VAL % 500)))

if [ ! -f .env ]; then
  cat > .env <<EOF
COMPOSE_PROJECT_NAME=unsung-${SLUG}
APP_PORT=${APP_PORT}
POSTGRES_PORT=${POSTGRES_PORT}
POSTGRES_USER=unsung
POSTGRES_PASSWORD=unsung
POSTGRES_DB=unsung
FIXTURE_MODE=true
DATABASE_URL=postgres://unsung:unsung@localhost:${POSTGRES_PORT}/unsung?sslmode=disable
TEST_DATABASE_URL=postgres://unsung:unsung@localhost:${POSTGRES_PORT}/unsung?sslmode=disable
EOF
fi

if command -v go >/dev/null 2>&1; then
  go mod download
  go build ./...
fi

echo "Unsung worktree ready (${SLUG}): APP_PORT=${APP_PORT}, POSTGRES_PORT=${POSTGRES_PORT}"
echo "Run 'docker compose up --build -d' or 'go test -race ./...' inside this worktree."
