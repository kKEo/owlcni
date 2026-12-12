package observe

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// ServiceName is the name OwlCNI's traces carry in Jaeger.
const ServiceName = "owlcni"

// FlushTimeout is the longest a CNI call waits for its spans to be sent. The
// plugin is a short process and cannot export in the background, so it sends
// its spans just before it exits; this cap keeps a slow or missing collector
// from holding up the kubelet. From Milestone 4 the agent exports instead and
// the call does not wait at all.
const FlushTimeout = 500 * time.Millisecond

// newTracerProvider builds the OpenTelemetry pipeline.
//
// With an endpoint (for example "http://172.18.0.2:4318"), spans go to it
// over OTLP/HTTP. Without one, spans are still created, so every event gets a
// trace and span ID, but they are sent nowhere.
func newTracerProvider(ctx context.Context, endpoint, node string, timeout time.Duration, extra ...sdktrace.TracerProviderOption) (*sdktrace.TracerProvider, error) {
	attrs := []attribute.KeyValue{attribute.String("service.name", ServiceName)}
	if node != "" {
		attrs = append(attrs, attribute.String("k8s.node.name", node))
	}
	opts := []sdktrace.TracerProviderOption{
		sdktrace.WithResource(resource.NewSchemaless(attrs...)),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	}
	if endpoint != "" {
		exporter, err := otlptracehttp.New(ctx,
			otlptracehttp.WithEndpointURL(endpoint+"/v1/traces"),
			otlptracehttp.WithTimeout(timeout),
			// A retry would outlive the plugin process anyway.
			otlptracehttp.WithRetry(otlptracehttp.RetryConfig{Enabled: false}),
		)
		if err != nil {
			return nil, fmt.Errorf("set up trace export to %s: %w", endpoint, err)
		}
		opts = append(opts, sdktrace.WithBatcher(exporter))
	}
	return sdktrace.NewTracerProvider(append(opts, extra...)...), nil
}
