package telemetry

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// Outcome label values.
const (
	outcomeOK        = "ok"
	outcomeToolError = "tool_error" // tool ran but returned isError=true (bad input, etc.)
	outcomeError     = "error"      // protocol error: unknown tool, resource not found, ...
)

// knownMethods bounds the "method" label. Anything else becomes "other".
// Covers both handshakes: "initialize" (protocol <= 2025-11-25) and
// "server/discover" (newer, stateless-first protocol).
var knownMethods = map[string]bool{
	"initialize": true, "server/discover": true, "ping": true,
	"subscriptions/listen": true,
	"tools/list":           true, "tools/call": true,
	"resources/list": true, "resources/templates/list": true, "resources/read": true,
	"resources/subscribe": true, "resources/unsubscribe": true,
	"prompts/list": true, "prompts/get": true,
	"completion/complete": true, "logging/setLevel": true,
	"notifications/initialized": true, "notifications/cancelled": true,
	"notifications/roots/list_changed": true, "notifications/progress": true,
}

type MiddlewareConfig struct {
	Metrics *Metrics // nil = no metrics
	// ResourceName maps a resource URI to a stable, low-cardinality name,
	// e.g. myutils://timezone/Asia/Dhaka -> "timezone-info".
	ResourceName func(uri string) string
	Logger       *slog.Logger
	// TracerProvider defaults to the global one (set by SetupTracing).
	TracerProvider trace.TracerProvider
}

// Middleware returns MCP server middleware that, for every incoming message:
//   - starts a SERVER span named "<method> <target>" (OTel MCP semantic conventions),
//     continuing the caller's trace from params._meta or HTTP headers
//   - records request count / duration / in-flight metrics
//   - logs failures with the trace id, so logs and traces can be joined
//
// It sits in front of the SDK's own dispatch, so it sees every method:
// tools, resources, prompts, list calls and notifications.
func Middleware(cfg MiddlewareConfig) mcp.Middleware {
	tp := cfg.TracerProvider
	if tp == nil {
		tp = otel.GetTracerProvider()
	}
	tracer := tp.Tracer(instrumentationName)
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	resourceName := cfg.ResourceName
	if resourceName == nil {
		resourceName = func(string) string { return "resource" }
	}

	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			target, attrs := describe(method, req, resourceName)
			isNotification := strings.HasPrefix(method, "notifications/")

			// ---- tracing ----
			var span trace.Span
			if !isNotification { // notifications are fire-and-forget noise in traces
				ctx = extractParent(ctx, req)
				name := method
				if target != "" {
					name += " " + target
				}
				ctx, span = tracer.Start(ctx, name,
					trace.WithSpanKind(trace.SpanKindServer),
					trace.WithAttributes(attrs...),
				)
				defer span.End()
			}

			// ---- metrics ----
			start := time.Now()
			if cfg.Metrics != nil {
				cfg.Metrics.inFlight.Inc()
				defer cfg.Metrics.inFlight.Dec()
			}

			res, err := next(ctx, method, req)

			outcome := outcomeOK
			var errMsg string
			switch {
			case err != nil:
				outcome, errMsg = outcomeError, err.Error()
			default:
				if ctr, ok := res.(*mcp.CallToolResult); ok && ctr.IsError {
					outcome, errMsg = outcomeToolError, toolErrorText(ctr)
				}
			}

			// Only trust the target name if the server accepted the request:
			// a protocol error may mean the client invented the name.
			labelTarget := target
			if err != nil && labelTarget != "" {
				labelTarget = "unknown"
			}
			labelMethod := method
			if !knownMethods[method] {
				labelMethod = "other"
			}

			if cfg.Metrics != nil {
				cfg.Metrics.requests.WithLabelValues(labelMethod, labelTarget, outcome).Inc()
				cfg.Metrics.requestDuration.WithLabelValues(labelMethod, labelTarget).Observe(time.Since(start).Seconds())
			}

			if span != nil && outcome != outcomeOK {
				// error.type: semconv attribute, low cardinality.
				span.SetAttributes(attribute.String("error.type", outcome))
				span.SetStatus(codes.Error, errMsg)
				if err != nil {
					span.RecordError(err)
				}
			}
			if outcome != outcomeOK {
				attrs := []any{"method", method, "target", target, "outcome", outcome, "err", errMsg}
				if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
					attrs = append(attrs, "trace_id", sc.TraceID().String(), "span_id", sc.SpanID().String())
				}
				logger.WarnContext(ctx, "mcp request failed", attrs...)
			}
			return res, err
		}
	}
}

// describe returns the span target (tool / prompt / resource name) and the
// span attributes for a request. Attribute names follow the OpenTelemetry
// semantic conventions for MCP.
func describe(method string, req mcp.Request, resourceName func(string) string) (string, []attribute.KeyValue) {
	attrs := []attribute.KeyValue{attribute.String("mcp.method.name", method)}
	if s := req.GetSession(); s != nil && s.ID() != "" {
		attrs = append(attrs, attribute.String("mcp.session.id", s.ID()))
	}
	if id := req.GetID(); id.IsValid() {
		attrs = append(attrs, attribute.String("jsonrpc.request.id", fmt.Sprint(id.Raw())))
	}
	// Who called: set by the bearer-auth middleware (OAuth subject or
	// "static-token"). On spans only; never a metric label (unbounded).
	if extra := req.GetExtra(); extra != nil && extra.TokenInfo != nil {
		if extra.TokenInfo.UserID != "" {
			attrs = append(attrs, attribute.String("user.id", extra.TokenInfo.UserID))
		}
		if c, ok := extra.TokenInfo.Extra["client_id"].(string); ok && c != "" {
			attrs = append(attrs, attribute.String("oauth.client_id", c))
		}
	}

	var target string
	switch p := req.GetParams().(type) {
	case *mcp.CallToolParamsRaw:
		target = p.Name
		attrs = append(attrs, attribute.String("gen_ai.tool.name", p.Name), attribute.String("gen_ai.operation.name", "execute_tool"))
	case *mcp.GetPromptParams:
		target = p.Name
		attrs = append(attrs, attribute.String("gen_ai.prompt.name", p.Name))
	case *mcp.ReadResourceParams:
		// Full URI on the span (high cardinality is fine in traces) but
		// only the stable resource name in the span name and metrics.
		target = resourceName(p.URI)
		attrs = append(attrs, attribute.String("mcp.resource.uri", p.URI))
	}
	return target, attrs
}

// extractParent continues the caller's trace. MCP's convention is a W3C
// traceparent in params._meta (works over any transport, including stdio);
// over HTTP we also accept the standard traceparent header.
func extractParent(ctx context.Context, req mcp.Request) context.Context {
	prop := otel.GetTextMapPropagator()
	if params := req.GetParams(); params != nil {
		if meta := params.GetMeta(); len(meta) > 0 {
			carrier := propagation.MapCarrier{}
			for k, v := range meta {
				if s, ok := v.(string); ok {
					carrier[k] = s
				}
			}
			if c := prop.Extract(ctx, carrier); trace.SpanContextFromContext(c).IsValid() {
				return c
			}
		}
	}
	if extra := req.GetExtra(); extra != nil && extra.Header != nil {
		return prop.Extract(ctx, propagation.HeaderCarrier(extra.Header))
	}
	return ctx
}

func toolErrorText(r *mcp.CallToolResult) string {
	for _, c := range r.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			return t.Text
		}
	}
	return "tool returned isError=true"
}
