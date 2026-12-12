package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics holds every Prometheus collector the server exports.
//
// Cardinality rule: every label has a small, bounded set of values. Never
// use raw user input (tool names the client made up, resource URIs, session
// ids) as a label value. One bad label can create millions of series.
type Metrics struct {
	Registry *prometheus.Registry

	requests        *prometheus.CounterVec   // MCP JSON-RPC messages
	requestDuration *prometheus.HistogramVec // MCP handling time
	inFlight        prometheus.Gauge         // MCP requests being handled now

	httpRequests *prometheus.CounterVec
	httpDuration *prometheus.HistogramVec
	httpInFlight prometheus.Gauge
}

// NewMetrics creates collectors on a fresh registry (not the global default,
// so tests are isolated and nothing registers by accident).
func NewMetrics(version string) *Metrics {
	reg := prometheus.NewRegistry()
	m := &Metrics{
		Registry: reg,
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "mcp_server_requests_total",
			Help: "MCP messages handled, by method, target (tool/prompt/resource name) and outcome (ok, tool_error, error).",
		}, []string{"method", "target", "outcome"}),
		requestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "mcp_server_request_duration_seconds",
			Help:    "Time spent handling an MCP request.",
			Buckets: []float64{.0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5},
		}, []string{"method", "target"}),
		inFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "mcp_server_requests_in_flight",
			Help: "MCP requests currently being handled.",
		}),
		httpRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "mcp_http_requests_total",
			Help: "HTTP requests to the MCP endpoint, by HTTP method and status code.",
		}, []string{"method", "code"}),
		httpDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "mcp_http_request_duration_seconds",
			Help:    "HTTP request duration on the MCP endpoint. SSE streams are long by design.",
			Buckets: prometheus.DefBuckets,
		}, []string{"method", "code"}),
		httpInFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "mcp_http_requests_in_flight",
			Help: "HTTP requests (including open SSE streams) currently in flight.",
		}),
	}

	buildInfo := prometheus.NewGauge(prometheus.GaugeOpts{
		Name:        "mcp_server_build_info",
		Help:        "Build information; value is always 1.",
		ConstLabels: prometheus.Labels{"version": version, "goversion": runtime.Version()},
	})
	buildInfo.Set(1)

	reg.MustRegister(
		m.requests, m.requestDuration, m.inFlight,
		m.httpRequests, m.httpDuration, m.httpInFlight,
		buildInfo,
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	return m
}

// InstrumentHTTP wraps an HTTP handler with request count, duration and in-flight metrics.
func (m *Metrics) InstrumentHTTP(next http.Handler) http.Handler {
	if m == nil {
		return next
	}
	return promhttp.InstrumentHandlerInFlight(m.httpInFlight,
		promhttp.InstrumentHandlerDuration(m.httpDuration,
			promhttp.InstrumentHandlerCounter(m.httpRequests, next)))
}

// Handler serves the registry in Prometheus/OpenMetrics text format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{
		Registry:          m.Registry, // exports promhttp_* self-metrics too
		EnableOpenMetrics: true,
	})
}

// ServeMetrics runs a dedicated /metrics listener until ctx is cancelled.
//
// Why a separate port: /metrics must not be reachable through the public
// ingress, and it must not need the MCP bearer token (Prometheus scrapes it).
// Keeping it on its own port makes both easy: the Service exposes it
// internally, the Ingress routes only to the MCP port.
func ServeMetrics(ctx context.Context, addr string, m *Metrics, logger *slog.Logger) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", m.Handler())
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	logger.Info("metrics listening", "addr", ln.Addr().String(), "path", "/metrics")
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
