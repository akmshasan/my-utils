// Command my-utils runs the my-utils MCP server over stdio or Streamable HTTP.
//
//	my-utils                                        # stdio (default; for Claude Code / desktop clients)
//	my-utils -transport http -addr :8080            # HTTP on /mcp
//	MCP_AUTH_TOKEN=secret my-utils -transport http  # static bearer token
//	MCP_OAUTH_ISSUER=https://idp.example.com/realms/x \
//	  MCP_RESOURCE_URL=https://mcp.example.com/mcp my-utils -transport http   # OAuth 2.1
//	my-utils -transport http -metrics-addr :9090    # Prometheus /metrics on :9090
//	OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318 my-utils -transport http   # traces
//
// IMPORTANT (stdio transport): stdout is the JSON-RPC channel. Never write
// anything else to stdout. All logs go to stderr.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/akmshasan/my-utils/internal/httpserver"
	"github.com/akmshasan/my-utils/internal/oauth"
	"github.com/akmshasan/my-utils/internal/server"
	"github.com/akmshasan/my-utils/internal/telemetry"
	"github.com/akmshasan/my-utils/internal/tools"
)

// Set at build time: go build -ldflags "-X main.version=1.2.3"
var version = "dev"

func main() {
	// os.Exit skips deferred calls, so all real work happens in run() and its
	// defers (trace flushing!) complete before we exit. run() takes its
	// inputs as parameters instead of reading globals so tests can drive it.
	os.Exit(run(context.Background(), os.Args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr))
}

type config struct {
	showVersion bool
	logLevel    string
	transport   string
	addr        string
	stateless   bool
	metricsAddr string

	authToken string        // static bearer token (env only)
	oauth     *oauth.Config // OAuth 2.1 resource server (env only)
}

// parseConfig reads flags, with environment variables as defaults.
// Secrets (tokens) come from the environment only: flags are visible in `ps`.
func parseConfig(args []string, getenv func(string) string, stderr io.Writer) (config, error) {
	envOr := func(key, def string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return def
	}

	var c config
	fs := flag.NewFlagSet("my-utils", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&c.showVersion, "version", false, "print version and exit")
	fs.StringVar(&c.logLevel, "log-level", envOr("MCP_LOG_LEVEL", "info"), "log level: debug|info|warn|error (env MCP_LOG_LEVEL)")
	fs.StringVar(&c.transport, "transport", envOr("MCP_TRANSPORT", "stdio"), "stdio or http (env MCP_TRANSPORT)")
	fs.StringVar(&c.addr, "addr", envOr("MCP_ADDR", "127.0.0.1:8080"), "HTTP listen address (env MCP_ADDR)")
	fs.BoolVar(&c.stateless, "stateless", false, "HTTP: no sessions; each request is independent")
	fs.StringVar(&c.metricsAddr, "metrics-addr", getenv("MCP_METRICS_ADDR"), "Prometheus /metrics listen address, e.g. :9090; empty = disabled (env MCP_METRICS_ADDR)")
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	if fs.NArg() > 0 {
		return c, fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	if c.transport != "stdio" && c.transport != "http" {
		return c, fmt.Errorf("unknown transport %q: use stdio or http", c.transport)
	}

	c.authToken = getenv("MCP_AUTH_TOKEN")
	if issuer := getenv("MCP_OAUTH_ISSUER"); issuer != "" {
		if c.authToken != "" {
			return c, errors.New("set either MCP_AUTH_TOKEN or MCP_OAUTH_ISSUER, not both")
		}
		toolScopes, err := oauth.ParseToolScopes(getenv("MCP_OAUTH_TOOL_SCOPES"))
		if err != nil {
			return c, fmt.Errorf("MCP_OAUTH_TOOL_SCOPES: %w", err)
		}
		c.oauth = &oauth.Config{
			Issuer:         issuer,
			ResourceURL:    getenv("MCP_RESOURCE_URL"),
			Audience:       getenv("MCP_OAUTH_AUDIENCE"),
			JWKSURL:        getenv("MCP_OAUTH_JWKS_URL"),
			RequiredScopes: oauth.ParseScopes(getenv("MCP_OAUTH_REQUIRED_SCOPES")),
			ToolScopes:     toolScopes,
		}
		if err := c.oauth.Validate(); err != nil {
			return c, fmt.Errorf("OAuth config: %w", err)
		}
	}
	return c, nil
}

func run(ctx context.Context, args []string, getenv func(string) string, stdin io.ReadCloser, stdout io.Writer, stderr io.Writer) int {
	cfg, err := parseConfig(args, getenv, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	if cfg.showVersion {
		fmt.Fprintln(stdout, version)
		return 0
	}

	logger := newLogger(cfg.logLevel, stderr)
	slog.SetDefault(logger)

	// Cancel the context on Ctrl-C / SIGTERM (Kubernetes sends SIGTERM) for a clean shutdown.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	// ---- tracing (configured by OTEL_* env vars) ----
	shutdownTracing, exporter, err := telemetry.SetupTracing(ctx, version)
	if err != nil {
		logger.Error("tracing setup failed", "err", err)
		return 1
	}
	logger.Info("tracing", "exporter", exporter)
	defer func() {
		// Flush buffered spans before exit, with a deadline so a dead
		// collector cannot block shutdown.
		flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownTracing(flushCtx); err != nil {
			logger.Warn("flushing traces", "err", err)
		}
	}()

	// ---- metrics ----
	var metrics *telemetry.Metrics
	metricsErr := make(chan error, 1)
	if cfg.metricsAddr != "" {
		metrics = telemetry.NewMetrics(version)
		go func() {
			if err := telemetry.ServeMetrics(ctx, cfg.metricsAddr, metrics, logger); err != nil {
				metricsErr <- err
				stop() // fail the whole process: a pod without metrics should not look healthy
			}
		}()
	}

	var toolScopes oauth.ToolScopes
	if cfg.oauth != nil {
		toolScopes = cfg.oauth.ToolScopes
	}
	srv := server.New(version, server.Options{Logger: logger, Metrics: metrics, ToolScopes: toolScopes})
	if err := toolScopes.Validate(tools.Names()); err != nil {
		logger.Error("invalid configuration", "err", err)
		return 2
	}

	switch cfg.transport {
	case "stdio":
		logger.Info("starting MCP server", "name", server.Name, "version", version, "transport", "stdio")
		err = srv.Run(ctx, &mcp.IOTransport{Reader: stdin, Writer: nopWriteCloser{stdout}})
	case "http":
		var a *httpserver.Auth
		a, err = buildAuth(ctx, cfg, logger)
		if err != nil {
			logger.Error("auth setup failed", "err", err)
			return 1
		}
		err = httpserver.Run(ctx, srv, httpserver.Config{
			Addr:      cfg.addr,
			Auth:      a,
			Stateless: cfg.stateless,
			Logger:    logger,
			Metrics:   metrics,
		})
	}

	// The metrics server stops the context when it fails; that must not be
	// mistaken for a clean, signal-driven shutdown.
	select {
	case merr := <-metricsErr:
		logger.Error("metrics server failed", "err", merr)
		return 1
	default:
	}
	if err != nil && ctx.Err() == nil {
		logger.Error("server stopped with error", "err", err)
		return 1
	}
	return 0
}

func buildAuth(ctx context.Context, cfg config, logger *slog.Logger) (*httpserver.Auth, error) {
	switch {
	case cfg.oauth != nil:
		logger.Info("auth: OAuth 2.1 resource server", "issuer", cfg.oauth.Issuer,
			"resource", cfg.oauth.ResourceURL, "required_scopes", cfg.oauth.RequiredScopes)
		return httpserver.OAuthAuth(ctx, *cfg.oauth)
	case cfg.authToken != "":
		return httpserver.StaticTokenAuth(cfg.authToken), nil
	default:
		logger.Warn("no MCP_AUTH_TOKEN or MCP_OAUTH_ISSUER: HTTP endpoint is UNAUTHENTICATED")
		return nil, nil
	}
}

func newLogger(level string, w io.Writer) *slog.Logger {
	var l slog.Level
	if err := l.UnmarshalText([]byte(level)); err != nil {
		l = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: l}))
}

// nopWriteCloser keeps stdout open when the MCP connection closes.
type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
