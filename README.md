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
| `MCP_AUTH_TOKEN` (env only)        | unset            | when set, `/mcp` requires `Authorization: Bearer <token>` |
| `-stateless`                       | off              | no sessions; easier horizontal scaling        |
| `-log-level`                       | `info`           | `debug` logs every HTTP request               |

Endpoints: `POST/GET/DELETE /mcp` (MCP), `GET /healthz` (no auth, for probes).

Connect Claude Code to it:

```sh
claude mcp add --transport http my-utils-http http://127.0.0.1:8080/mcp \
  --header "Authorization: Bearer change-me"
```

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
| **go** | `go mod tidy -diff`, gofmt + vet, staticcheck, `go test -race` with coverage (in the run summary), govulncheck |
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
| `auth.enabled`             | `true`  | bearer token from a Secret, passed as `MCP_AUTH_TOKEN` |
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
2. OAuth 2.1 instead of a static token (SDK `auth` package, protected resource metadata).
