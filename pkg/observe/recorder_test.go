package observe

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// newTest returns a recorder whose spans and events stay in memory and whose
// clock advances by one millisecond per reading, so durations are fixed.
func newTest(t *testing.T, failStep string) (*Recorder, *tracetest.SpanRecorder, *MemorySink) {
	t.Helper()
	spans := tracetest.NewSpanRecorder()
	sink := &MemorySink{}
	r, err := New(context.Background(), Config{
		Sink:          sink,
		Metrics:       NewMetrics(),
		FailStep:      failStep,
		TracerOptions: []sdktrace.TracerProviderOption{sdktrace.WithSpanProcessor(spans)},
	})
	if err != nil {
		t.Fatal(err)
	}
	tick := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	r.now = func() time.Time {
		tick = tick.Add(time.Millisecond)
		return tick
	}
	t.Cleanup(func() { r.Shutdown(context.Background()) })
	return r, spans, sink
}

var testCall = Call{Verb: "ADD", Pod: "default/web-1", ContainerID: "abc123", Netns: "/var/run/netns/test", IfName: "eth0"}

func TestStepRecordsSpanEventAndMetric(t *testing.T) {
	r, spans, sink := newTest(t, "")
	ctx, end := r.StartCall(context.Background(), testCall)

	err := r.Step(ctx, "ipam.allocate", "10.244.1.0/24", map[string]int{"leased": 0}, func(context.Context) (any, error) {
		return map[string]any{"ip": "10.244.1.2", "leased": 1}, nil
	})
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	boom := errors.New("operation not permitted")
	err = r.Step(ctx, "iface.veth.create", "owlabc", nil, func(context.Context) (any, error) {
		return map[string]string{"host": "absent"}, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Step returned %v; want the step's own error", err)
	}
	end(err)

	// Spans: two steps as children of the call's root span, in one trace.
	got := spans.Ended()
	if len(got) != 3 {
		t.Fatalf("%d spans ended; want 2 steps and the root", len(got))
	}
	okSpan, failed, root := got[0], got[1], got[2]
	if root.Name() != "CNI ADD" || okSpan.Name() != "ipam.allocate" || failed.Name() != "iface.veth.create" {
		t.Errorf("span names = %q, %q, %q", okSpan.Name(), failed.Name(), root.Name())
	}
	for _, s := range []sdktrace.ReadOnlySpan{okSpan, failed} {
		if s.Parent().SpanID() != root.SpanContext().SpanID() || s.SpanContext().TraceID() != root.SpanContext().TraceID() {
			t.Errorf("span %s is not a child of the call's span", s.Name())
		}
	}
	if okSpan.Status().Code != codes.Ok {
		t.Errorf("ok step has status %v", okSpan.Status().Code)
	}
	// A failed step: failed span that carries the error, the step and the partial state.
	if failed.Status().Code != codes.Error || !strings.Contains(failed.Status().Description, "operation not permitted") {
		t.Errorf("failed step has status %+v", failed.Status())
	}
	attrs := map[string]string{}
	for _, a := range failed.Attributes() {
		attrs[string(a.Key)] = a.Value.AsString()
	}
	if attrs["owlcni.step"] != "iface.veth.create" || attrs["owlcni.object"] != "owlabc" || attrs["owlcni.after"] != `{"host":"absent"}` {
		t.Errorf("failed span attributes = %v", attrs)
	}
	if len(failed.Events()) == 0 {
		t.Error("failed span has no exception event")
	}
	if root.Status().Code != codes.Error {
		t.Errorf("the call's span has status %v; want Error because a step failed", root.Status().Code)
	}

	// Events: one per step, tied to its span.
	events := sink.Events()
	if len(events) != 2 {
		t.Fatalf("%d events; want 2", len(events))
	}
	if events[1].SpanID != failed.SpanContext().SpanID().String() || events[1].TraceID != root.SpanContext().TraceID().String() {
		t.Errorf("event IDs %s/%s do not match the span", events[1].TraceID, events[1].SpanID)
	}
	compareGolden(t, "events.golden.jsonl", events)

	// Metrics.
	m := r.Metrics()
	if n := testutil.ToFloat64(m.stepErrors.WithLabelValues("iface.veth.create")); n != 1 {
		t.Errorf("step errors for iface.veth.create = %v; want 1", n)
	}
	if n := testutil.ToFloat64(m.calls.WithLabelValues("ADD", "error")); n != 1 {
		t.Errorf("calls{ADD,error} = %v; want 1", n)
	}
	if n := testutil.CollectAndCount(m.stepSeconds); n != 2 {
		t.Errorf("step duration has %d series; want 2", n)
	}
}

// compareGolden compares events with a file in testdata. Trace and span IDs
// are random, so they are replaced before comparing.
func compareGolden(t *testing.T, name string, events []Event) {
	t.Helper()
	var b strings.Builder
	for _, e := range events {
		e.TraceID, e.SpanID = "TRACE", "SPAN"
		line, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run `go test ./pkg/observe -update` to create it)", err)
	}
	if b.String() != string(want) {
		t.Errorf("events differ from %s.\ngot:\n%swant:\n%s\nIf the change is intended, run `go test ./pkg/observe -update`.", path, b.String(), want)
	}
}

func TestFailStepFailsWithoutRunning(t *testing.T) {
	r, spans, sink := newTest(t, "iface.pod.route")
	ctx, end := r.StartCall(context.Background(), testCall)
	ran := false
	err := r.Step(ctx, "iface.pod.route", "eth0", nil, func(context.Context) (any, error) {
		ran = true
		return nil, nil
	})
	end(err)
	if !errors.Is(err, ErrInjected) || ran {
		t.Fatalf("err = %v, ran = %v; want ErrInjected and the step skipped", err, ran)
	}
	if !strings.Contains(err.Error(), "failStep") {
		t.Errorf("the error does not say how to undo it: %v", err)
	}
	if s := spans.Ended()[0]; s.Status().Code != codes.Error {
		t.Errorf("span status = %v; want Error", s.Status().Code)
	}
	if e := sink.Events(); len(e) != 1 || e[0].Result != "error" {
		t.Errorf("events = %+v", e)
	}
	// Other steps are not affected.
	if err := r.Step(ctx, "ipam.release", "x", nil, func(context.Context) (any, error) { return nil, nil }); err != nil {
		t.Errorf("another step failed: %v", err)
	}
}

func TestNilRecorderOnlyRunsTheStep(t *testing.T) {
	var r *Recorder
	ctx, end := r.StartCall(context.Background(), testCall)
	ran := false
	err := r.Step(ctx, "any", "thing", nil, func(context.Context) (any, error) {
		ran = true
		return nil, errors.New("kept")
	})
	end(err)
	r.Shutdown(ctx)
	r.Metrics().SetPool(1, 2)
	if !ran || err == nil || err.Error() != "kept" {
		t.Errorf("ran = %v, err = %v", ran, err)
	}
}

func TestFileSinkAppendsLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log", "events.jsonl")
	sink := FileSink{Path: path}
	for _, step := range []string{"one", "two"} {
		if err := sink.Write(Event{Step: step, Result: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var steps []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("line is not JSON: %v", err)
		}
		steps = append(steps, e.Step)
	}
	if strings.Join(steps, ",") != "one,two" {
		t.Errorf("steps = %v", steps)
	}
}

func TestShutdownDoesNotWaitLongForAMissingCollector(t *testing.T) {
	// Port 9 (discard) on localhost: nothing listens there.
	r, err := New(context.Background(), Config{OTLPEndpoint: "http://127.0.0.1:9"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, end := r.StartCall(context.Background(), testCall)
	_ = r.Step(ctx, "ipam.allocate", "x", nil, func(context.Context) (any, error) { return nil, nil })
	end(nil)
	start := time.Now()
	r.Shutdown(context.Background())
	if took := time.Since(start); took > FlushTimeout+500*time.Millisecond {
		t.Errorf("Shutdown took %v with no collector; the cap is %v", took, FlushTimeout)
	}
}

func TestPoolMetrics(t *testing.T) {
	m := NewMetrics()
	m.SetPool(3, 253)
	if testutil.ToFloat64(m.ipamLeased) != 3 || testutil.ToFloat64(m.ipamCapacity) != 253 {
		t.Error("pool gauges were not set")
	}
}

func TestExplainNeverRunsTheStep(t *testing.T) {
	sink := &MemorySink{}
	metrics := NewMetrics()
	r, err := New(context.Background(), Config{Sink: sink, Metrics: metrics, FailStep: "x.fail"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, end := r.StartCall(WithExplain(context.Background()), Call{Verb: "ADD"})
	ran := false
	fn := func(context.Context) (any, error) {
		ran = true
		return "done", nil
	}
	if err := r.StepPlanned(ctx, "x.change", "thing", "old", "new", fn); err != nil {
		t.Fatal(err)
	}
	// Not even the fault switch fires: nothing runs, so nothing can fail.
	if err := r.Step(ctx, "x.fail", "thing", "old", fn); err != nil {
		t.Fatal(err)
	}
	end(nil)
	if ran {
		t.Fatal("a dry run called the step's function")
	}
	events := sink.Events()
	if len(events) != 2 || events[0].Result != ResultDryRun || events[0].Before != "old" || events[0].After != "new" {
		t.Errorf("events = %+v", events)
	}
	if events[1].After != nil {
		t.Errorf("a step without a plan must show no state after: %+v", events[1])
	}
	if n := testutil.CollectAndCount(metrics.Registry); n != 2 {
		// Only the two pool gauges, which always exist: no call, no step.
		t.Errorf("a dry run was counted: %d metric series", n)
	}

	// A nil recorder must skip the function too.
	var none *Recorder
	if err := none.Step(WithExplain(context.Background()), "x.change", "thing", nil, fn); err != nil || ran {
		t.Errorf("nil recorder in a dry run: err = %v, ran = %v", err, ran)
	}
}
