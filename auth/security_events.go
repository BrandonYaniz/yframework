package auth

import (
	"context"
	"encoding/json"
	"strings"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/logging"
	"github.com/BrandonYaniz/yframework/transaction"
)

// SecurityEvent represents an append-only security audit record written to
// framework_security_events without secrets or unrestricted sensitive payloads.
type SecurityEvent struct {
	EventName   string
	ActorType   ActorType
	ActorID     string
	SubjectType string
	SubjectID   string
	Result      string
	Metadata    map[string]any
}

// WriteSecurityEvent persists a redacted append-only security event into framework_security_events.
func WriteSecurityEvent(ctx context.Context, exec transaction.Executor, ev SecurityEvent) (string, error) {
	if exec == nil {
		return "", yerrors.New(yerrors.CodeDatabase, "security event executor is nil")
	}
	if strings.TrimSpace(ev.EventName) == "" {
		return "", yerrors.New(yerrors.CodeInvalidInput, "security event name is required")
	}
	if ev.ActorType == "" {
		ev.ActorType = ActorSystem
	}
	if ev.SubjectType == "" {
		ev.SubjectType = "unknown"
	}
	if ev.Result == "" {
		ev.Result = "success"
	}

	var metaJSON *string
	if len(ev.Metadata) > 0 {
		sanitized := sanitizeMetadata(ev.Metadata)
		b, err := json.Marshal(sanitized)
		if err != nil {
			return "", yerrors.Wrap(err, yerrors.CodeInternal, "failed encoding security event metadata")
		}
		s := string(b)
		metaJSON = &s
	}

	evID := NewPublicID()
	var reqID, traceID *string
	if rid := logging.RequestIDFromContext(ctx); len(rid) == 36 {
		reqID = &rid
	}
	if tid := logging.TraceIDFromContext(ctx); len(tid) == 36 {
		traceID = &tid
	}

	const q = `
INSERT INTO framework_security_events
	(security_event_id, event_name, actor_type, actor_id, subject_type, subject_id, result, request_id, trace_id, metadata_json)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

	_, err := exec.ExecContext(ctx, q,
		evID,
		ev.EventName,
		string(ev.ActorType),
		nullableString(ev.ActorID),
		ev.SubjectType,
		nullableString(ev.SubjectID),
		ev.Result,
		reqID,
		traceID,
		metaJSON,
	)
	if err != nil {
		return "", yerrors.Wrap(err, yerrors.CodeDatabase, "failed writing security audit event")
	}
	return evID, nil
}

func sanitizeMetadata(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		if logging.IsSensitiveKey(k) {
			out[k] = logging.RedactedValue
			continue
		}
		if nested, ok := v.(map[string]any); ok {
			out[k] = sanitizeMetadata(nested)
			continue
		}
		out[k] = logging.RedactValue(k, v)
	}
	return out
}

func nullableString(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	cp := s
	return &cp
}
