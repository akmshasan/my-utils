package httpserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/akmshasan/my-utils/internal/server"
	"github.com/akmshasan/my-utils/internal/telemetry"
)

const token = "test-secret"

func startServer(t *testing.T, cfg Config) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(Handler(server.New("test", server.Options{}), cfg))
	t.Cleanup(ts.Close)
	return ts
}

// bearerTransport adds the Authorization header to every request.
type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func connectHTTP(t *testing.T, url, tok string) (*mcp.ClientSession, error) {
	t.Helper()
	hc := &http.Client{}
	if tok != "" {
		hc.Transport = bearerTransport{tok}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "http-test", Version: "test"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   url + MCPPath,
		HTTPClient: hc,
		MaxRetries: -1, // fail fast in tests
	}, nil)
	if err == nil {
		t.Cleanup(func() { cs.Close() })
	}
	return cs, err
}

func TestHealthz(t *testing.T) {
	ts := startServer(t, Config{Auth: StaticTokenAuth(token)})
	resp, err := http.Get(ts.URL + HealthPath) // no token: health must stay open for probes
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != "ok" {
		t.Errorf("healthz = %d %q", resp.StatusCode, body)
	}
}

func TestAuthRequired(t *testing.T) {
	ts := startServer(t, Config{Auth: StaticTokenAuth(token)})
	for _, tok := range []string{"", "wrong"} {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+MCPPath, strings.NewReader(`{}`))
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("token %q: status %d, want 401", tok, resp.StatusCode)
		}
	}
	if _, err := connectHTTP(t, ts.URL, "wrong"); err == nil {
		t.Error("MCP client connected with a wrong token")
	}
}

func TestFullSessionOverHTTP(t *testing.T) {
	for _, stateless := range []bool{false, true} {
		ts := startServer(t, Config{Auth: StaticTokenAuth(token), Stateless: stateless})
		cs, err := connectHTTP(t, ts.URL, token)
		if err != nil {
			t.Fatalf("stateless=%v: connect: %v", stateless, err)
		}
		ctx := context.Background()

		res, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:      "hash",
			Arguments: map[string]any{"text": "hello", "algorithm": "md5"},
		})
		if err != nil || res.IsError {
			t.Fatalf("stateless=%v: call: %v %+v", stateless, err, res)
		}
		if txt := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(txt, "5d41402abc4b2a76b9719d911017c592") {
			t.Errorf("stateless=%v: unexpected result %s", stateless, txt)
		}

		if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "myutils://timezone/Asia/Dhaka"}); err != nil {
			t.Errorf("stateless=%v: read resource: %v", stateless, err)
		}
		if _, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "debug_jwt", Arguments: map[string]string{"token": "a.b.c"}}); err != nil {
			t.Errorf("stateless=%v: get prompt: %v", stateless, err)
		}
	}
}

func TestNoAuthWhenTokenUnset(t *testing.T) {
	ts := startServer(t, Config{})
	if _, err := connectHTTP(t, ts.URL, ""); err != nil {
		t.Fatalf("connect without auth: %v", err)
	}
}

func TestHTTPMetrics(t *testing.T) {
	m := telemetry.NewMetrics("test")
	ts := httptest.NewServer(Handler(server.New("test", server.Options{Metrics: m}), Config{Auth: StaticTokenAuth(token), Metrics: m}))
	t.Cleanup(ts.Close)

	resp, err := http.Post(ts.URL+MCPPath, "application/json", strings.NewReader(`{}`)) // no token
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	cs, err := connectHTTP(t, ts.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "uuid_generate"}); err != nil {
		t.Fatal(err)
	}

	out, err := testutil.GatherAndCount(m.Registry, "mcp_http_requests_total")
	if err != nil || out == 0 {
		t.Fatalf("no HTTP request metrics: %v", err)
	}
	rr := httptest.NewRecorder()
	m.Handler().ServeHTTP(rr, httptest.NewRequest("GET", "/metrics", nil))
	body := rr.Body.String()
	for _, want := range []string{
		`mcp_http_requests_total{code="401",method="post"} 1`,
		`mcp_server_requests_total{method="tools/call",outcome="ok",target="uuid_generate"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %s", want)
		}
	}
	// /metrics must NOT be served on the MCP port.
	resp, err = http.Get(ts.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("/metrics on MCP port: status %d, want 404", resp.StatusCode)
	}
}

func TestCrossSiteBrowserRequestRejected(t *testing.T) {
	ts := startServer(t, Config{Auth: StaticTokenAuth(token)})
	req, _ := http.NewRequest(http.MethodPost, ts.URL+MCPPath, strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Sec-Fetch-Site", "cross-site") // what a browser sends from another origin
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site POST: status %d, want 403", resp.StatusCode)
	}
}
