package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akmshasan/my-utils/internal/oauth/oauthtest"
)

// env builds a getenv func from a map (the real environment is never read
// for MCP_* settings, so tests are hermetic).
func env(kv map[string]string) func(string) string {
	return func(k string) string { return kv[k] }
}

// syncBuffer is a goroutine-safe bytes.Buffer for capturing logs.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func runSync(t *testing.T, args []string, kv map[string]string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb syncBuffer
	code = run(t.Context(), args, env(kv), io.NopCloser(strings.NewReader("")), &out, &errb)
	return code, out.String(), errb.String()
}

func TestVersionAndHelp(t *testing.T) {
	if code, out, _ := runSync(t, []string{"-version"}, nil); code != 0 || strings.TrimSpace(out) != version {
		t.Errorf("-version: code %d, out %q", code, out)
	}
	if code, _, errOut := runSync(t, []string{"-h"}, nil); code != 0 || !strings.Contains(errOut, "-transport") {
		t.Errorf("-h: code %d, usage %q", code, errOut)
	}
}

func TestConfigErrors(t *testing.T) {
	cases := map[string]struct {
		args []string
		env  map[string]string
		want string
	}{
		"unknown flag":      {[]string{"-nope"}, nil, "flag provided but not defined"},
		"extra args":        {[]string{"serve"}, nil, "unexpected arguments"},
		"unknown transport": {[]string{"-transport", "grpc"}, nil, `unknown transport "grpc"`},
		"token and oauth": {nil, map[string]string{
			"MCP_AUTH_TOKEN": "x", "MCP_OAUTH_ISSUER": "https://idp.example.com",
		}, "not both"},
		"oauth missing resource": {nil, map[string]string{"MCP_OAUTH_ISSUER": "https://idp.example.com"}, "resource URL is required"},
		"tool scopes malformed": {nil, map[string]string{
			"MCP_OAUTH_ISSUER": "https://idp.example.com", "MCP_RESOURCE_URL": "https://mcp.example.com/mcp",
			"MCP_OAUTH_TOOL_SCOPES": "jwt_decode",
		}, "MCP_OAUTH_TOOL_SCOPES"},
		"tool scopes typo": {[]string{"-transport", "http"}, map[string]string{
			"MCP_OAUTH_ISSUER": "https://idp.example.com", "MCP_RESOURCE_URL": "https://mcp.example.com/mcp",
			"MCP_OAUTH_TOOL_SCOPES": "jwt_decod=mcp:jwt",
		}, `unknown tool \"jwt_decod\"`},
		"oauth plain http": {nil, map[string]string{
			"MCP_OAUTH_ISSUER": "http://idp.example.com", "MCP_RESOURCE_URL": "https://mcp.example.com/mcp",
		}, "must use https"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			code, _, errOut := runSync(t, tc.args, tc.env)
			if code != 2 || !strings.Contains(errOut, tc.want) {
				t.Errorf("code %d, stderr %q, want 2 and %q", code, errOut, tc.want)
			}
		})
	}
}

func TestParseConfigFromEnv(t *testing.T) {
	cfg, err := parseConfig(nil, env(map[string]string{
		"MCP_TRANSPORT": "http", "MCP_ADDR": ":9999", "MCP_METRICS_ADDR": ":9091", "MCP_LOG_LEVEL": "debug",
		"MCP_OAUTH_ISSUER": "https://idp.example.com", "MCP_RESOURCE_URL": "https://mcp.example.com/mcp",
		"MCP_OAUTH_REQUIRED_SCOPES": "mcp:tools,mcp:resources", "MCP_OAUTH_AUDIENCE": "api://my-utils",
	}), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.transport != "http" || cfg.addr != ":9999" || cfg.metricsAddr != ":9091" || cfg.logLevel != "debug" {
		t.Errorf("cfg = %+v", cfg)
	}
	if cfg.oauth == nil || len(cfg.oauth.RequiredScopes) != 2 || cfg.oauth.Audience != "api://my-utils" {
		t.Errorf("oauth = %+v", cfg.oauth)
	}
	// Flags win over env.
	cfg, _ = parseConfig([]string{"-addr", ":1"}, env(map[string]string{"MCP_ADDR": ":2"}), io.Discard)
	if cfg.addr != ":1" {
		t.Errorf("flag should override env, got %s", cfg.addr)
	}
}

func TestStdioTransport(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var errb syncBuffer
	done := make(chan int, 1)
	go func() { done <- run(t.Context(), nil, env(nil), inR, outW, &errb); outW.Close() }()

	send := func(msg string) {
		if _, err := io.WriteString(inW, msg+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	lines := bufio.NewScanner(outR)
	recv := func() map[string]any {
		if !lines.Scan() {
			t.Fatalf("no response; stderr: %s", errb.String())
		}
		var m map[string]any
		if err := json.Unmarshal(lines.Bytes(), &m); err != nil {
			t.Fatalf("stdout is not clean JSON-RPC: %q", lines.Text())
		}
		return m
	}

	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`)
	if info := recv()["result"].(map[string]any)["serverInfo"].(map[string]any); info["name"] != "my-utils" {
		t.Errorf("serverInfo = %v", info)
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"hash","arguments":{"text":"hello","algorithm":"md5"}}}`)
	if res := recv(); !strings.Contains(fmt.Sprint(res["result"]), "5d41402abc4b2a76b9719d911017c592") {
		t.Errorf("tools/call = %v", res)
	}

	inW.Close() // client hangs up -> server exits
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit code %d after stdin EOF; stderr: %s", code, errb.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("server did not exit after stdin closed")
	}
}

// startHTTP runs the binary's run() in HTTP mode and waits for /healthz.
func startHTTP(t *testing.T, kv map[string]string, extraArgs ...string) (base string, stop func() int, logs *syncBuffer) {
	t.Helper()
	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(t.Context())
	logs = &syncBuffer{}
	done := make(chan int, 1)
	args := append([]string{"-transport", "http", "-addr", addr}, extraArgs...)
	go func() { done <- run(ctx, args, env(kv), io.NopCloser(strings.NewReader("")), io.Discard, logs) }()

	base = "http://" + addr
	deadline := time.Now().Add(10 * time.Second)
	for {
		if resp, err := http.Get(base + "/healthz"); err == nil {
			resp.Body.Close()
			break
		}
		select {
		case code := <-done:
			t.Fatalf("server exited early with %d: %s", code, logs.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("server not ready: %s", logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	stop = func() int {
		cancel()
		select {
		case code := <-done:
			return code
		case <-time.After(15 * time.Second):
			t.Fatal("server did not shut down")
			return -1
		}
	}
	return base, stop, logs
}

func status(t *testing.T, method, url, token string) (int, http.Header) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(`{}`))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode, resp.Header
}

func TestHTTPWithStaticTokenAndMetrics(t *testing.T) {
	metricsAddr := freeAddr(t)
	base, stop, logs := startHTTP(t, map[string]string{"MCP_AUTH_TOKEN": "s3cret"}, "-metrics-addr", metricsAddr)

	if code, _ := status(t, http.MethodPost, base+"/mcp", ""); code != http.StatusUnauthorized {
		t.Errorf("no token: %d", code)
	}
	if code, _ := status(t, http.MethodGet, "http://"+metricsAddr+"/metrics", ""); code != http.StatusOK {
		t.Errorf("/metrics: %d", code)
	}
	if code := stop(); code != 0 {
		t.Errorf("exit code %d; logs: %s", code, logs.String())
	}
	if !strings.Contains(logs.String(), "auth=token") || !strings.Contains(logs.String(), "shutting down") {
		t.Errorf("logs: %s", logs.String())
	}
}

func TestHTTPWithoutAuthWarns(t *testing.T) {
	base, stop, logs := startHTTP(t, nil)
	if code, _ := status(t, http.MethodGet, base+"/healthz", ""); code != http.StatusOK {
		t.Errorf("healthz: %d", code)
	}
	stop()
	if !strings.Contains(logs.String(), "UNAUTHENTICATED") {
		t.Error("expected a warning about running without auth")
	}
}

func TestHTTPWithOAuth(t *testing.T) {
	iss := oauthtest.NewIssuer(t)
	addr := freeAddr(t)
	resource := "http://" + addr + "/mcp"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	logs := &syncBuffer{}
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"-transport", "http", "-addr", addr}, env(map[string]string{
			"MCP_OAUTH_ISSUER": iss.URL, "MCP_RESOURCE_URL": resource, "MCP_OAUTH_REQUIRED_SCOPES": "mcp:tools",
		}), io.NopCloser(strings.NewReader("")), io.Discard, logs)
	}()
	base := "http://" + addr
	for i := 0; ; i++ {
		if resp, err := http.Get(base + "/healthz"); err == nil {
			resp.Body.Close()
			break
		}
		if i > 500 {
			t.Fatalf("not ready: %s", logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}

	code, hdr := status(t, http.MethodPost, base+"/mcp", "")
	if code != http.StatusUnauthorized || !strings.Contains(hdr.Get("WWW-Authenticate"), "/.well-known/oauth-protected-resource/mcp") {
		t.Errorf("challenge: %d %q", code, hdr.Get("WWW-Authenticate"))
	}
	if code, _ := status(t, http.MethodGet, base+"/.well-known/oauth-protected-resource/mcp", ""); code != http.StatusOK {
		t.Errorf("metadata: %d", code)
	}
	if code, _ := status(t, http.MethodPost, base+"/mcp", iss.Mint(iss.Claims(resource))); code == http.StatusUnauthorized || code == http.StatusForbidden {
		t.Errorf("valid token rejected: %d", code)
	}
	cancel()
	if code := <-done; code != 0 {
		t.Errorf("exit %d: %s", code, logs.String())
	}
}

func TestOAuthDiscoveryFailureExits1(t *testing.T) {
	code, _, errOut := runSync(t, []string{"-transport", "http", "-addr", freeAddr(t)}, map[string]string{
		"MCP_OAUTH_ISSUER": "http://127.0.0.1:1", "MCP_RESOURCE_URL": "http://127.0.0.1:8080/mcp",
	})
	if code != 1 || !strings.Contains(errOut, "auth setup failed") {
		t.Errorf("code %d, stderr %q", code, errOut)
	}
}

func TestMetricsPortInUseExits1(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	code, _, errOut := runSync(t, []string{"-transport", "http", "-addr", freeAddr(t), "-metrics-addr", busy.Addr().String()},
		map[string]string{"MCP_AUTH_TOKEN": "x"})
	if code != 1 || !strings.Contains(errOut, "metrics server failed") {
		t.Errorf("code %d (want 1, not a 'clean' 0), stderr %q", code, errOut)
	}
}

func TestHTTPPortInUseExits1(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	code, _, errOut := runSync(t, []string{"-transport", "http", "-addr", busy.Addr().String()}, map[string]string{"MCP_AUTH_TOKEN": "x"})
	if code != 1 || !strings.Contains(errOut, "address already in use") {
		t.Errorf("code %d, stderr %q", code, errOut)
	}
}

func TestBadTracingConfigExits1(t *testing.T) {
	t.Setenv("OTEL_TRACES_EXPORTER", "bogus") // tracing reads the standard OTEL_* env itself
	code, _, errOut := runSync(t, nil, nil)
	if code != 1 || !strings.Contains(errOut, "tracing setup failed") {
		t.Errorf("code %d, stderr %q", code, errOut)
	}
}

func TestNewLoggerLevels(t *testing.T) {
	var b syncBuffer
	newLogger("warn", &b).Info("hidden")
	newLogger("not-a-level", &b).Info("shown-at-default-info")
	if strings.Contains(b.String(), "hidden") || !strings.Contains(b.String(), "shown-at-default-info") {
		t.Errorf("logs: %s", b.String())
	}
}
