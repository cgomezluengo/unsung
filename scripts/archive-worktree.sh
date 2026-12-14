#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

if command -v docker >/dev/null 2>&1 && [ -f docker-compose.yml ]; then
  if docker info >/dev/null 2>&1; then
    docker compose down -v --remove-orphans || true
  fi
fi
