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

crawl() { # URL
  local ip
  ip="$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$id")"
  curl -sS -m 20 -H 'Authorization: Bearer smoke-test-key' -d "{\"urls\":[\"$1\"]}" "http://$ip:8080/crawl"
}
out="$(crawl http://localhost:8080/version)"
grep -q 'ERROR blocked_target' <<<"$out" || fail "a local target was not blocked: $out"
echo "ok: /crawl refuses a local target"

echo 'RESEARCH_ALLOW_PRIVATE_TARGETS=true' >> "$tmp/env"
dc up -d --no-build --wait --wait-timeout 30 || fail "restart failed"
id="$(dc ps -q owui-research)"
out="$(crawl http://localhost:8080/version)"
grep -q 'source=src_' <<<"$out" && grep -q '\\"commit\\"' <<<"$out" || fail "/crawl did not return the content: $out"
echo "ok: /crawl returns and stores content"

dc logs | grep -q smoke-test-key && fail "the key appears in the log"
dc stop >/dev/null 2>&1
[ "$(docker inspect -f '{{.State.ExitCode}}' "$id")" = 0 ] || fail "unclean stop"
echo "ok: clean stop"

if out="$(docker run --rm --network none owui-research:local 2>&1)"; then fail "started without a key"; fi
grep -q 'RESEARCH_LOADER_API_KEY is required' <<<"$out" || fail "unclear message: $out"
echo "ok: a missing key stops the start with a clear message"

# An MCP client, line by line. The pause keeps the input open for the answers.
out="$({
  echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke","version":"1"}}}'
  echo '{"jsonrpc":"2.0","method":"notifications/initialized"}'
  echo '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
  echo '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"fetch_url","arguments":{"url":"http://127.0.0.1/"}}}'
  sleep 3
} | docker run -i --rm --network none owui-research:local mcp 2>/dev/null)" || fail "the MCP server failed: $out"
[ "$(grep -c '^{"jsonrpc"' <<<"$out")" = "$(wc -l <<<"$out")" ] || fail "something else than MCP on standard output: $out"
grep -q '"name":"search_science"' <<<"$out" && grep -q 'ERROR blocked_target' <<<"$out" || fail "unexpected MCP answers: $out"
echo "ok: MCP on standard input and output without a key"
