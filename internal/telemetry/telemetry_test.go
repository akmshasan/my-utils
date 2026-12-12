package telemetry

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

func TestMain(m *testing.M) {
	// SetupTracing installs this in production.
	otel.SetTextMapPropagator(propagation.TraceContext{})
	os.Exit(m.Run())
}

type echoIn struct {
	Text string `json:"text"`
}

// setup returns a client connected to a tiny server instrumented with the
// middleware, plus the span recorder and metrics to assert on.
func setup(t *testing.T) (*mcp.ClientSession, *tracetest.SpanRecorder, *Metrics) {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	metrics := NewMetrics("test")

	s := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "test"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "echo"}, func(_ context.Context, _ *mcp.CallToolRequest, in echoIn) (*mcp.CallToolResult, any, error) {
		if in.Text == "fail" {
			return nil, nil, errors.New("bad input")
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: in.Text}}}, nil, nil
	})
	s.AddResourceTemplate(&mcp.ResourceTemplate{Name: "item", URITemplate: "test://item/{id}"},
		func(_ context.Context, r *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: r.Params.URI, Text: "x"}}}, nil
		})
	s.AddReceivingMiddleware(Middleware(MiddlewareConfig{
		Metrics:        metrics,
		TracerProvider: tp,
		ResourceName:   func(uri string) string { return "item" },
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	}))

	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs, rec, metrics
}

func findSpan(t *testing.T, rec *tracetest.SpanRecorder, name string) sdktrace.ReadOnlySpan {
	t.Helper()
	var names []string
	for _, s := range rec.Ended() {
		if s.Name() == name {
			return s
		}
		names = append(names, s.Name())
	}
	t.Fatalf("span %q not found; have %v", name, names)
	return nil
}

func attr(s sdktrace.ReadOnlySpan, key string) string {
	for _, kv := range s.Attributes() {
		if string(kv.Key) == key {
			return kv.Value.String()
		}
	}
	return ""
}

func TestToolCallSpanAndMetrics(t *testing.T) {
	cs, rec, m := setup(t)
	ctx := context.Background()

	if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "echo", Arguments: map[string]any{"text": "hi"}}); err != nil {
		t.Fatal(err)
	}
	s := findSpan(t, rec, "tools/call echo")
	if s.SpanKind() != trace.SpanKindServer {
		t.Errorf("kind = %v, want server", s.SpanKind())
	}
	if attr(s, "gen_ai.tool.name") != "echo" || attr(s, "mcp.method.name") != "tools/call" {
		t.Errorf("attributes = %v", s.Attributes())
	}
	if s.Status().Code == codes.Error {
		t.Error("successful call marked as error")
	}
	if got := testutil.ToFloat64(m.requests.WithLabelValues("tools/call", "echo", "ok")); got != 1 {
		t.Errorf("ok counter = %v", got)
	}
	if got := testutil.CollectAndCount(m.requestDuration); got == 0 {
		t.Error("no duration observations")
	}
}

func TestToolErrorIsRecorded(t *testing.T) {
	cs, rec, m := setup(t)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "echo", Arguments: map[string]any{"text": "fail"}})
	if err != nil || !res.IsError {
		t.Fatalf("want tool error, got err=%v res=%+v", err, res)
	}
	s := findSpan(t, rec, "tools/call echo")
	if s.Status().Code != codes.Error || attr(s, "error.type") != "tool_error" {
		t.Errorf("status = %+v, error.type = %q", s.Status(), attr(s, "error.type"))
	}
	if got := testutil.ToFloat64(m.requests.WithLabelValues("tools/call", "echo", "tool_error")); got != 1 {
		t.Errorf("tool_error counter = %v", got)
	}
}

func TestUnknownToolDoesNotLeakIntoLabels(t *testing.T) {
	cs, _, m := setup(t)
	for _, name := range []string{"made-up-1", "made-up-2", "made-up-3"} {
		_, _ = cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name})
	}
	if got := testutil.ToFloat64(m.requests.WithLabelValues("tools/call", "unknown", "error")); got != 3 {
		t.Errorf("unknown/error counter = %v, want 3", got)
	}
	rr := httptest.NewRecorder()
	m.Handler().ServeHTTP(rr, httptest.NewRequest("GET", "/metrics", nil))
	if strings.Contains(rr.Body.String(), "made-up") {
		t.Error("client-supplied tool names leaked into metric labels")
	}
}

func TestResourceUsesStableName(t *testing.T) {
	cs, rec, m := setup(t)
	for _, id := range []string{"1", "2", "3"} {
		if _, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: "test://item/" + id}); err != nil {
			t.Fatal(err)
		}
	}
	if got := testutil.ToFloat64(m.requests.WithLabelValues("resources/read", "item", "ok")); got != 3 {
		t.Errorf("resource counter = %v, want 3", got)
	}
	// Full URI is fine on the span (traces handle high cardinality).
	if s := findSpan(t, rec, "resources/read item"); attr(s, "mcp.resource.uri") == "" {
		t.Error("span missing mcp.resource.uri")
	}
}

func TestParentFromMeta(t *testing.T) {
	cs, rec, _ := setup(t)
	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	_, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Meta:      mcp.Meta{"traceparent": "00-" + traceID + "-00f067aa0ba902b7-01"},
		Name:      "echo",
		Arguments: map[string]any{"text": "hi"},
	})
	if err != nil {
		t.Fatal(err)
	}
	s := findSpan(t, rec, "tools/call echo")
	if got := s.SpanContext().TraceID().String(); got != traceID {
		t.Errorf("trace id = %s, want %s (parent from _meta)", got, traceID)
	}
	if got := s.Parent().SpanID().String(); got != "00f067aa0ba902b7" {
		t.Errorf("parent span = %s", got)
	}
}

func TestHandshakeTracedNotificationsNot(t *testing.T) {
	_, rec, m := setup(t)
	// The handshake method depends on the negotiated protocol version.
	var handshake string
	for _, s := range rec.Ended() {
		if n := s.Name(); n == "initialize" || n == "server/discover" {
			handshake = n
		}
		if strings.HasPrefix(s.Name(), "notifications/") {
			t.Errorf("notification traced: %s", s.Name())
		}
	}
	if handshake == "" {
		t.Fatal("handshake request was not traced")
	}
	if got := testutil.ToFloat64(m.requests.WithLabelValues(handshake, "", "ok")); got != 1 {
		t.Errorf("%s counter = %v, want 1 (method label must not collapse to 'other')", handshake, got)
	}
}

func TestMetricsEndpoint(t *testing.T) {
	m := NewMetrics("1.2.3")
	rr := httptest.NewRecorder()
	m.Handler().ServeHTTP(rr, httptest.NewRequest("GET", "/metrics", nil))
	body := rr.Body.String()
	for _, want := range []string{`mcp_server_build_info{goversion=`, `version="1.2.3"`, "go_goroutines", "process_"} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics missing %q", want)
		}
	}
}

func TestSetupTracingDisabledByDefault(t *testing.T) {
	t.Setenv("OTEL_TRACES_EXPORTER", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	shutdown, exp, err := SetupTracing(context.Background(), "test")
	if err != nil || exp != "none" {
		t.Fatalf("exporter = %q, err = %v", exp, err)
	}
	_ = shutdown(context.Background())

	t.Setenv("OTEL_TRACES_EXPORTER", "zipkin-v0")
	if _, _, err := SetupTracing(context.Background(), "test"); err == nil {
		t.Error("expected error for unsupported exporter")
	}
}

func TestSetupTracingExporters(t *testing.T) {
	t.Run("console", func(t *testing.T) {
		t.Setenv("OTEL_TRACES_EXPORTER", "console")
		shutdown, exp, err := SetupTracing(context.Background(), "test")
		if err != nil || exp != "console" {
			t.Fatalf("exp=%q err=%v", exp, err)
		}
		if err := shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	t.Run("otlp inferred from endpoint", func(t *testing.T) {
		t.Setenv("OTEL_TRACES_EXPORTER", "")
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1") // nothing listens; export is async
		t.Setenv("OTEL_SERVICE_NAME", "custom-name")
		shutdown, exp, err := SetupTracing(context.Background(), "test")
		if err != nil || exp != "otlp" {
			t.Fatalf("exp=%q err=%v", exp, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = shutdown(ctx) // may report the unreachable collector; must not hang
	})
	// Leave a no-op provider behind for other tests.
	otel.SetTracerProvider(noop.NewTracerProvider())
}

func TestServeMetrics(t *testing.T) {
	m := NewMetrics("test")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ServeMetrics(ctx, addr, m, slog.New(slog.NewTextHandler(io.Discard, nil))) }()

	var resp *http.Response
	for i := 0; i < 100; i++ {
		if resp, err = http.Get("http://" + addr + "/metrics"); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "mcp_server_build_info") {
		t.Error("metrics body missing build info")
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("ServeMetrics returned %v after shutdown", err)
	}
	if err := ServeMetrics(context.Background(), "256.0.0.1:0", m, slog.Default()); err == nil {
		t.Error("expected listen error for an invalid address")
	}
}
