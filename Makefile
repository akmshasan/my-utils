BINARY  := bin/my-utils
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
# Same pinned tool versions as .github/workflows/ci.yml
STATICCHECK := honnef.co/go/tools/cmd/staticcheck@v0.8.2
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.10.0
IMAGE   ?= my-utils
CHART   := deploy/helm/my-utils

.PHONY: e2e-keycloak cover ci staticcheck vuln smoke build test lint run run-http inspect clean docker-build docker-buildx docker-run helm-lint helm-template obs-up obs-down

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/my-utils

test:
	go test -race ./...

# Same measurement as CI: counts code covered by tests in other packages.
cover:
	go test -race -count=1 -coverpkg=./... -coverprofile=coverage.out -covermode=atomic ./...
	go tool cover -func=coverage.out | tail -1
	@echo "HTML report: go tool cover -html=coverage.out"

# Roughly what CI's "go" + "helm" jobs run.
ci: lint staticcheck cover vuln helm-lint
	go mod tidy -diff

staticcheck:
	go run $(STATICCHECK) ./...

vuln:
	go run $(GOVULNCHECK) ./...

# OAuth against a real Keycloak in Docker (realm: deploy/keycloak/realm-mcp.json).
e2e-keycloak: build
	scripts/keycloak-e2e.sh

# Smoke test a running server (make run-http / docker-run / obs-up first).
smoke:
	TOKEN=$${TOKEN:-dev-token} scripts/smoke-test.sh

lint:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	go vet ./...

run: build
	./$(BINARY)

# HTTP on 127.0.0.1:8080/mcp. Set MCP_AUTH_TOKEN to require a bearer token.
run-http: build
	./$(BINARY) -transport http -metrics-addr 127.0.0.1:9090 -log-level debug

# Opens the MCP Inspector web UI (needs Node.js) connected to this server.
inspect: build
	npx @modelcontextprotocol/inspector ./$(BINARY)

clean:
	rm -rf bin

## ---- container ----

docker-build:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) .

# Multi-arch (amd64 for GKE nodes, arm64 for Apple Silicon / Arm nodes); pushes to the registry.
docker-buildx:
	docker buildx build --platform linux/amd64,linux/arm64 \
	  --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) --push .

# HTTP on localhost:8080 with token "dev-token".
docker-run:
	docker run --rm -p 127.0.0.1:8080:8080 -p 127.0.0.1:9090:9090 -e MCP_AUTH_TOKEN=dev-token $(IMAGE):$(VERSION) -log-level debug

## ---- local observability (server + Jaeger + Prometheus) ----

obs-up:
	docker compose -f deploy/compose/compose.yaml up --build -d
	@echo "MCP: http://localhost:8080/mcp (token dev-token) | Jaeger: http://localhost:16686 | Prometheus: http://localhost:9091"

obs-down:
	docker compose -f deploy/compose/compose.yaml down

## ---- helm ----

helm-lint:
	helm lint --strict $(CHART)
	helm lint --strict $(CHART) --set mcp.stateless=true,autoscaling.enabled=true,podDisruptionBudget.enabled=true,ingress.enabled=true
	helm lint --strict $(CHART) --set auth.mode=oauth,auth.oauth.issuer=https://idp.example.com,auth.oauth.resourceURL=https://mcp.example.com/mcp

helm-template:
	helm template my-utils $(CHART)
