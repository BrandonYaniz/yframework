package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestBootstrapLoggerWritesRedactedJSONLines(t *testing.T) {
	var buf bytes.Buffer
	bl := NewBootstrapLogger(&buf)
	ctx := WithTraceID(WithRequestID(context.Background(), "req-1"), "trace-1")

	bl.Error(ctx, "startup.failed", "cannot connect with password=mysecretpw",
		String("database_password", "top-secret-db-pass"),
		String("component", "bootstrap"),
	)

	raw := buf.String()
	if strings.Contains(raw, "mysecretpw") || strings.Contains(raw, "top-secret-db-pass") {
		t.Fatalf("bootstrap logger leaked secret: %s", raw)
	}

	var rec map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &rec); err != nil {
		t.Fatalf("invalid JSON line from bootstrap logger: %v (%q)", err, raw)
	}
	if rec["log"] != "bootstrap" || rec["level"] != "error" || rec["event"] != "startup.failed" {
		t.Fatalf("unexpected envelope: %+v", rec)
	}
	if rec["database_password"] != RedactedValue {
		t.Fatalf("expected redacted password field, got %v", rec["database_password"])
	}
	if rec["request_id"] != "req-1" || rec["trace_id"] != "trace-1" {
		t.Fatalf("expected correlation IDs, got %+v", rec)
	}
}
