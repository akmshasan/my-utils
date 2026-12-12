// Package telemetry wires OpenTelemetry tracing and Prometheus metrics.
//
// Tracing is configured ONLY through the standard OTel environment variables,
// so the same binary works with Jaeger, Tempo, Honeycomb, Datadog, etc.:
//
//	OTEL_TRACES_EXPORTER          otlp | console | none   (default: otlp if an endpoint is set, else none)
//	OTEL_EXPORTER_OTLP_ENDPOINT   e.g. http://otel-collector:4318  (OTLP over HTTP/protobuf)
//	OTEL_SERVICE_NAME             default "my-utils-mcp"
//	OTEL_RESOURCE_ATTRIBUTES      e.g. deployment.environment=prod,k8s.namespace.name=mcp
//	OTEL_TRACES_SAMPLER(_ARG)     e.g. parentbased_traceidratio / 0.1
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/exporters/stdout/stdouttrace"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

const (
	DefaultServiceName  = "my-utils-mcp"
	instrumentationName = "github.com/akmshasan/my-utils"
)

// SetupTracing installs a global TracerProvider and W3C propagators.
// It returns a shutdown func that flushes pending spans; always call it on exit.
// When tracing is disabled, the global no-op provider stays in place and
// instrumentation costs almost nothing.
func SetupTracing(ctx context.Context, version string) (shutdown func(context.Context) error, exporterName string, err error) {
	noop := func(context.Context) error { return nil }

	// Propagators are set even when tracing is off, so trace context from
	// callers is still passed along.
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{},
	))

	exporterName = strings.ToLower(strings.TrimSpace(os.Getenv("OTEL_TRACES_EXPORTER")))
	if exporterName == "" {
		if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" || os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != "" {
			exporterName = "otlp"
		} else {
			exporterName = "none"
		}
	}

	var exp sdktrace.SpanExporter
	switch exporterName {
	case "none":
		return noop, exporterName, nil
	case "otlp":
		// Reads OTEL_EXPORTER_OTLP_* env vars (endpoint, headers, TLS, timeout) itself.
		exp, err = otlptracehttp.New(ctx)
	case "console":
		// stderr, never stdout: stdout is the MCP channel in stdio mode.
		exp, err = stdouttrace.New(stdouttrace.WithWriter(os.Stderr), stdouttrace.WithPrettyPrint())
	default:
		return noop, exporterName, fmt.Errorf("unsupported OTEL_TRACES_EXPORTER %q: use otlp, console or none", exporterName)
	}
	if err != nil {
		return noop, exporterName, fmt.Errorf("creating %s trace exporter: %w", exporterName, err)
	}

	res, err := resource.New(ctx,
		// Defaults first; WithFromEnv afterwards so OTEL_SERVICE_NAME /
		// OTEL_RESOURCE_ATTRIBUTES override them.
		resource.WithAttributes(
			attribute.String("service.name", DefaultServiceName),
			attribute.String("service.version", version),
		),
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
		resource.WithHost(),
	)
	if err != nil && !errors.Is(err, resource.ErrPartialResource) {
		return noop, exporterName, fmt.Errorf("building resource: %w", err)
	}

	tp := sdktrace.NewTracerProvider(
		// Batches spans in memory and exports in the background, so requests never wait on the collector.
		sdktrace.WithBatcher(exp),
		sdktrace.WithResource(res),
		// Sampler: the SDK default honours OTEL_TRACES_SAMPLER (default parentbased_always_on).
	)
	otel.SetTracerProvider(tp)
	return tp.Shutdown, exporterName, nil
}
