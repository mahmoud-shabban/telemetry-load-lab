package main

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"strconv"
	"time"

	prom "github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"
)

type telemetry struct {
	logger         otellog.Logger
	metricsHandler http.Handler
	json           *slog.Logger
	calls          metric.Int64Counter
	duration       metric.Float64Histogram
	inflight       metric.Int64UpDownCounter
	skipped        metric.Int64Counter
}

func configureTelemetry(ctx context.Context, service string) (*telemetry, func(context.Context) error, error) {
	ratio, err := strconv.ParseFloat(env("TRACE_SAMPLE_RATIO", "1"), 64)
	if err != nil || !(ratio >= 0 && ratio <= 1) {
		return nil, nil, errors.New("TRACE_SAMPLE_RATIO must be between 0 and 1")
	}
	host, err := os.Hostname()
	if err != nil {
		return nil, nil, err
	}
	res := resource.NewWithAttributes(semconv.SchemaURL, semconv.ServiceInstanceID(host),
		semconv.ServiceName(service), attribute.String("service.namespace", "telemetry-lab"))
	traceExporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, nil, err
	}
	metricExporter, err := otlpmetrichttp.New(ctx)
	if err != nil {
		return nil, nil, err
	}
	logExporter, err := otlploghttp.New(ctx)
	if err != nil {
		return nil, nil, err
	}

	registry := prom.NewRegistry()
	directExporter, err := otelprom.New(
		otelprom.WithRegisterer(prom.WrapRegistererWith(prom.Labels{"telemetry_path": "direct"}, registry)),
		otelprom.WithResourceAsConstantLabels(attribute.NewAllowKeysFilter(
			semconv.ServiceNameKey, semconv.ServiceNamespaceKey, semconv.ServiceInstanceIDKey,
		)),
	)
	if err != nil {
		return nil, nil, err
	}

	traces := sdktrace.NewTracerProvider(sdktrace.WithResource(res),
		sdktrace.WithBatcher(traceExporter),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(ratio))))
	metrics := sdkmetric.NewMeterProvider(sdkmetric.WithResource(res),
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExporter, sdkmetric.WithInterval(5*time.Second))),
		sdkmetric.WithReader(directExporter))
	logs := sdklog.NewLoggerProvider(sdklog.WithResource(res),
		sdklog.WithProcessor(sdklog.NewBatchProcessor(logExporter)))
	otel.SetTracerProvider(traces)
	otel.SetMeterProvider(metrics)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{}))
	meter := metrics.Meter("telemetry-load-lab")
	calls, err := meter.Int64Counter("lab.requests", metric.WithDescription("Completed synthetic requests"))
	if err != nil {
		return nil, nil, err
	}
	duration, err := meter.Float64Histogram("lab.request.duration", metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.005, .01, .025, .05, .1, .25, .5, 1, 2, 4))
	if err != nil {
		return nil, nil, err
	}
	inflight, err := meter.Int64UpDownCounter("lab.inflight", metric.WithDescription("Requests currently in flight"))
	if err != nil {
		return nil, nil, err
	}
	skipped, err := meter.Int64Counter("lab.load.skipped", metric.WithDescription("Scheduled requests skipped because concurrency was full"))
	if err != nil {
		return nil, nil, err
	}
	t := &telemetry{logger: logs.Logger("telemetry-load-lab"), calls: calls, duration: duration, inflight: inflight, skipped: skipped,
		metricsHandler: promhttp.HandlerFor(registry, promhttp.HandlerOpts{}),
		json:           slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("service", service)}
	return t, func(ctx context.Context) error {
		return errors.Join(logs.Shutdown(ctx), metrics.Shutdown(ctx), traces.Shutdown(ctx))
	}, nil
}

func (t *telemetry) observe(ctx context.Context, operation string, status int, elapsed time.Duration, logEvery int) {
	result := "success"
	if status >= 500 {
		result = "error"
	}
	tags := metric.WithAttributes(attribute.String("operation", operation), attribute.String("outcome", result))
	t.calls.Add(ctx, 1, tags)
	t.duration.Record(ctx, elapsed.Seconds(), tags)
	if status < 500 && (logEvery == 0 || rand.IntN(logEvery) != 0) {
		return
	}
	message, severity, level := "synthetic request completed", otellog.SeverityInfo, slog.LevelInfo
	if status >= 500 {
		message, severity, level = "synthetic request failed", otellog.SeverityError, slog.LevelError
	} else if elapsed >= 500*time.Millisecond {
		message, severity, level = "synthetic request slow", otellog.SeverityWarn, slog.LevelWarn
	}
	span := trace.SpanContextFromContext(ctx)
	t.json.Log(ctx, level, message, "operation", operation, "status_code", status,
		"duration_ms", elapsed.Milliseconds(), "trace_id", span.TraceID().String(), "span_id", span.SpanID().String())
	var record otellog.Record
	record.SetTimestamp(time.Now())
	record.SetSeverity(severity)
	record.SetSeverityText(level.String())
	record.SetBody(attribute.StringValue(message))
	record.AddAttributes(attribute.String("operation", operation), attribute.String("outcome", result),
		attribute.Int("http.status_code", status), attribute.Int64("duration_ms", elapsed.Milliseconds()),
		attribute.String("http.status_text", http.StatusText(status)))
	t.logger.Emit(ctx, record)
}
