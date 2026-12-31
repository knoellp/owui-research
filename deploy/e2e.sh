#!/usr/bin/env bash
# Runs the end-to-end tests: a real Open WebUI with a scripted model. Needs
# the image and bin/fakellm; "make e2e" builds both.
set -euo pipefail
cd "$(dirname "$0")/.."

dc() { docker compose -p "owui-research-e2e-$$" --profile driver -f deploy/compose.e2e.yaml "$@"; }
cleanup() {
  if [ "${E2E_LOGS:-}" ]; then dc logs --no-color > "$E2E_LOGS" 2>&1 || true; fi
  dc down -v --timeout 2 >/dev/null 2>&1 || true
}
trap cleanup EXIT

dc up -d open-webui owui-research harness
if ! dc run --rm -T driver; then
  dc logs --no-color --tail 80 open-webui owui-research harness >&2
  exit 1
fi
# User tokens (JWT or sk-...) must not appear in the log.
if dc logs --no-color owui-research | grep -E 'eyJ|sk-|e2e-(loader|tools|docling|process)-key|e2e-write-secret' >&2; then
  echo "a secret is in the log" >&2
  exit 1
fi
