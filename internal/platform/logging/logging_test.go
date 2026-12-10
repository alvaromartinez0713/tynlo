// Colocated with the package on purpose: the T6 task requires this file. The
// rule it pins is the shape of a line — request_id and record present or absent
// on each record kind — and the e2e pillar would see a regression here only as a
// distant mismatch of a whole record. The test never touches stdout: it wraps a
// bytes.Buffer-backed JSON handler, which is the same handler New installs.
package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"
)

// testRequestID is a canonical UUIDv7, the shape platform/server stores.
const testRequestID = "0194f5c1-8f0e-7c3a-9b4d-1e2f3a4b5c6d"

// newTestLogger returns a logger wrapped in the package Handler and forwarding
// to a JSON handler over the returned buffer, exactly as New wires stdout.
func newTestLogger(level slog.Level) (*slog.Logger, *bytes.Buffer) {
	buf := &bytes.Buffer{}
	inner := slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: level})

	return slog.New(&Handler{next: inner}), buf
}

// decodeLines decodes every JSON line the buffer holds.
func decodeLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()

	var lines []map[string]any
	for _, line := range bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var got map[string]any
		if err := json.Unmarshal(line, &got); err != nil {
			t.Fatalf("decode %q: %v", line, err)
		}
		lines = append(lines, got)
	}

	return lines
}

// TestRecordKinds pins the discriminator each producer sets: the record carries
// record with exactly one of access, event or error, plus the request id of the
// context it was written on. The level cannot tell the three apart, which is why
// the attribute exists (docs/design.md §6).
func TestRecordKinds(t *testing.T) {
	tests := []struct {
		name   string
		record string
		msg    string
		attrs  []any
	}{
		{
			name:   "access record",
			record: RecordAccess,
			msg:    "request completed",
			attrs:  []any{"method", "GET", "path", "/:code", "status", 302, "duration_ms", 3, "bytes", 0},
		},
		{
			name:   "event record",
			record: RecordEvent,
			msg:    "resolved code",
			attrs:  []any{"code", "aB3xK9z"},
		},
		{
			name:   "error record",
			record: RecordError,
			msg:    "resolve link",
			attrs:  []any{"code", "not_found"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger, buf := newTestLogger(slog.LevelInfo)
			ctx := WithRecord(WithRequestID(context.Background(), testRequestID), tt.record)

			logger.InfoContext(ctx, tt.msg, tt.attrs...)

			lines := decodeLines(t, buf)
			if len(lines) != 1 {
				t.Fatalf("got %d lines, want 1: %s", len(lines), buf.String())
			}
			t.Logf("line: %s", bytes.TrimSpace(buf.Bytes()))

			got := lines[0]
			if got["record"] != tt.record {
				t.Errorf("record = %v, want %q", got["record"], tt.record)
			}
			if got["request_id"] != testRequestID {
				t.Errorf("request_id = %v, want %q", got["request_id"], testRequestID)
			}
			if got["msg"] != tt.msg {
				t.Errorf("msg = %v, want %q", got["msg"], tt.msg)
			}
			for i := 0; i+1 < len(tt.attrs); i += 2 {
				key, want := tt.attrs[i].(string), tt.attrs[i+1]
				// Numbers decode as float64, so the table's integers are
				// compared in their printed form.
				if fmt.Sprint(got[key]) != fmt.Sprint(want) {
					t.Errorf("%s = %v, want %v", key, got[key], want)
				}
			}
		})
	}
}

// TestNoContextAssets pins that a record written without the vocabulary carries
// neither attribute: absent keys, never empty strings. The empty-id case covers
// the branch that exists so an unset id cannot reach a line as "".
func TestNoContextAssets(t *testing.T) {
	tests := []struct {
		name string
		ctx  context.Context
	}{
		{name: "background context", ctx: context.Background()},
		{name: "empty request id", ctx: WithRequestID(context.Background(), "")},
		{name: "empty record kind", ctx: WithRecord(context.Background(), "")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger, buf := newTestLogger(slog.LevelInfo)

			logger.InfoContext(tt.ctx, "boot")

			lines := decodeLines(t, buf)
			if len(lines) != 1 {
				t.Fatalf("got %d lines, want 1: %s", len(lines), buf.String())
			}
			for _, key := range []string{"request_id", "record"} {
				if value, found := lines[0][key]; found {
					t.Errorf("%s = %v, want the attribute absent", key, value)
				}
			}
		})
	}
}

// TestRequestIDEmpty pins the zero value of the reader: a context without the
// id answers the empty string, so a caller never has to ask whether the value
// is there before reading it.
func TestRequestIDEmpty(t *testing.T) {
	tests := []struct {
		name string
		ctx  context.Context
	}{
		{name: "background context", ctx: context.Background()},
		{name: "other vocabulary only", ctx: WithRecord(context.Background(), RecordAccess)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RequestID(tt.ctx); got != "" {
				t.Fatalf("RequestID() = %q, want the empty string", got)
			}
		})
	}
}

// TestDerivedHandlersKeepInjection pins that WithAttrs and WithGroup return a
// wrapper over the derived handler instead of dropping the injection: a logger
// with pre-set attributes still emits the request id from the context, and a
// logger with an open group emits it, under the inner handler's group, as slog
// itself places every record attribute.
func TestDerivedHandlersKeepInjection(t *testing.T) {
	ctx := WithRecord(WithRequestID(context.Background(), testRequestID), RecordAccess)

	t.Run("WithAttrs", func(t *testing.T) {
		logger, buf := newTestLogger(slog.LevelInfo)

		logger.With("component", "pool").InfoContext(ctx, "request completed")

		lines := decodeLines(t, buf)
		if len(lines) != 1 {
			t.Fatalf("got %d lines, want 1: %s", len(lines), buf.String())
		}
		if got := lines[0]["component"]; got != "pool" {
			t.Errorf("component = %v, want %q", got, "pool")
		}
		if got := lines[0]["request_id"]; got != testRequestID {
			t.Errorf("request_id = %v, want %q", got, testRequestID)
		}
		if got := lines[0]["record"]; got != RecordAccess {
			t.Errorf("record = %v, want %q", got, RecordAccess)
		}
	})

	t.Run("WithGroup", func(t *testing.T) {
		logger, buf := newTestLogger(slog.LevelInfo)

		logger.WithGroup("request").InfoContext(ctx, "request completed")

		lines := decodeLines(t, buf)
		if len(lines) != 1 {
			t.Fatalf("got %d lines, want 1: %s", len(lines), buf.String())
		}
		group, ok := lines[0]["request"].(map[string]any)
		if !ok {
			t.Fatalf("request = %v, want a group object", lines[0]["request"])
		}
		if got := group["request_id"]; got != testRequestID {
			t.Errorf("request.request_id = %v, want %q", got, testRequestID)
		}
		if got := group["record"]; got != RecordAccess {
			t.Errorf("request.record = %v, want %q", got, RecordAccess)
		}
	})
}

// TestLevelFilter pins that the wrapper forwards the level decision to the
// inner handler, so the level New was built with still applies: a Debug record
// is dropped at LevelInfo and nothing reaches the sink.
func TestLevelFilter(t *testing.T) {
	logger, buf := newTestLogger(slog.LevelInfo)
	ctx := WithRecord(WithRequestID(context.Background(), testRequestID), RecordEvent)

	logger.DebugContext(ctx, "dropped")
	if buf.Len() != 0 {
		t.Fatalf("debug record at LevelInfo wrote %q, want no line", buf.String())
	}

	logger.InfoContext(ctx, "kept")
	if lines := decodeLines(t, buf); len(lines) != 1 {
		t.Fatalf("got %d lines after the info record, want 1", len(lines))
	}
}

// TestNew pins the logger New builds: a wrapped handler at the validated level,
// which is what cmd/api installs as the process default with slog.SetDefault.
func TestNew(t *testing.T) {
	logger := New(slog.LevelInfo)

	if _, ok := logger.Handler().(*Handler); !ok {
		t.Fatalf("New().Handler() = %T, want *logging.Handler", logger.Handler())
	}
	if logger.Enabled(context.Background(), slog.LevelDebug) {
		t.Error("New(LevelInfo) enabled debug, want it dropped")
	}
	if !logger.Enabled(context.Background(), slog.LevelInfo) {
		t.Error("New(LevelInfo) dropped info, want it enabled")
	}
}
