#!/usr/bin/env bash
# End-to-end smoke test against a RUNNING my-utils server (binary or container).
#
#   MCP_URL=http://127.0.0.1:8080 METRICS_URL=http://127.0.0.1:9090 TOKEN=secret scripts/smoke-test.sh
#
# Checks: health, auth rejection, MCP handshake, a tool call, a resource read,
# a prompt, and that the calls show up in /metrics.
set -euo pipefail

MCP_URL=${MCP_URL:-http://127.0.0.1:8080}
METRICS_URL=${METRICS_URL:-http://127.0.0.1:9090}
TOKEN=${TOKEN:?TOKEN must be set}
PROTO=2025-06-18

fail() { echo "FAIL: $*" >&2; exit 1; }
pass() { echo "ok   $*"; }

# Wait up to ~15s for the server to come up.
for _ in $(seq 1 30); do
  curl -fsS "$MCP_URL/healthz" >/dev/null 2>&1 && break
  sleep 0.5
done
[[ $(curl -fsS "$MCP_URL/healthz") == ok ]] || fail "healthz"
pass "healthz"

code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$MCP_URL/mcp" -H 'Content-Type: application/json' -d '{}')
[[ $code == 401 ]] || fail "missing token returned $code, want 401"
pass "auth rejects missing token"

H=(-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H "Authorization: Bearer $TOKEN")

# Handshake: capture the session id header.
sid=$(curl -fsS -D - -o /dev/null -X POST "$MCP_URL/mcp" "${H[@]}" \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"'$PROTO'","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}' |
  awk -F': ' 'tolower($1)=="mcp-session-id"{print $2}' | tr -d '\r')
[[ -n $sid ]] || fail "no Mcp-Session-Id from initialize"
pass "initialize (session ${sid:0:8}...)"

S=("${H[@]}" -H "Mcp-Session-Id: $sid" -H "Mcp-Protocol-Version: $PROTO")
curl -fsS -o /dev/null -X POST "$MCP_URL/mcp" "${S[@]}" -d '{"jsonrpc":"2.0","method":"notifications/initialized"}'

# rpc <id> <method> <params-json>: prints the JSON-RPC response (SSE or plain JSON).
rpc() {
  curl -fsS -X POST "$MCP_URL/mcp" "${S[@]}" \
    -d '{"jsonrpc":"2.0","id":'"$1"',"method":"'"$2"'","params":'"$3"'}' |
    sed -n 's/^data: //p; /^{/p'
}

out=$(rpc 2 tools/call '{"name":"hash","arguments":{"text":"hello","algorithm":"md5"}}')
grep -q 5d41402abc4b2a76b9719d911017c592 <<<"$out" || fail "tools/call hash: $out"
pass "tools/call hash"

out=$(rpc 3 resources/read '{"uri":"myutils://timezone/Asia/Kuala_Lumpur"}')
grep -q '+08:00' <<<"$out" || fail "resources/read: $out"
pass "resources/read timezone (tzdata embedded)"

out=$(rpc 4 prompts/get '{"name":"write_cron","arguments":{"schedule":"every day at 9am"}}')
grep -q 'cron_explain' <<<"$out" || fail "prompts/get: $out"
pass "prompts/get write_cron"

metrics=$(curl -fsS "$METRICS_URL/metrics")
grep -q 'mcp_server_requests_total{method="tools/call",outcome="ok",target="hash"} 1' <<<"$metrics" || fail "tool call not in /metrics"
grep -q 'mcp_http_requests_total{code="401"' <<<"$metrics" || fail "401 not in /metrics"
pass "metrics recorded"

echo "smoke test passed"
