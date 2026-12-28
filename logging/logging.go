// Package logging implements yFramework's machine-first JSON Lines structured
// logger, lifetime bootstrap stderr fallback logger, central secret redaction,
// and daily local-midnight rollover with Zstandard archiving.
package logging

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

// Level represents structured log severity.
type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

// String returns the canonical lowercase level name.
func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "debug"
	case LevelInfo:
		return "info"
	case LevelWarn:
		return "warn"
	case LevelError:
		return "error"
	default:
		return "info"
	}
}

// ParseLevel converts a level name ("debug", "info", "warn", "error") into a Level.
func ParseLevel(raw string) (Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return LevelDebug, nil
	case "info":
		return LevelInfo, nil
	case "warn", "warning":
		return LevelWarn, nil
	case "error":
		return LevelError, nil
	default:
		return LevelInfo, yerrors.New(yerrors.CodeInvalidInput, fmt.Sprintf("invalid log level %q", raw))
	}
}

// Field represents a typed top-level structured log attribute.
type Field struct {
	Key   string
	Value any
}

func String(key, value string) Field               { return Field{Key: key, Value: value} }
func Int(key string, value int) Field              { return Field{Key: key, Value: value} }
func Int64(key string, value int64) Field          { return Field{Key: key, Value: value} }
func Uint64(key string, value uint64) Field        { return Field{Key: key, Value: value} }
func Bool(key string, value bool) Field            { return Field{Key: key, Value: value} }
func DurationUS(key string, d time.Duration) Field { return Field{Key: key, Value: d.Microseconds()} }
func Any(key string, value any) Field              { return Field{Key: key, Value: value} }

// Err expands an error into canonical error_code, error_message, retryable, and redacted error_chain fields.
func Err(err error) Field {
	return Field{Key: "__error__", Value: err}
}

type ctxKey int

const (
	ctxKeyRequestID ctxKey = iota + 1
	ctxKeyTraceID
	ctxKeyUserID
	ctxKeyJobID
	ctxKeyWorkflowID
)

// WithRequestID attaches a request_id to ctx for correlation.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKeyRequestID, id)
}

// WithTraceID attaches a trace_id to ctx for correlation.
func WithTraceID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKeyTraceID, id)
}

// WithUserID attaches a stable public user_id to ctx for correlation.
func WithUserID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKeyUserID, id)
}

// WithJobID attaches a durable job_id to ctx for correlation.
func WithJobID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKeyJobID, id)
}

// WithWorkflowID attaches a durable workflow_id to ctx for correlation.
func WithWorkflowID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKeyWorkflowID, id)
}

// RequestIDFromContext returns the correlated request_id if present.
func RequestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyRequestID).(string)
	return v
}

// TraceIDFromContext returns the correlated trace_id if present.
func TraceIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKeyTraceID).(string)
	return v
}

// Logger is the narrow framework logging interface exposed to subsystems and components.
type Logger interface {
	Log(ctx context.Context, level Level, event, msg string, fields ...Field)
	Debug(ctx context.Context, event, msg string, fields ...Field)
	Info(ctx context.Context, event, msg string, fields ...Field)
	Warn(ctx context.Context, event, msg string, fields ...Field)
	Error(ctx context.Context, event, msg string, fields ...Field)
	With(fields ...Field) Logger
	Flush() error
	Close() error
}

// Flusher is optionally implemented by sinks supporting explicit flush.
type Flusher interface {
	Flush() error
}

// Options configures a StructuredLogger.
type Options struct {
	Service   string
	Instance  string
	LogStream string
	Level     Level
	Output    io.Writer
	Fallback  *BootstrapLogger
	Now       func() time.Time
}

type sinkState struct {
	mu       sync.Mutex
	out      io.Writer
	fallback *BootstrapLogger
	closed   bool
}

// StructuredLogger emits JSON Lines records matching yFramework's canonical envelope.
type StructuredLogger struct {
	state      *sinkState
	level      Level
	service    string
	instance   string
	logStream  string
	now        func() time.Time
	baseFields []Field
}

// NewStructuredLogger creates a JSON Lines logger backed by opts.Output.
func NewStructuredLogger(opts Options) *StructuredLogger {
	fallback := opts.Fallback
	if fallback == nil {
		fallback = DefaultBootstrapLogger
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	stream := opts.LogStream
	if stream == "" {
		stream = "application"
	}
	return &StructuredLogger{
		state: &sinkState{
			out:      opts.Output,
			fallback: fallback,
		},
		level:     opts.Level,
		service:   opts.Service,
		instance:  opts.Instance,
		logStream: stream,
		now:       nowFn,
	}
}

// With returns a child logger sharing the underlying sink with additional immutable fields.
func (l *StructuredLogger) With(fields ...Field) Logger {
	if len(fields) == 0 {
		return l
	}
	combined := make([]Field, 0, len(l.baseFields)+len(fields))
	combined = append(combined, l.baseFields...)
	combined = append(combined, fields...)
	return &StructuredLogger{
		state:      l.state,
		level:      l.level,
		service:    l.service,
		instance:   l.instance,
		logStream:  l.logStream,
		now:        l.now,
		baseFields: combined,
	}
}

func (l *StructuredLogger) Log(ctx context.Context, level Level, event, msg string, fields ...Field) {
	if l == nil || level < l.level {
		return
	}
	rec := map[string]any{
		"timestamp": l.now().Format(time.RFC3339Nano),
		"level":     level.String(),
		"log":       l.logStream,
		"event":     event,
		"message":   RedactString(msg),
	}
	if l.service != "" {
		rec["service"] = l.service
	}
	if l.instance != "" {
		rec["instance"] = l.instance
	}
	applyContextFields(ctx, rec)
	applyFields(rec, l.baseFields)
	applyFields(rec, fields)

	line, err := json.Marshal(rec)
	if err != nil {
		l.state.fallback.Error(ctx, "logging.marshal_failed", "failed to marshal structured log record", String("original_event", event))
		return
	}
	line = append(line, '\n')

	l.state.mu.Lock()
	closed := l.state.closed
	out := l.state.out
	var writeErr error
	if !closed && out != nil {
		_, writeErr = out.Write(line)
	}
	l.state.mu.Unlock()

	if closed || out == nil {
		l.state.fallback.Log(ctx, level, event, msg, append(l.baseFields, fields...)...)
		return
	}
	if writeErr != nil {
		l.state.fallback.Error(ctx, "logging.write_failed", "failed writing to primary log sink; falling back to stderr",
			String("original_event", event),
			String("write_error", RedactString(writeErr.Error())),
		)
		l.state.fallback.Log(ctx, level, event, msg, append(l.baseFields, fields...)...)
	}
}

func (l *StructuredLogger) Debug(ctx context.Context, event, msg string, fields ...Field) {
	l.Log(ctx, LevelDebug, event, msg, fields...)
}

func (l *StructuredLogger) Info(ctx context.Context, event, msg string, fields ...Field) {
	l.Log(ctx, LevelInfo, event, msg, fields...)
}

func (l *StructuredLogger) Warn(ctx context.Context, event, msg string, fields ...Field) {
	l.Log(ctx, LevelWarn, event, msg, fields...)
}

func (l *StructuredLogger) Error(ctx context.Context, event, msg string, fields ...Field) {
	l.Log(ctx, LevelError, event, msg, fields...)
}

// Flush flushes the underlying output if it implements Flusher or *os.File-style Sync().
func (l *StructuredLogger) Flush() error {
	l.state.mu.Lock()
	defer l.state.mu.Unlock()
	if l.state.closed || l.state.out == nil {
		return nil
	}
	if f, ok := l.state.out.(Flusher); ok {
		return f.Flush()
	}
	if s, ok := l.state.out.(interface{ Sync() error }); ok {
		return s.Sync()
	}
	return nil
}

// Close flushes and closes the underlying sink. Subsequent log calls fall back to BootstrapLogger.
func (l *StructuredLogger) Close() error {
	l.state.mu.Lock()
	if l.state.closed {
		l.state.mu.Unlock()
		return nil
	}
	l.state.closed = true
	out := l.state.out
	l.state.mu.Unlock()

	var firstErr error
	if f, ok := out.(Flusher); ok {
		if err := f.Flush(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if c, ok := out.(io.Closer); ok {
		if err := c.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func applyContextFields(ctx context.Context, rec map[string]any) {
	if ctx == nil {
		return
	}
	if v, ok := ctx.Value(ctxKeyRequestID).(string); ok && v != "" {
		rec["request_id"] = v
	}
	if v, ok := ctx.Value(ctxKeyTraceID).(string); ok && v != "" {
		rec["trace_id"] = v
	}
	if v, ok := ctx.Value(ctxKeyUserID).(string); ok && v != "" {
		rec["user_id"] = v
	}
	if v, ok := ctx.Value(ctxKeyJobID).(string); ok && v != "" {
		rec["job_id"] = v
	}
	if v, ok := ctx.Value(ctxKeyWorkflowID).(string); ok && v != "" {
		rec["workflow_id"] = v
	}
}

func applyFields(rec map[string]any, fields []Field) {
	for _, f := range fields {
		if f.Key == "" {
			continue
		}
		if f.Key == "__error__" {
			err, _ := f.Value.(error)
			if err == nil {
				continue
			}
			rec["error_code"] = string(yerrors.CodeOf(err))
			rec["error_message"] = RedactString(yerrors.PublicMessageOf(err))
			rec["retryable"] = yerrors.IsRetryable(err)
			chain := yerrors.ErrorChain(err)
			redactedChain := make([]string, len(chain))
			for i, item := range chain {
				redactedChain[i] = RedactString(item)
			}
			rec["error_chain"] = redactedChain
			continue
		}
		// Prevent caller fields from spoofing core timestamp/level envelope keys unless explicitly intended.
		if f.Key == "timestamp" || f.Key == "level" || f.Key == "event" {
			continue
		}
		rec[f.Key] = RedactValue(f.Key, f.Value)
	}
}
