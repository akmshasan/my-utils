#!/usr/bin/env bash
# End-to-end OAuth 2.1 test against a REAL identity provider (Keycloak).
#
#   make e2e-keycloak            # or: scripts/keycloak-e2e.sh  (needs Docker, curl, python3)
#   KEEP_KEYCLOAK=1 make e2e-keycloak   # leave Keycloak running afterwards (admin/admin on :8081)
#
# Starts Keycloak with deploy/keycloak/realm-mcp.json imported, runs the
# my-utils binary as an OAuth resource server against it, and checks real
# tokens: valid, wrong audience, missing scope, tampered, per-tool step-up,
# and signing-key rotation.
set -euo pipefail
cd "$(dirname "$0")/.."

KC_IMAGE=${KC_IMAGE:-quay.io/keycloak/keycloak:26.8.2}
KC_PORT=${KC_PORT:-8081}
BIN=${BIN:-./bin/my-utils}
NAME=my-utils-keycloak-e2e
KC=http://localhost:$KC_PORT
ISSUER=$KC/realms/mcp
MCP=http://127.0.0.1:18080             # fixed: it is the audience configured in the realm file
RESOURCE=$MCP/mcp
LOG=$(mktemp -t my-utils-e2e.XXXXXX)
PID=
CHECKS=0

cleanup() {
  local rc=$?
  [[ -n $PID ]] && kill "$PID" 2>/dev/null && wait "$PID" 2>/dev/null || true
  if (( rc != 0 )); then
    echo "---- my-utils log (last 40 lines) ----"; tail -40 "$LOG" || true
    echo "---- keycloak log (last 20 lines) ----"; docker logs "$NAME" 2>&1 | tail -20 || true
  fi
  [[ ${KEEP_KEYCLOAK:-} == 1 ]] || docker rm -f "$NAME" >/dev/null 2>&1 || true
  rm -f "$LOG"
}
trap cleanup EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }
pass() { CHECKS=$((CHECKS + 1)); printf 'ok   %s\n' "$*"; }

wait_for() { # url seconds
  for _ in $(seq 1 "$2"); do curl -fsS -o /dev/null "$1" 2>/dev/null && return 0; sleep 1; done
  fail "timed out waiting for $1"
}

# ---------- start Keycloak with the test realm ----------
docker rm -f "$NAME" >/dev/null 2>&1 || true
docker run -d --name "$NAME" -p "127.0.0.1:$KC_PORT:8080" \
  -v "$PWD/deploy/keycloak:/opt/keycloak/data/import:ro" \
  -e KC_BOOTSTRAP_ADMIN_USERNAME=admin -e KC_BOOTSTRAP_ADMIN_PASSWORD=admin \
  "$KC_IMAGE" start-dev --import-realm >/dev/null
wait_for "$ISSUER/.well-known/openid-configuration" 180
pass "Keycloak up, realm 'mcp' imported ($KC_IMAGE)"

# ---------- start my-utils as an OAuth resource server ----------
[[ -x $BIN ]] || make build >/dev/null
MCP_OAUTH_ISSUER=$ISSUER MCP_RESOURCE_URL=$RESOURCE \
MCP_OAUTH_REQUIRED_SCOPES=mcp:tools MCP_OAUTH_TOOL_SCOPES="jwt_decode=mcp:jwt" \
  "$BIN" -transport http -addr 127.0.0.1:18080 -stateless -log-level debug 2>"$LOG" &
PID=$!
wait_for "$MCP/healthz" 30
pass "my-utils up (OAuth mode, jwt_decode requires mcp:jwt)"

# ---------- helpers (arrays everywhere: no word-splitting surprises) ----------
token() { # client [scope]
  local args=(-fsS --data-urlencode grant_type=client_credentials
              --data-urlencode "client_id=$1" --data-urlencode "client_secret=$1-secret")
  [[ -n ${2:-} ]] && args+=(--data-urlencode "scope=$2")
  curl "${args[@]}" "$ISSUER/protocol/openid-connect/token" |
    python3 -c 'import sys,json; print(json.load(sys.stdin)["access_token"])'
}

claim() { # token claim
  python3 - "$1" "$2" <<'PY'
import sys, json, base64
part = 0 if sys.argv[2] == "kid" else 1   # kid lives in the header, claims in the payload
seg = sys.argv[1].split(".")[part]
print(json.loads(base64.urlsafe_b64decode(seg + "=="))[sys.argv[2]])
PY
}

# post <token-or-empty> <json-body>  -> sets CODE, CHALLENGE, BODY
post() {
  local args=(-sS -D - -o "$LOG.body" -X POST "$MCP/mcp"
              -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream')
  [[ -n $1 ]] && args+=(-H "Authorization: Bearer $1")
  local headers
  headers=$(curl "${args[@]}" -d "$2" | tr -d '\r')
  CODE=$(awk 'NR==1{print $2}' <<<"$headers")
  CHALLENGE=$(awk 'tolower($1)=="www-authenticate:"{$1=""; print}' <<<"$headers")
  BODY=$(cat "$LOG.body"); rm -f "$LOG.body"
}

INIT='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"e2e","version":"0"}}}'
call() { printf '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"%s","arguments":%s}}' "$1" "$2"; }
HASH=$(call hash '{"text":"hello","algorithm":"md5"}')
JWT=$(call jwt_decode '{"token":"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.x"}')

# ---------- checks ----------
post "" "$INIT"
[[ $CODE == 401 && $CHALLENGE == *"resource_metadata=\"$MCP/.well-known/oauth-protected-resource/mcp\""* ]] ||
  fail "no token: $CODE $CHALLENGE"
pass "no token -> 401 with resource_metadata challenge"

meta=$(curl -fsS "$MCP/.well-known/oauth-protected-resource/mcp")
python3 - "$meta" "$ISSUER" <<'PY' || fail "metadata: $meta"
import sys, json
m = json.loads(sys.argv[1])
assert m["authorization_servers"] == [sys.argv[2]], m
assert {"mcp:tools", "mcp:jwt"} <= set(m["scopes_supported"]), m
PY
pass "metadata names Keycloak and advertises mcp:tools + mcp:jwt"

T=$(token mcp-test)
post "$T" "$INIT"
[[ $CODE == 200 ]] || fail "valid token: $CODE $BODY"
pass "valid Keycloak token -> 200 (sub=$(claim "$T" sub | cut -c1-8)..., scope='$(claim "$T" scope)')"

post "$T" "$HASH"
[[ $CODE == 200 && $BODY == *5d41402abc4b2a76b9719d911017c592* ]] || fail "hash: $CODE $BODY"
pass "tools/call hash works"

post "$(token no-aud-client)" "$INIT"
[[ $CODE == 401 && $CHALLENGE == *'error="invalid_token"'* ]] || fail "wrong audience: $CODE $CHALLENGE"
pass "token for another audience -> 401 invalid_token"

post "$(token aud-only-client)" "$INIT"
[[ $CODE == 403 && $CHALLENGE == *'error="insufficient_scope"'* ]] || fail "missing scope: $CODE $CHALLENGE"
pass "right audience, no mcp:tools -> 403 insufficient_scope"

post "${T%?????}AAAAA" "$INIT"
[[ $CODE == 401 ]] || fail "tampered: $CODE"
pass "tampered signature -> 401"

post "$T" "$JWT"
[[ $CODE == 403 && $CHALLENGE == *'error="insufficient_scope"'* && $CHALLENGE == *'mcp:jwt'* ]] ||
  fail "step-up: $CODE $CHALLENGE"
pass "jwt_decode without mcp:jwt -> 403 asking for mcp:jwt (step-up)"

T2=$(token mcp-test mcp:jwt)
post "$T2" "$JWT"
[[ $CODE == 200 && $BODY == *signature_verified* ]] || fail "after step-up: $CODE $BODY"
pass "re-issued token with mcp:jwt -> jwt_decode works"

# Signing-key rotation: add a higher-priority key while my-utils keeps running.
old_kid=$(claim "$T" kid)
admin=$(curl -fsS --data-urlencode grant_type=password --data-urlencode client_id=admin-cli \
  --data-urlencode username=admin --data-urlencode password=admin \
  "$KC/realms/master/protocol/openid-connect/token" | python3 -c 'import sys,json; print(json.load(sys.stdin)["access_token"])')
realm_id=$(curl -fsS -H "Authorization: Bearer $admin" "$KC/admin/realms/mcp" | python3 -c 'import sys,json; print(json.load(sys.stdin)["id"])')
curl -fsS -o /dev/null -H "Authorization: Bearer $admin" -H 'Content-Type: application/json' \
  -d "{\"name\":\"rotated\",\"providerId\":\"rsa-generated\",\"providerType\":\"org.keycloak.keys.KeyProvider\",\"parentId\":\"$realm_id\",\"config\":{\"priority\":[\"500\"],\"algorithm\":[\"RS256\"]}}" \
  "$KC/admin/realms/mcp/components"
T3=$(token mcp-test)
new_kid=$(claim "$T3" kid)
[[ $new_kid != "$old_kid" ]] || fail "key rotation: kid did not change"
post "$T3" "$INIT"
[[ $CODE == 200 ]] || fail "after rotation: $CODE $CHALLENGE"
post "$T" "$INIT"
[[ $CODE == 200 ]] || fail "old-key token after rotation: $CODE"
pass "key rotation: new kid accepted without restart, old-key tokens still valid"

echo "keycloak e2e passed ($CHECKS checks)"
