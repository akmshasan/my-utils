// Command server runs the my-utils MCP server over stdio or Streamable HTTP.
//
//	my-utils                                   # stdio (default; for Claude Code / desktop clients)
//	my-utils -transport http -addr :8080       # HTTP on /mcp
//	MCP_AUTH_TOKEN=secret my-utils -transport http
//	my-utils -transport http -metrics-addr :9090   # Prometheus /metrics on :9090
//	OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318 my-utils -transport http   # traces
//
// IMPORTANT (stdio transport): stdout is the JSON-RPC channel. Never write
// anything else to stdout. All logs go to stderr.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/akmshasan/my-utils/internal/httpserver"
	"github.com/akmshasan/my-utils/internal/server"
	"github.com/akmshasan/my-utils/internal/telemetry"
)

// Set at build time: go build -ldflags "-X main.version=1.2.3"
var version = "dev"

func main() {
	// os.Exit skips deferred calls, so all real work happens in run() and its
	// defers (trace flushing!) complete before we exit.
	os.Exit(run())
}

func run() (exitCode int) {
	var (
		showVersion = flag.Bool("version", false, "print version and exit")
		logLevel    = flag.String("log-level", "info", "log level: debug|info|warn|error")
		transport   = flag.String("transport", envOr("MCP_TRANSPORT", "stdio"), "stdio or http (env MCP_TRANSPORT)")
		addr        = flag.String("addr", envOr("MCP_ADDR", "127.0.0.1:8080"), "HTTP listen address (env MCP_ADDR)")
		stateless   = flag.Bool("stateless", false, "HTTP: no sessions; each request is independent")
		metricsAddr = flag.String("metrics-addr", os.Getenv("MCP_METRICS_ADDR"), "Prometheus /metrics listen address, e.g. :9090; empty = disabled (env MCP_METRICS_ADDR)")
	)
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return 0
	}

	logger := newLogger(*logLevel)
	slog.SetDefault(logger)

	// Cancel the context on Ctrl-C / SIGTERM (Kubernetes sends SIGTERM) for a clean shutdown.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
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
	if *metricsAddr != "" {
		metrics = telemetry.NewMetrics(version)
		go func() {
			if err := telemetry.ServeMetrics(ctx, *metricsAddr, metrics, logger); err != nil {
				logger.Error("metrics server failed", "err", err)
				stop() // fail the whole process: a pod without metrics should not look healthy
			}
		}()
	}

	srv := server.New(version, server.Options{Logger: logger, Metrics: metrics})

	switch *transport {
	case "stdio":
		logger.Info("starting MCP server", "name", server.Name, "version", version, "transport", "stdio")
		err = srv.Run(ctx, &mcp.StdioTransport{})
	case "http":
		// The token comes from the environment, never a flag: flags are
		// visible to every user via `ps`.
		token := os.Getenv("MCP_AUTH_TOKEN")
		if token == "" {
			logger.Warn("MCP_AUTH_TOKEN not set: HTTP endpoint is UNAUTHENTICATED")
		}
		err = httpserver.Run(ctx, srv, httpserver.Config{
			Addr:      *addr,
			AuthToken: token,
			Stateless: *stateless,
			Logger:    logger,
			Metrics:   metrics,
		})
	default:
		err = fmt.Errorf("unknown transport %q: use stdio or http", *transport)
	}

	if err != nil && ctx.Err() == nil {
		logger.Error("server stopped with error", "err", err)
		return 1
	}
	return 0
}

func newLogger(level string) *slog.Logger {
	var l slog.Level
	if err := l.UnmarshalText([]byte(level)); err != nil {
		l = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: l}))
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
