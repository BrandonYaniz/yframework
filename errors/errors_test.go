package errors

import (
	stderrors "errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestNewAndDefaults(t *testing.T) {
	err := New(CodeNotFound, "article not found")
	if err.Code != CodeNotFound {
		t.Fatalf("got code %q, want %q", err.Code, CodeNotFound)
	}
	if err.HTTPStatus != http.StatusNotFound {
		t.Fatalf("got status %d, want %d", err.HTTPStatus, http.StatusNotFound)
	}
	if err.PublicMessage() != "article not found" {
		t.Fatalf("got message %q", err.PublicMessage())
	}
	if err.Retryable {
		t.Fatalf("expected non-retryable by default")
	}
	if !IsCode(err, CodeNotFound) {
		t.Fatalf("expected IsCode to match CodeNotFound")
	}
	if !stderrors.Is(err, &Error{Code: CodeNotFound}) {
		t.Fatalf("expected stderrors.Is sentinel match on Code")
	}
}

func TestWrapHidesCauseFromPublicSurfaces(t *testing.T) {
	secretCause := stderrors.New("dial tcp 10.0.0.5:3306: password=supersecretvalue")
	err := Wrap(secretCause, CodeDatabase, "database operation failed", WithRetryable(true))

	if strings.Contains(err.Error(), "supersecretvalue") {
		t.Fatalf("Error() leaked internal cause: %s", err.Error())
	}
	if strings.Contains(err.PublicMessage(), "supersecretvalue") {
		t.Fatalf("PublicMessage() leaked internal cause: %s", err.PublicMessage())
	}
	if PublicMessageOf(err) != "database operation failed" {
		t.Fatalf("unexpected PublicMessageOf: %q", PublicMessageOf(err))
	}
	if !stderrors.Is(err, secretCause) {
		t.Fatalf("expected Unwrap chain to preserve cause")
	}
	if !IsRetryable(err) {
		t.Fatalf("expected retryable=true")
	}
	chain := ErrorChain(err)
	if len(chain) != 2 {
		t.Fatalf("expected chain of length 2, got %d: %v", len(chain), chain)
	}
}

func TestPlainErrorDoesNotLeakViaPublicMessageOf(t *testing.T) {
	raw := stderrors.New("sql: duplicate key on secret_token_hash")
	if msg := PublicMessageOf(raw); msg != "internal server error" {
		t.Fatalf("got %q, want generic internal server error", msg)
	}
	if code := CodeOf(raw); code != CodeInternal {
		t.Fatalf("got code %q, want %q", code, CodeInternal)
	}
	if status := HTTPStatusOf(raw); status != http.StatusInternalServerError {
		t.Fatalf("got status %d, want 500", status)
	}
}

func TestWrappedInFmtErrorfStillInspectable(t *testing.T) {
	base := New(CodeForbidden, "cannot edit record")
	wrapped := fmt.Errorf("handler failed: %w", base)
	if !IsCode(wrapped, CodeForbidden) {
		t.Fatalf("IsCode failed through fmt.Errorf wrap")
	}
	if HTTPStatusOf(wrapped) != http.StatusForbidden {
		t.Fatalf("HTTPStatusOf got %d, want 403", HTTPStatusOf(wrapped))
	}
}

func TestFieldsDefensiveCopy(t *testing.T) {
	err := New(
		CodeValidationFailed,
		"invalid request",
		WithField("email", "invalid_email", "must be a valid email"),
		WithStatus(http.StatusBadRequest),
	)
	if err.HTTPStatus != http.StatusBadRequest {
		t.Fatalf("WithStatus override failed: got %d", err.HTTPStatus)
	}
	fields := FieldsOf(err)
	if len(fields) != 1 || fields[0].Field != "email" || fields[0].Code != "invalid_email" {
		t.Fatalf("unexpected fields: %+v", fields)
	}
	fields[0].Field = "mutated"
	if FieldsOf(err)[0].Field != "email" {
		t.Fatalf("FieldsOf did not return a defensive copy")
	}
}
