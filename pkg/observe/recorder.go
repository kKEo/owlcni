package observe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// ErrInjected is the error of a step that was told to fail with the
// "failStep" config key. It exists for the lab: break one step on purpose and
// watch what the trace, the events and the cleanup look like.
var ErrInjected = errors.New("failed on purpose")

// Call describes the CNI call that steps belong to. It travels in the
// context, so one Recorder can serve many calls at once.
type Call struct {
	Verb        string
	Pod         string // "namespace/name", when the runtime told us
	ContainerID string
	Netns       string
	IfName      string
	// FailStep makes the step with this name fail in this call only. The
	// agent serves many calls with one Recorder, so the switch travels with
	// the call.
	FailStep string
}

type callKey struct{}

type explainKey struct{}

// ResultDryRun is the "result" of an event for a step that was not run
// because the call is in explain mode.
const ResultDryRun = "dry-run"

// WithExplain marks the context as a dry run. Every Step that gets it
// reports what it would do and does not do it: its function is never
// called. Because all changes to a node happen inside steps, a call made
// with such a context changes nothing.
func WithExplain(ctx context.Context) context.Context {
	return context.WithValue(ctx, explainKey{}, true)
}

// Explaining tells whether the context is a dry run. Modules ask it where
// their code between two steps needs something an earlier step would have
// created.
func Explaining(ctx context.Context) bool {
	on, _ := ctx.Value(explainKey{}).(bool)
	return on
}

func callFrom(ctx context.Context) Call {
	c, _ := ctx.Value(callKey{}).(Call)
	return c
}

// Config says where a Recorder sends what it records.
type Config struct {
	// OTLPEndpoint is the base URL of an OTLP/HTTP collector, for example
	// "http://172.18.0.2:4318". Empty means: do not export traces.
	OTLPEndpoint string
	// Node is the node's name, added to every trace.
	Node string
	// Sink receives the events. Nil means: write no events.
	Sink Sink
	// Metrics receives the measurements. Nil means: keep none.
	Metrics *Metrics
	// FailStep makes the step with this name fail without running.
	FailStep string
	// ExportTimeout is how long one export to the collector, and the last
	// flush in Shutdown, may take. Zero means FlushTimeout, which suits a
	// process that lives for one CNI call; the agent allows more.
	ExportTimeout time.Duration
	// TracerOptions are extra options for the tracer provider; tests use
	// them to collect spans in memory.
	TracerOptions []sdktrace.TracerProviderOption
}

// Recorder is how every module tells the world what it does. A step that
// changes the node is wrapped in Step, which gives it a span in the call's
// trace, an event in the event log and a measurement.
//
// A nil *Recorder is valid and records nothing: Step then only runs the
// function. Modules can therefore be used and tested without any setup.
type Recorder struct {
	cfg      Config
	provider *sdktrace.TracerProvider
	tracer   trace.Tracer
	now      func() time.Time
}

// New builds a Recorder. Call Shutdown before the process exits.
func New(ctx context.Context, cfg Config) (*Recorder, error) {
	if cfg.ExportTimeout <= 0 {
		cfg.ExportTimeout = FlushTimeout
	}
	provider, err := newTracerProvider(ctx, cfg.OTLPEndpoint, cfg.Node, cfg.ExportTimeout, cfg.TracerOptions...)
	if err != nil {
		return nil, err
	}
	return &Recorder{cfg: cfg, provider: provider, tracer: provider.Tracer("github.com/kKEo/owlcni"), now: time.Now}, nil
}

// Metrics returns the metric set, which may be nil.
func (r *Recorder) Metrics() *Metrics {
	if r == nil {
		return nil
	}
	return r.cfg.Metrics
}

// StartCall opens the root span of one CNI call. Every Step that gets the
// returned context becomes a child of it. Call end with the call's outcome.
func (r *Recorder) StartCall(ctx context.Context, call Call) (context.Context, func(err error)) {
	ctx = context.WithValue(ctx, callKey{}, call)
	if r == nil {
		return ctx, func(error) {}
	}
	start := r.now()
	ctx, span := r.tracer.Start(ctx, "CNI "+call.Verb, trace.WithAttributes(
		attribute.String("cni.verb", call.Verb),
		attribute.String("cni.container_id", call.ContainerID),
		attribute.String("cni.netns", call.Netns),
		attribute.String("cni.ifname", call.IfName),
		attribute.String("k8s.pod", call.Pod),
	))
	explain := Explaining(ctx)
	if explain {
		span.SetAttributes(attribute.Bool("owlcni.dry_run", true))
	}
	return ctx, func(err error) {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
		if !explain {
			// A dry run did nothing, so it is not counted as a call.
			r.cfg.Metrics.call(call.Verb, r.now().Sub(start), err)
		}
	}
}

// StartTask opens the root span of work that no CNI call asked for, such as
// the agent syncing routes after a node joined. Steps that get the returned
// context become its children, and their events carry name where a CNI call
// has its verb.
func (r *Recorder) StartTask(ctx context.Context, name string) (context.Context, func(err error)) {
	ctx = context.WithValue(ctx, callKey{}, Call{Verb: name})
	if r == nil {
		return ctx, func(error) {}
	}
	ctx, span := r.tracer.Start(ctx, name, trace.WithNewRoot())
	return ctx, func(err error) {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}
}

// TraceID returns the ID of the trace the context belongs to, or "".
func TraceID(ctx context.Context) string {
	sc := trace.SpanContextFromContext(ctx)
	if !sc.HasTraceID() {
		return ""
	}
	return sc.TraceID().String()
}

// Step runs fn as one named step of the current call.
//
// name says what is done ("iface.veth.create"), object to what
// ("owl1a2b3c4d5e6"), and before is the object's state before the step. fn
// returns the state after it. When fn fails, the span is closed as failed and
// carries the step, the error and whatever state fn still returned, and the
// event says "error".
func (r *Recorder) Step(ctx context.Context, name, object string, before any, fn func(ctx context.Context) (after any, err error)) error {
	return r.StepPlanned(ctx, name, object, before, nil, fn)
}

// StepPlanned is Step for a step that can say beforehand what the object
// will look like afterwards. In a dry run (WithExplain) fn is not called and
// the event shows planned as the state after, with the result "dry-run".
// Otherwise planned is ignored and the step runs like any other.
func (r *Recorder) StepPlanned(ctx context.Context, name, object string, before, planned any, fn func(ctx context.Context) (after any, err error)) error {
	explain := Explaining(ctx)
	if r == nil {
		if explain {
			return nil
		}
		_, err := fn(ctx)
		return err
	}
	call := callFrom(ctx)
	start := r.now()
	ctx, span := r.tracer.Start(ctx, name, trace.WithAttributes(
		attribute.String("owlcni.step", name),
		attribute.String("owlcni.object", object),
		attribute.String("owlcni.before", jsonString(before)),
	))

	var after any
	var err error
	if explain {
		after = planned
		span.SetAttributes(attribute.Bool("owlcni.dry_run", true))
	} else if (r.cfg.FailStep != "" && r.cfg.FailStep == name) || (call.FailStep != "" && call.FailStep == name) {
		err = fmt.Errorf("step %s %w: remove \"failStep\" from the OwlCNI config to make it work again", name, ErrInjected)
	} else {
		after, err = fn(ctx)
	}
	took := r.now().Sub(start)

	span.SetAttributes(attribute.String("owlcni.after", jsonString(after)))
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	} else {
		span.SetStatus(codes.Ok, "")
	}
	span.End()
	if !explain {
		r.cfg.Metrics.step(name, took, err)
	}

	if r.cfg.Sink != nil {
		sc := span.SpanContext()
		ev := Event{
			Time:        start.UTC().Format(time.RFC3339Nano),
			TraceID:     sc.TraceID().String(),
			SpanID:      sc.SpanID().String(),
			Verb:        call.Verb,
			Pod:         call.Pod,
			ContainerID: call.ContainerID,
			Netns:       call.Netns,
			Step:        name,
			Object:      object,
			Before:      before,
			After:       after,
			Result:      result(err),
			DurationMS:  float64(took.Microseconds()) / 1000,
		}
		if err != nil {
			ev.Error = err.Error()
		}
		if explain {
			ev.Result = ResultDryRun
		}
		if werr := r.cfg.Sink.Write(ev); werr != nil {
			// A missing event must not fail the pod's networking.
			fmt.Fprintf(os.Stderr, "owlcni: an event was not recorded; make sure the event log is writable or set \"eventFile\" in the owlcni config to another path. (%v)\n", werr)
		}
	}
	return err
}

// Shutdown sends the spans that are still waiting and stops the recorder. It
// waits at most the export timeout. A collector that cannot be reached is reported
// on stderr only: tracing must never fail a CNI call.
func (r *Recorder) Shutdown(ctx context.Context) {
	if r == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.ExportTimeout)
	defer cancel()
	if err := r.provider.Shutdown(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "owlcni: traces were not sent to %s; check that the collector is running and reachable from this node, or remove \"otlpEndpoint\" from the owlcni config. (%v)\n",
			r.cfg.OTLPEndpoint, err)
	}
}

func jsonString(v any) string {
	if v == nil {
		return "null"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}
