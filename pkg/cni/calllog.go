package cni

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DefaultCallLog is where the plugin records every call when neither the
// OWLCNI_CALL_LOG environment variable nor the "logFile" config key is set.
const DefaultCallLog = "/var/log/owlcni/calls.jsonl"

// CallLogEnv names the environment variable that overrides the call log path.
// It is mostly useful with cnitool and in tests; a runtime does not set it.
const CallLogEnv = "OWLCNI_CALL_LOG"

// CallRecord is one line of the call log: the whole conversation between the
// runtime and the plugin for a single CNI call.
type CallRecord struct {
	Time string `json:"time"`
	Verb string `json:"verb"`
	// Env holds the CNI_* variables the runtime set (SPEC.md, Section 2).
	Env map[string]string `json:"env"`
	// Stdin is the request config, Stdout the plugin's answer. Both are kept
	// as JSON when they are JSON, so the log line nests them readably.
	Stdin      json.RawMessage `json:"stdin"`
	Stdout     json.RawMessage `json:"stdout"`
	ExitCode   int             `json:"exit_code"`
	DurationMS float64         `json:"duration_ms"`
	PID        int             `json:"pid"`
	// TraceID is the OpenTelemetry trace of the call, for ADD, DEL and CHECK.
	// The same ID is on the call's lines in the event log and in Jaeger.
	TraceID string `json:"trace_id,omitempty"`
	// DryRun is true for a call made with OWLCNI_EXPLAIN=1: it reported
	// what it would do and changed nothing.
	DryRun bool `json:"dry_run,omitempty"`
}

// cniEnv returns the CNI_* variables of this process.
func cniEnv() map[string]string {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "CNI_") {
			continue
		}
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	return env
}

// rawOrString returns b as it is when it is valid JSON, as a JSON string when
// it is not (so that a broken request still shows up in the log), and null
// when it is empty.
func rawOrString(b []byte) json.RawMessage {
	trimmed := strings.TrimSpace(string(b))
	if trimmed == "" {
		return json.RawMessage("null")
	}
	if json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	quoted, _ := json.Marshal(trimmed)
	return quoted
}

// callLogPath picks the log file: environment first, then config, then default.
func callLogPath(stdin []byte) string {
	if p := os.Getenv(CallLogEnv); p != "" {
		return p
	}
	var conf struct {
		LogFile string `json:"logFile"`
	}
	if json.Unmarshal(stdin, &conf) == nil && conf.LogFile != "" {
		return conf.LogFile
	}
	return DefaultCallLog
}

// appendCall writes one record as a JSON line. O_APPEND makes concurrent
// writers safe: the runtime may run the plugin for several pods at once.
func appendCall(path string, rec CallRecord) error {
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// logCall records one call. A log that cannot be written must never fail the
// CNI call itself, so the problem only goes to stderr, with what to do.
func logCall(verb string, stdin, stdout []byte, exitCode int, start time.Time) {
	path := callLogPath(stdin)
	rec := CallRecord{
		Time:       start.UTC().Format(time.RFC3339Nano),
		Verb:       verb,
		Env:        cniEnv(),
		Stdin:      rawOrString(stdin),
		Stdout:     rawOrString(stdout),
		ExitCode:   exitCode,
		DurationMS: float64(time.Since(start).Microseconds()) / 1000,
		PID:        os.Getpid(),
		TraceID:    lastTraceID,
		DryRun:     lastDryRun,
	}
	if err := appendCall(path, rec); err != nil {
		fmt.Fprintf(os.Stderr,
			"owlcni: this call was not recorded. Make sure %s is writable, or set \"logFile\" in the owlcni config to another path. (%v)\n",
			path, err)
	}
}
