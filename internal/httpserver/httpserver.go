// Package httpserver serves the MCP server over Streamable HTTP.
//
// Streamable HTTP (MCP spec 2025-03-26+) uses one endpoint, here /mcp:
//   - POST /mcp   client → server JSON-RPC messages; the reply is JSON or an SSE stream
//   - GET  /mcp   optional SSE stream for server → client notifications
//   - DELETE /mcp ends the session
//
// The session id travels in the Mcp-Session-Id header; the SDK manages it.
//
// Routes:
//
//	/mcp      MCP endpoint (bearer auth when a token is configured)
//	/healthz  liveness probe, never authenticated
package httpserver

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/akmshasan/my-utils/internal/telemetry"
)

const (
	MCPPath    = "/mcp"
	HealthPath = "/healthz"

	// Tools accept up to 1 MiB of text; leave room for JSON escaping.
	maxBodyBytes = 4 << 20
)

type Config struct {
	Addr string
	// AuthToken enables static bearer-token auth when non-empty. Good enough
	// for internal services; use OAuth (see the SDK's auth package) for
	// anything user-facing.
	AuthToken string
	// Stateless disables MCP sessions: each request gets a fresh session.
	// Easier to scale horizontally (no sticky sessions), but no
	// server→client requests or notifications between calls.
	Stateless bool
	Logger    *slog.Logger
	// Metrics, when set, records HTTP-level metrics for /mcp. The /metrics
	// endpoint itself is served on a separate port (telemetry.ServeMetrics).
	Metrics *telemetry.Metrics
}

// Handler builds the HTTP routes. Exposed separately from Run for tests.
func Handler(server *mcp.Server, cfg Config) http.Handler {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	mcpHandler := mcp.NewStreamableHTTPHandler(
		// Called per new session. We return the same *mcp.Server every time;
		// one server can serve many sessions. Return different servers here to
		// customise per user/tenant (e.g. based on r.Header).
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{
			Stateless:           cfg.Stateless,
			Logger:              logger,
			MaxRequestBodyBytes: maxBodyBytes,
			SessionTimeout:      30 * time.Minute, // reap idle sessions
			// DNS-rebinding protection for localhost is ON by default.
		},
	)

	var protected http.Handler = mcpHandler
	if cfg.AuthToken != "" {
		protected = auth.RequireBearerToken(staticTokenVerifier(cfg.AuthToken), &auth.RequireBearerTokenOptions{
			AllowMissingExpiration: true, // a static token has no expiry
		})(mcpHandler)
	}
	// Outermost: reject browser cross-site requests (Sec-Fetch-Site / Origin
	// checks, Go 1.25+ stdlib) before auth even runs. Non-browser MCP
	// clients send no such headers and are unaffected.
	protected = http.NewCrossOriginProtection().Handler(protected)

	mux := http.NewServeMux()
	// Metrics wrap auth too, so rejected (401) requests are counted.
	mux.Handle(MCPPath, cfg.Metrics.InstrumentHTTP(protected))
	mux.HandleFunc("GET "+HealthPath, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintln(w, "ok")
	})
	return logRequests(logger, mux)
}

// Run serves until ctx is cancelled, then shuts down gracefully.
func Run(ctx context.Context, server *mcp.Server, cfg Config) error {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}

	srv := &http.Server{
		Handler:           Handler(server, cfg),
		ReadHeaderTimeout: 10 * time.Second, // slowloris protection
		IdleTimeout:       2 * time.Minute,
		// No WriteTimeout: SSE streams are long-lived by design.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	logger.Info("listening", "addr", ln.Addr().String(), "endpoint", MCPPath, "auth", cfg.AuthToken != "", "stateless", cfg.Stateless)

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-errCh; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func staticTokenVerifier(expected string) auth.TokenVerifier {
	// Compare hashes so the comparison is constant-time regardless of length.
	want := sha256.Sum256([]byte(expected))
	return func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		got := sha256.Sum256([]byte(token))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			return nil, auth.ErrInvalidToken // -> 401
		}
		return &auth.TokenInfo{UserID: "static-token"}, nil
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach Flush on the real writer (needed for SSE).
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func logRequests(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if r.URL.Path == HealthPath {
			return // keep probe noise out of logs
		}
		logger.Debug("http request",
			"method", r.Method, "path", r.URL.Path, "status", rec.status,
			"duration", time.Since(start), "session", r.Header.Get("Mcp-Session-Id"))
	})
}
