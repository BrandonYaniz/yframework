package logging

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"sync"
	"time"
)

// BootstrapLogger is an independent, zero-config stderr logger that remains
// usable before configuration loads, during fallback, and after full logger shutdown.
type BootstrapLogger struct {
	mu  sync.Mutex
	out io.Writer
	now func() time.Time
}

// DefaultBootstrapLogger is the process-lifetime fallback stderr logger.
var DefaultBootstrapLogger = NewBootstrapLogger(os.Stderr)

// NewBootstrapLogger constructs a bootstrap logger writing JSON Lines to w (defaults to os.Stderr).
func NewBootstrapLogger(w io.Writer) *BootstrapLogger {
	if w == nil {
		w = os.Stderr
	}
	return &BootstrapLogger{
		out: w,
		now: time.Now,
	}
}

// Log writes a structured JSON Lines bootstrap record with automatic redaction.
func (b *BootstrapLogger) Log(ctx context.Context, level Level, event, msg string, fields ...Field) {
	if b == nil {
		return
	}
	ts := b.now()
	rec := map[string]any{
		"timestamp": ts.Format(time.RFC3339Nano),
		"level":     level.String(),
		"log":       "bootstrap",
		"event":     event,
		"message":   RedactString(msg),
	}
	applyContextFields(ctx, rec)
	applyFields(rec, fields)

	line, err := json.Marshal(rec)
	if err != nil {
		line = []byte(`{"level":"error","log":"bootstrap","event":"logging.marshal_failed","message":"failed to marshal bootstrap log record"}`)
	}
	line = append(line, '\n')

	b.mu.Lock()
	_, _ = b.out.Write(line)
	b.mu.Unlock()
}

func (b *BootstrapLogger) Debug(ctx context.Context, event, msg string, fields ...Field) {
	b.Log(ctx, LevelDebug, event, msg, fields...)
}

func (b *BootstrapLogger) Info(ctx context.Context, event, msg string, fields ...Field) {
	b.Log(ctx, LevelInfo, event, msg, fields...)
}

func (b *BootstrapLogger) Warn(ctx context.Context, event, msg string, fields ...Field) {
	b.Log(ctx, LevelWarn, event, msg, fields...)
}

func (b *BootstrapLogger) Error(ctx context.Context, event, msg string, fields ...Field) {
	b.Log(ctx, LevelError, event, msg, fields...)
}
