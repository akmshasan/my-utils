# my-utils MCP server

[![CI](https://github.com/akmshasan/my-utils/actions/workflows/ci.yml/badge.svg)](https://github.com/akmshasan/my-utils/actions/workflows/ci.yml)

Learning project: an [MCP](https://modelcontextprotocol.io) server in Go using the
official SDK (`github.com/modelcontextprotocol/go-sdk`).
Transports: **stdio** (default) and **Streamable HTTP**.

## Tools

| Tool               | What it does                                                  |
|--------------------|---------------------------------------------------------------|
| `uuid_generate`    | UUID v4 / v7, 1–100 at a time                                 |
| `hash`             | md5 / sha1 / sha256 / sha512, hex or base64 output            |
| `base64_encode`    | text → base64 (std, url, raw-std, raw-url)                    |
| `base64_decode`    | base64 → text (binary shown as hex)                           |
| `jwt_decode`       | header + payload, exp/iat/nbf as dates, expired flag (no signature check) |
| `timezone_convert` | convert a time between IANA zones, DST-aware                  |
| `cron_explain`     | validate cron, show fields, list next N runs in a timezone    |

## Resources

| URI                                   | Kind     | Content                                     |
|---------------------------------------|----------|---------------------------------------------|
| `myutils://cheatsheet/cron`          | static   | cron syntax cheatsheet (markdown, embedded) |
| `myutils://timezones/common`         | static   | ~25 common zones with current time/offset (JSON) |
| `myutils://timezone/{+zone}`         | template | one zone, e.g. `myutils://timezone/Asia/Dhaka` |

## Prompts

| Prompt            | Arguments                                  | What it sets up                                     |
|-------------------|--------------------------------------------|-----------------------------------------------------|
| `debug_jwt`       | `token`*                                   | decode with `jwt_decode`, explain, flag problems    |
| `write_cron`      | `schedule`*, `timezone`                    | embeds the cron cheatsheet, then verify with `cron_explain` |
| `meeting_planner` | `zones`*, `working_hours`, `date`          | find overlap using `timezone_convert`               |

`*` = required. In Claude Code they show up as `/mcp__my-utils__<name>`.

## Layout

```
cmd/my-utils/main.go        flags, logger, signals, picks the transport
internal/server/          New(): one constructor that registers everything (+ protocol tests)
internal/httpserver/      Streamable HTTP: /mcp, /healthz, bearer auth, graceful shutdown
internal/resources/       static resources + resource template (cheatsheet embedded via go:embed)
internal/prompts/         prompt templates
internal/oauth/           OAuth 2.1 resource server: JWT verification, RFC 9728 metadata
internal/oauth/oauthtest/ fake identity provider for tests (discovery, JWKS, token minting)
internal/telemetry/       OTel tracing setup, Prometheus metrics, MCP middleware (spans + metrics)
internal/tools/
  register.go             registers every tool
  <tool>.go               Input/Output structs + pure logic + thin handler
  tools_test.go           unit tests for the pure logic
  e2e_test.go             full MCP client <-> server tests over an in-memory transport
```

## Commands

```sh
make build     # -> bin/my-utils
make test      # go test -race ./...
make cover     # coverage across packages (as CI measures it; CI fails below 85%)
make e2e-keycloak  # OAuth end-to-end against a real Keycloak (Docker)
make run-http  # HTTP on 127.0.0.1:8080/mcp, metrics on :9090
make obs-up    # local server + Jaeger + Prometheus
make inspect   # MCP Inspector web UI (needs Node.js)
make ci                       # what CI runs (lint, staticcheck, test, vuln, helm)
make docker-build / docker-run
make helm-lint / helm-template
```

## Running over HTTP

```sh
MCP_AUTH_TOKEN=change-me ./bin/my-utils -transport http -addr 127.0.0.1:8080
```

| Flag / env                         | Default          | Notes                                         |
|------------------------------------|------------------|-----------------------------------------------|
| `-transport` / `MCP_TRANSPORT`     | `stdio`          | `stdio` or `http`                             |
| `-addr` / `MCP_ADDR`               | `127.0.0.1:8080` | use `:8080` in a container                    |
| `MCP_AUTH_TOKEN` (env only)        | unset            | static token: `/mcp` requires `Authorization: Bearer <token>` |
| `MCP_OAUTH_*` (env only)           | unset            | OAuth 2.1 instead of a static token, see [Authentication](#authentication) |
| `-stateless`                       | off              | no sessions; easier horizontal scaling        |
| `-log-level` / `MCP_LOG_LEVEL`     | `info`           | `debug` logs every HTTP request               |

Endpoints: `POST/GET/DELETE /mcp` (MCP), `GET /healthz` (no auth, for probes).

Connect Claude Code to it:

```sh
claude mcp add --transport http my-utils-http http://127.0.0.1:8080/mcp \
  --header "Authorization: Bearer change-me"
```

## Authentication

HTTP mode supports three modes. Pick one with environment variables:

| Mode | Set | Good for |
|---|---|---|
| none | nothing (logs a warning) | localhost experiments |
| static token | `MCP_AUTH_TOKEN` | personal use, internal services |
| **OAuth 2.1** | `MCP_OAUTH_ISSUER` + `MCP_RESOURCE_URL` | multiple users, per-user identity, revocable short-lived tokens |

### OAuth 2.1 (MCP authorization spec)

The server is an OAuth **resource server**: it never sees passwords or issues tokens.
An external identity provider (Keycloak, Auth0, Entra ID, Okta, ...) does that.

```
client ── /mcp (no token) ──────────────▶ my-utils: 401, WWW-Authenticate: Bearer resource_metadata="https://mcp.example.com/.well-known/oauth-protected-resource/mcp"
client ── GET that metadata ────────────▶ my-utils: { "authorization_servers": ["https://idp.example.com/realms/mcp"], ... }
client ── login (auth code + PKCE) ─────▶ identity provider ──▶ JWT access token (aud = https://mcp.example.com/mcp)
client ── /mcp + Bearer <JWT> ──────────▶ my-utils: checks signature (JWKS), iss, aud, exp, required scopes
```

| Env | Required | Meaning |
|---|---|---|
| `MCP_OAUTH_ISSUER` | yes | issuer URL, must equal the token's `iss` |
| `MCP_RESOURCE_URL` | yes | this server's public URL **including `/mcp`**; the default expected audience |
| `MCP_OAUTH_AUDIENCE` | no | expected `aud` if your IdP uses something else (e.g. an Auth0 API identifier) |
| `MCP_OAUTH_JWKS_URL` | no | skip OIDC discovery and use this key set directly |
| `MCP_OAUTH_REQUIRED_SCOPES` | no | space/comma list; tokens missing any get **403** `insufficient_scope` |
| `MCP_OAUTH_TOOL_SCOPES` | no | extra scopes per tool, `tool=scope1 scope2;tool2=scope3`, e.g. `jwt_decode=mcp:jwt` |

What is enforced:
- **Signature** against the issuer's JWKS. Keys are cached and re-fetched on an unknown `kid`, so rotation just works.
  Only asymmetric algorithms (RS/PS/ES/EdDSA): no `none`, no HMAC.
- **Audience** (RFC 8707): a token minted for another API is rejected even if it is otherwise valid.
- **Expiry** (`exp` is required) with 30s clock skew, **issuer**, **required scopes**
  (`scope` string or `scp` array).
- HTTPS for the issuer and resource URL (plain HTTP allowed only for `localhost`).
- Invalid or expired token: **401** `error="invalid_token"`; missing scope: **403** `error="insufficient_scope"`.
- The caller's identity (`sub`, `client_id`) is added to trace spans as `user.id` / `oauth.client_id`.

### Per-tool scopes and step-up

`MCP_OAUTH_TOOL_SCOPES=jwt_decode=mcp:jwt` means every call still needs the required scopes, and
`jwt_decode` also needs `mcp:jwt`. Calling it without that scope returns

```
HTTP 403   WWW-Authenticate: Bearer error="insufficient_scope", scope="mcp:tools mcp:jwt", resource_metadata="..."
```

That tells the client which scope to ask for when it re-authorizes ("step-up", MCP spec), so users
grant sensitive scopes only when they first use the tool that needs them.

It is enforced twice, on purpose:
1. **HTTP layer:** peeks at the JSON-RPC body to return the spec's 403 + challenge.
2. **MCP layer:** re-checks on the request *as the SDK parsed it*. This is the authoritative check,
   so a body that two JSON parsers read differently cannot sneak past.

The metadata document lists all scopes (`scopes_supported`), and an unknown tool name in the config
stops the server at startup, so a typo can't leave a tool unprotected.

### Testing against a real identity provider

```sh
make e2e-keycloak        # Docker: Keycloak + realm-mcp.json, then 12 checks with real tokens
```

`deploy/keycloak/realm-mcp.json` holds the test realm: an `mcp:tools` scope with an audience mapper,
an optional `mcp:jwt` scope, and three **test-only** clients (valid, wrong audience, missing scope).
The script checks valid/invalid/tampered tokens, the per-tool step-up, and signing-key rotation while
the server keeps running. CI runs it on every PR.

Example with Keycloak:

```sh
MCP_OAUTH_ISSUER=https://keycloak.example.com/realms/mcp \
MCP_RESOURCE_URL=https://mcp.example.com/mcp \
MCP_OAUTH_REQUIRED_SCOPES=mcp:tools \
  ./bin/my-utils -transport http -addr :8080
```

Keycloak setup, in short: create realm `mcp`, a client scope `mcp:tools`, and an **Audience mapper**
on that scope that adds `https://mcp.example.com/mcp` to `aud` (Keycloak does not add it by default:
this is the most common reason for "invalid audience" errors). Then connect with
`claude mcp add --transport http my-utils https://mcp.example.com/mcp`: Claude Code reads the 401,
finds Keycloak through the metadata, and opens a browser to log in.

## Observability

### Metrics (Prometheus)

Enabled with `-metrics-addr :9090` (env `MCP_METRICS_ADDR`; the Docker image sets it).
It is served on a **separate port** from MCP: no auth needed for scraping, and it is
never exposed through the MCP ingress.

| Metric | Labels | Meaning |
|---|---|---|
| `mcp_server_requests_total` | `method`, `target`, `outcome` | every MCP message; `outcome` = `ok` / `tool_error` / `error` |
| `mcp_server_request_duration_seconds` | `method`, `target` | handling time (histogram) |
| `mcp_server_requests_in_flight` | | MCP requests being handled now |
| `mcp_http_requests_total` / `_duration_seconds` / `_in_flight` | `method`, `code` | HTTP level, including 401s |
| `mcp_server_build_info` | `version`, `goversion` | always 1 |
| `go_*`, `process_*` | | runtime: goroutines, GC, memory, CPU, file descriptors |

**Cardinality guards:** `target` is the tool/prompt name only if the server accepted the request
(made-up tool names become `unknown`). Resources use their template name (`timezone-info`),
never the URI. Unknown methods become `other`.

Useful PromQL:

```promql
sum by (target) (rate(mcp_server_requests_total{method="tools/call"}[5m]))                 # tool calls/s
sum by (target) (rate(mcp_server_requests_total{method="tools/call",outcome!="ok"}[5m]))
  / sum by (target) (rate(mcp_server_requests_total{method="tools/call"}[5m]))             # error ratio
histogram_quantile(0.99, sum by (le, target) (rate(mcp_server_request_duration_seconds_bucket{method="tools/call"}[5m])))  # p99
sum(rate(mcp_http_requests_total{code="401"}[5m]))                                          # auth failures
```

### Tracing (OpenTelemetry)

Configured only through standard env vars, so any OTLP backend works:

```sh
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318 ./bin/my-utils -transport http   # OTLP/HTTP
OTEL_TRACES_EXPORTER=console ./bin/my-utils -transport http                        # spans to stderr
```

| Env | Effect |
|---|---|
| `OTEL_TRACES_EXPORTER` | `otlp`, `console`, `none` (default: `otlp` if an endpoint is set, else `none`) |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | collector URL (port 4318 = OTLP/HTTP) |
| `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES` | service identity, e.g. `deployment.environment=prod` |
| `OTEL_TRACES_SAMPLER`, `OTEL_TRACES_SAMPLER_ARG` | e.g. `parentbased_traceidratio` + `0.1` |

- One **SERVER span per MCP request**, named per the OTel MCP semantic conventions:
  `tools/call hash`, `resources/read timezone-info`, `prompts/get write_cron`.
- Attributes: `mcp.method.name`, `mcp.session.id`, `jsonrpc.request.id`, `gen_ai.tool.name`,
  `gen_ai.prompt.name`, `mcp.resource.uri`, `error.type`.
- **Trace continuation:** the parent comes from `params._meta.traceparent` (the MCP convention,
  works over stdio too) or from the HTTP `traceparent` header.
- Tool errors set span status `Error`. A warning log line carries `trace_id`/`span_id`, so you
  can jump from a log line to its trace.
- Notifications are counted in metrics but not traced, to keep noise down.
- Spans are batched and flushed on shutdown (`main` returns through `run()` so the defers run).

### Local playground

```sh
make obs-up     # MCP server + Jaeger + Prometheus via docker compose
make obs-down
```

Jaeger: http://localhost:16686, Prometheus: http://localhost:9091, MCP: http://localhost:8080/mcp (token `dev-token`).

## CI/CD (GitHub Actions)

`.github/workflows/ci.yml` runs on every push to `main`, every PR, and `v*` tags.

| Job | What it checks / does |
|---|---|
| **go** | `go mod tidy -diff`, gofmt + vet, staticcheck, `go test -race` with cross-package coverage (**fails below 85%**), govulncheck |
| **keycloak-e2e** | real Keycloak in Docker + the binary: 12 OAuth checks incl. step-up and key rotation |
| **helm** | `helm lint --strict` (defaults + all features), kubeconform against Kubernetes + CRD schemas, the multi-replica guard |
| **docker** | builds the image, runs it, `scripts/smoke-test.sh` (health, auth, MCP handshake, tool/resource/prompt, metrics), checks non-root and a clean SIGTERM exit. On `main`/tags: multi-arch (amd64+arm64) push to `ghcr.io/akmshasan/my-utils` with SBOM + provenance |
| **chart** | `v*` tags only: `helm push` to `oci://ghcr.io/akmshasan/charts/my-utils` |

Image tags: `latest` + `sha-<short>` from `main`; `1.2.3` + `1.2` from tag `v1.2.3`.

Releasing:

```sh
git tag v0.1.0 && git push origin v0.1.0
helm install my-utils oci://ghcr.io/akmshasan/charts/my-utils --version 0.1.0 -n mcp --create-namespace
```

Security practices:
- `permissions: contents: read` by default; only publishing jobs get `packages: write`.
- Third-party actions are pinned to **commit SHAs** (a tag can be moved by an attacker). Go tools are pinned by version.
- `persist-credentials: false` on checkout, so the token is not left in `.git/config`.
- Dependabot (`.github/dependabot.yml`) opens weekly PRs for Go modules, actions and base images.

Run the same checks locally: `make ci`. Smoke test a running server: `make run-http` then `make smoke TOKEN=...`.

## Docker

```sh
make docker-build                    # image my-utils:<git-version>
make docker-run                      # http://127.0.0.1:8080/mcp, token "dev-token"
make docker-buildx IMAGE=<registry>/my-utils   # multi-arch amd64+arm64, pushes
```

- Multi-stage build: `golang:1.27-alpine` compiles a static binary (`CGO_ENABLED=0`),
  and the runtime is `gcr.io/distroless/static-debian12:nonroot` (no shell, UID 65532, a few MB).
- `--platform=$BUILDPLATFORM` + `GOOS/GOARCH`: Go cross-compiles, so no QEMU emulation.
- Module download sits in its own layer and BuildKit cache mounts keep rebuilds fast.
- The image defaults to `MCP_TRANSPORT=http`, `MCP_ADDR=:8080`. For stdio:
  `docker run -i --rm -e MCP_TRANSPORT=stdio my-utils:dev`.
- No `HEALTHCHECK`: distroless has no curl. Kubernetes probes use `/healthz` directly.

## Helm (Kubernetes)

Chart: `deploy/helm/my-utils`.

```sh
make helm-lint
helm upgrade --install my-utils deploy/helm/my-utils -n mcp --create-namespace \
  --set image.tag=<version>      # image defaults to ghcr.io/akmshasan/my-utils
helm test my-utils -n mcp           # wget /healthz from inside the cluster
```

| Value                      | Default | Notes |
|----------------------------|---------|-------|
| `mcp.stateless`            | `false` | must be `true` for >1 replica or HPA. The chart **fails** otherwise, because sessions live in one pod's memory |
| `auth.mode`                | `token` | `token` (Secret → `MCP_AUTH_TOKEN`), `oauth`, or `none` |
| `auth.oauth.issuer` / `.resourceURL` | `""` | required for `oauth`; `resourceURL` must end with `/mcp` (checked at install) |
| `auth.oauth.audience` / `.jwksURL` / `.requiredScopes` | empty | optional OAuth settings |
| `auth.oauth.toolScopes` | `{}` | per-tool scopes, e.g. `{jwt_decode: [mcp:jwt]}` |
| `auth.existingSecret`      | `""`    | use your own Secret (External Secrets, Sealed Secrets); otherwise the chart creates one |
| `auth.token`               | `""`    | empty = random token generated once and kept across upgrades (`lookup`) |
| `ingress.*`                | off     | SSE needs proxy buffering off + long timeouts (see `values.yaml`) |
| `autoscaling.*` / `podDisruptionBudget.*` | off | for stateless multi-replica |
| `metrics.enabled` / `.port` | `true` / `9090` | separate container + Service port named `metrics` |
| `metrics.serviceMonitor.enabled` | `false` | Prometheus Operator CRD (the VictoriaMetrics operator converts it) |
| `metrics.podAnnotations` | `false` | `prometheus.io/scrape` annotations instead |
| `tracing.enabled` / `.endpoint` | off | sets `OTEL_*` env, adds `k8s.namespace.name` and `k8s.pod.name` |
| `tracing.sampler` / `.samplerArg` | `parentbased_traceidratio` / `0.1` | sample 10% of new traces |

Built in: non-root, read-only root FS, all capabilities dropped, seccomp `RuntimeDefault`,
no ServiceAccount token mounted, liveness/readiness on `/healthz`, a 30s grace period (longer
than the server's 10s graceful shutdown), memory limit without a CPU limit (avoids throttling),
and pod rollout when the chart-managed token changes (`checksum/auth`).

## Use with Claude Code

```sh
claude mcp add my-utils -- "$PWD/bin/my-utils"   # run from the repo root
```

Then in Claude Code: `/mcp` to check it is connected, and ask e.g.
"what time is 9am KL in New York?" or "explain cron `*/15 9-17 * * 1-5`".

## Key concepts

- **stdout is the protocol.** With stdio transport, stdout carries JSON-RPC.
  Logs go to stderr only (`slog` → `os.Stderr`). A stray `fmt.Println` breaks the client.
- **Schemas from structs.** `mcp.AddTool` is generic; the SDK builds the input/output
  JSON Schema from the `In`/`Out` types. `json` tags give field names,
  `jsonschema` tags give descriptions (the LLM reads these, so write them well).
  The SDK validates arguments against the schema before your handler runs.
- **Tool errors vs protocol errors.** A Go `error` returned from a handler becomes a
  result with `isError: true`, so the model sees the message and can fix its input.
  Use that for bad input. Protocol errors are for broken requests (unknown tool, and so on).
- **Structured output.** Returning a typed `Out` fills `structuredContent` and a JSON
  text copy in `content` for older clients.
- **Annotations.** `ReadOnlyHint` and `OpenWorldHint` tell clients the tool is safe and
  offline, which helps with auto-approval.
- **Bounded inputs.** Every tool caps input size and counts. Do this in production too:
  LLMs will sometimes send huge or odd inputs.
- **`time/tzdata` import** embeds the timezone database, so the binary works in
  `scratch`/distroless containers without `/usr/share/zoneinfo`.
- **Three primitives, three controllers.** Tools are chosen by the *model*. Resources are
  attached by the *app/user* (`@` mentions in Claude Code). Prompts are picked by the *user*
  (slash commands).
- **Resource templates** use RFC 6570. `{zone}` would not match `America/New_York`;
  `{+zone}` (reserved expansion) allows `/`.
- **Unknown resource -> `mcp.ResourceNotFoundError`**, a proper protocol error, not a
  generic failure.
- **Prompts can embed resources** (`write_cron` ships the cheatsheet inline).
- **Streamable HTTP** uses one endpoint. The session id is in the `Mcp-Session-Id` header.
  Stateful mode needs sticky sessions behind a load balancer; `-stateless` does not.
- **HTTP security in place:** bearer auth (constant-time compare), DNS-rebinding protection
  for localhost (SDK default), browser cross-origin protection, request body limit,
  `ReadHeaderTimeout`, graceful shutdown on SIGTERM, idle session reaping.
  Secrets come from env, never flags (flags show in `ps`).

## Next steps

1. Alerting rules (PrometheusRule) + a Grafana dashboard for the metrics above.
