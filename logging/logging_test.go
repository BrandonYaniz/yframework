package logging

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, stderrors.New("disk full")
}

func TestStructuredLoggerJSONLinesLevelAndRedaction(t *testing.T) {
	var out, fallback bytes.Buffer
	fixedTime := time.Date(2026, 12, 27, 23, 15, 0, 0, time.FixedZone("CST", -6*3600))

	logger := NewStructuredLogger(Options{
		Service:   "ycms",
		Instance:  "www.archivenine.com",
		LogStream: "application",
		Level:     LevelInfo,
		Output:    &out,
		Fallback:  NewBootstrapLogger(&fallback),
		Now:       func() time.Time { return fixedTime },
	})

	ctx := WithTraceID(WithRequestID(context.Background(), "req-abc"), "trace-xyz")

	// Filtered out because level < LevelInfo.
	logger.Debug(ctx, "debug.ignored", "should not appear")
	if out.Len() != 0 {
		t.Fatalf("debug message was not filtered: %s", out.String())
	}

	child := logger.With(String("component", "auth"))
	cause := stderrors.New("dial user:supersecret@tcp(127.0.0.1:3306)/db failed")
	child.Error(ctx, "authentication.failed", "login failed",
		String("authorization", "Bearer eyJhbGciOiJIUzI1NiJ9.secret"),
		String("lease_token", "lease-secret-123"),
		String("token_type", "bearer"),
		Int("llm_input_tokens", 42),
		Err(yerrors.Wrap(cause, yerrors.CodeUnauthorized, "authentication failed")),
	)

	raw := out.String()
	for _, secret := range []string{"supersecret", "eyJhbGciOiJIUzI1NiJ9", "lease-secret-123"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("log output leaked sensitive value %q: %s", secret, raw)
		}
	}

	var rec map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &rec); err != nil {
		t.Fatalf("failed to parse JSON line: %v", err)
	}
	if rec["service"] != "ycms" || rec["instance"] != "www.archivenine.com" || rec["component"] != "auth" {
		t.Fatalf("missing canonical envelope fields: %+v", rec)
	}
	if rec["authorization"] != RedactedValue || rec["lease_token"] != RedactedValue {
		t.Fatalf("sensitive keys not redacted: %+v", rec)
	}
	if rec["token_type"] != "bearer" || rec["llm_input_tokens"] != float64(42) {
		t.Fatalf("safe token metadata fields should remain visible: %+v", rec)
	}
	if rec["error_code"] != string(yerrors.CodeUnauthorized) {
		t.Fatalf("expected error_code UNAUTHORIZED, got %v", rec["error_code"])
	}
}

func TestStructuredLoggerFallbackOnWriteErrorAndAfterClose(t *testing.T) {
	var fallback bytes.Buffer
	bl := NewBootstrapLogger(&fallback)

	// Case 1: write error falls back to bootstrap logger.
	logger := NewStructuredLogger(Options{
		Service:  "bookdragon",
		Level:    LevelInfo,
		Output:   failingWriter{},
		Fallback: bl,
	})
	logger.Warn(context.Background(), "db.slow", "slow query")
	if !strings.Contains(fallback.String(), "logging.write_failed") || !strings.Contains(fallback.String(), "db.slow") {
		t.Fatalf("expected fallback output on write error, got: %s", fallback.String())
	}

	// Case 2: after Close(), further logs go to bootstrap logger cleanly.
	fallback.Reset()
	var primary bytes.Buffer
	l2 := NewStructuredLogger(Options{
		Service:  "bookdragon",
		Level:    LevelInfo,
		Output:   &primary,
		Fallback: bl,
	})
	if err := l2.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	l2.Info(context.Background(), "shutdown.complete", "final message")
	if primary.Len() != 0 {
		t.Fatalf("expected no writes to closed primary output")
	}
	if !strings.Contains(fallback.String(), "shutdown.complete") {
		t.Fatalf("expected closed logger to fall back to bootstrap logger, got: %s", fallback.String())
	}
}

func TestStructuredLoggerConcurrentWrites(t *testing.T) {
	var out bytes.Buffer
	logger := NewStructuredLogger(Options{
		Service: "concurrent",
		Level:   LevelDebug,
		Output:  &out,
	})

	var wg sync.WaitGroup
	const workers = 16
	const perWorker = 25
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				logger.Info(context.Background(), "work.tick", "tick", Int("worker", id), Int("seq", j))
			}
		}(i)
	}
	wg.Wait()

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != workers*perWorker {
		t.Fatalf("got %d lines, want %d", len(lines), workers*perWorker)
	}
	for i, line := range lines {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("corrupted JSON on line %d: %v (%q)", i, err, line)
		}
	}
}

func TestRotatingFileSinkDailyRolloverAndZstdArchive(t *testing.T) {
	dir := t.TempDir()
	// Plant an interrupted .tmp file to verify startup recovery cleans it up.
	staleTmp := filepath.Join(dir, "access-2026-12-25.jsonl.zst.tmp")
	if err := os.WriteFile(staleTmp, []byte("corrupt partial"), 0o640); err != nil {
		t.Fatal(err)
	}

	current := time.Date(2026, 12, 26, 23, 59, 0, 0, time.UTC)
	sink, err := NewRotatingFileSink(RotatingFileOptions{
		Directory:   dir,
		StreamName:  "access",
		Compression: CompressionZstd,
		Now:         func() time.Time { return current },
	})
	if err != nil {
		t.Fatalf("NewRotatingFileSink: %v", err)
	}
	if _, err := os.Stat(staleTmp); !os.IsNotExist(err) {
		t.Fatalf("expected startup recovery to remove stale .tmp file")
	}

	logger := NewStructuredLogger(Options{
		Service:   "ycms",
		LogStream: "access",
		Level:     LevelInfo,
		Output:    sink,
		Now:       func() time.Time { return current },
	})
	logger.Info(context.Background(), "request.completed", "day 1")

	// Advance past midnight -> triggers rollover and Zstd archive creation.
	current = time.Date(2026, 12, 27, 0, 0, 5, 0, time.UTC)
	logger.Info(context.Background(), "request.completed", "day 2")

	if err := logger.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	archivePath := filepath.Join(dir, "access-2026-12-26.jsonl.zst")
	if _, err := os.Stat(archivePath); err != nil {
		t.Fatalf("expected compressed archive %s: %v", archivePath, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "access-2026-12-26.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("expected uncompressed archive to be removed after verification")
	}
}
