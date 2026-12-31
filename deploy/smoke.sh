#!/usr/bin/env bash
# Checks the built image with the real Compose file: start with only the
# required variable, readiness, health, hardening, and a clean stop. Uses its
# own project, network, volume and env file, and removes them at the end.
set -euo pipefail
cd "$(dirname "$0")/.."

project="owui-research-smoke-$$"
tmp="$(mktemp -d)"
echo 'RESEARCH_LOADER_API_KEY=smoke-test-key' > "$tmp/env"
cat > "$tmp/override.yaml" <<YAML
services:
  owui-research:
    env_file: !override "$tmp/env"
    restart: "no"
YAML
export RESEARCH_DOCKER_NETWORK="$project" RESEARCH_DOCKER_NETWORK_EXTERNAL=false
dc() { docker compose -p "$project" --env-file "$tmp/env" -f deploy/compose.yaml -f "$tmp/override.yaml" "$@"; }
cleanup() { dc down -v --timeout 5 >/dev/null 2>&1 || true; rm -rf "$tmp"; }
trap cleanup EXIT
fail() { echo "FAIL: $*" >&2; dc logs >&2 || true; exit 1; }

dc up -d --no-build --wait --wait-timeout 30 || fail "container did not become healthy"
echo "ok: healthy with only RESEARCH_LOADER_API_KEY set"

id="$(dc ps -q owui-research)"
docker exec "$id" /usr/local/bin/owui-research healthcheck || fail "/ready is not 200"
echo "ok: /ready answers 200 with a writable data volume"

[ "$(docker inspect -f '{{.Config.User}} {{.HostConfig.ReadonlyRootfs}} {{len .HostConfig.PortBindings}}' "$id")" = "65532:65532 true 0" ] \
  || fail "unexpected user, writable root filesystem or published port"
echo "ok: non-root, read-only, no published port"

dc logs | grep -q smoke-test-key && fail "the key appears in the log"
dc stop >/dev/null 2>&1
[ "$(docker inspect -f '{{.State.ExitCode}}' "$id")" = 0 ] || fail "unclean stop"
echo "ok: clean stop"

if out="$(docker run --rm --network none owui-research:local 2>&1)"; then fail "started without a key"; fi
grep -q 'RESEARCH_LOADER_API_KEY is required' <<<"$out" || fail "unclear message: $out"
echo "ok: a missing key stops the start with a clear message"
