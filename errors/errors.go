// Package errors defines the canonical framework error model for yFramework.
//
// Errors distinguish between safe public messages suitable for external
// responses and internal causes preserved strictly for structured diagnostics.
package errors

import (
	stderrors "errors"
	"fmt"
	"net/http"
	"strings"
)

// Code is a stable machine-readable error identifier.
type Code string

const (
	CodeInvalidInput     Code = "INVALID_INPUT"
	CodeValidationFailed Code = "VALIDATION_FAILED"
	CodeNotFound         Code = "NOT_FOUND"
	CodeConflict         Code = "CONFLICT"
	CodeUnauthorized     Code = "UNAUTHORIZED"
	CodeForbidden        Code = "FORBIDDEN"
	CodeMethodNotAllowed Code = "METHOD_NOT_ALLOWED"
	CodeRateLimited      Code = "RATE_LIMITED"
	CodeUnavailable      Code = "UNAVAILABLE"
	CodeTimeout          Code = "TIMEOUT"
	CodeInternal         Code = "INTERNAL"
	CodeConfigInvalid    Code = "CONFIG_INVALID"
	CodeDatabase         Code = "DATABASE_ERROR"
	CodeMigration        Code = "MIGRATION_ERROR"
	CodeUnsupportedDB    Code = "UNSUPPORTED_DATABASE"
	CodeLockContention   Code = "LOCK_CONTENTION"
	CodeComposition      Code = "COMPOSITION_ERROR"
	CodeFrozen           Code = "REGISTRY_FROZEN"
)

// FieldError describes a single validation failure on a specific field.
type FieldError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// String formats the field error for human-readable diagnostics.
func (f FieldError) String() string {
	if f.Field != "" {
		return fmt.Sprintf("%s: %s", f.Field, f.Message)
	}
	return f.Message
}

// Error is the canonical structured error type across yFramework.
//
// Error() intentionally omits the internal Cause so accidental formatting into
// an external response never leaks credentials, SQL, or stack details.
type Error struct {
	Code       Code         `json:"code"`
	Message    string       `json:"message"`
	HTTPStatus int          `json:"http_status"`
	Retryable  bool         `json:"retryable"`
	Fields     []FieldError `json:"fields,omitempty"`
	Cause      error        `json:"-"`
}

// Option configures an Error during construction.
type Option func(*Error)

// WithStatus overrides the default HTTP status mapped from the error Code.
func WithStatus(status int) Option {
	return func(e *Error) {
		if status >= 100 && status <= 599 {
			e.HTTPStatus = status
		}
	}
}

// WithRetryable marks whether the operation that produced this error may be retried.
func WithRetryable(retryable bool) Option {
	return func(e *Error) {
		e.Retryable = retryable
	}
}

// WithFields attaches a defensive copy of field errors to the Error.
func WithFields(fields ...FieldError) Option {
	return func(e *Error) {
		if len(fields) == 0 {
			return
		}
		e.Fields = append(e.Fields, fields...)
	}
}

// WithField attaches a single field error to the Error.
func WithField(field, code, message string) Option {
	return WithFields(FieldError{
		Field:   field,
		Code:    code,
		Message: message,
	})
}

// New constructs a new framework Error with a stable code and safe public message.
func New(code Code, publicMessage string, opts ...Option) *Error {
	return Wrap(nil, code, publicMessage, opts...)
}

// Wrap constructs a new framework Error wrapping an internal cause.
func Wrap(cause error, code Code, publicMessage string, opts ...Option) *Error {
	if code == "" {
		code = CodeInternal
	}
	if publicMessage == "" {
		publicMessage = defaultPublicMessage(code)
	}
	err := &Error{
		Code:       code,
		Message:    publicMessage,
		HTTPStatus: defaultHTTPStatus(code),
		Cause:      cause,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(err)
		}
	}
	return err
}

// Error returns a safe string representation containing only the code and public message.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if len(e.Fields) > 0 {
		parts := make([]string, 0, len(e.Fields))
		for _, f := range e.Fields {
			parts = append(parts, f.String())
		}
		return fmt.Sprintf("%s: %s (%s)", e.Code, e.Message, strings.Join(parts, "; "))
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// PublicMessage returns the external-safe message.
func (e *Error) PublicMessage() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// Unwrap returns the internal cause for standard errors.Is and errors.As traversal.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Is supports errors.Is matching against sentinel *Error values by Code.
func (e *Error) Is(target error) bool {
	if e == nil {
		return false
	}
	t, ok := target.(*Error)
	if !ok || t == nil {
		return false
	}
	return t.Code != "" && e.Code == t.Code
}

// As extracts a *Error from err if present in its unwrap chain.
func As(err error) (*Error, bool) {
	var fe *Error
	if stderrors.As(err, &fe) {
		return fe, true
	}
	return nil, false
}

// IsCode reports whether any *Error in err's chain has the specified Code.
func IsCode(err error, code Code) bool {
	if err == nil || code == "" {
		return false
	}
	for cur := err; cur != nil; cur = stderrors.Unwrap(cur) {
		if fe, ok := cur.(*Error); ok && fe.Code == code {
			return true
		}
	}
	var fe *Error
	if stderrors.As(err, &fe) && fe.Code == code {
		return true
	}
	return false
}

// CodeOf returns the Code of the outermost *Error in err, or CodeInternal if none is found.
func CodeOf(err error) Code {
	if err == nil {
		return ""
	}
	if fe, ok := As(err); ok {
		return fe.Code
	}
	return CodeInternal
}

// HTTPStatusOf returns the HTTP status mapped from err, defaulting to 500.
func HTTPStatusOf(err error) int {
	if err == nil {
		return http.StatusOK
	}
	if fe, ok := As(err); ok && fe.HTTPStatus > 0 {
		return fe.HTTPStatus
	}
	return http.StatusInternalServerError
}

// PublicMessageOf returns a safe public message for err, never exposing raw internal errors.
func PublicMessageOf(err error) string {
	if err == nil {
		return ""
	}
	if fe, ok := As(err); ok && fe.Message != "" {
		return fe.Message
	}
	return defaultPublicMessage(CodeInternal)
}

// IsRetryable reports whether err is marked retryable.
func IsRetryable(err error) bool {
	if fe, ok := As(err); ok {
		return fe.Retryable
	}
	return false
}

// FieldsOf returns a defensive copy of any field errors attached to err.
func FieldsOf(err error) []FieldError {
	fe, ok := As(err)
	if !ok || len(fe.Fields) == 0 {
		return nil
	}
	cp := make([]FieldError, len(fe.Fields))
	copy(cp, fe.Fields)
	return cp
}

// ErrorChain returns the unwrapped chain of diagnostic error messages for internal logging.
func ErrorChain(err error) []string {
	if err == nil {
		return nil
	}
	var chain []string
	for cur := err; cur != nil; cur = stderrors.Unwrap(cur) {
		chain = append(chain, cur.Error())
	}
	return chain
}

func defaultHTTPStatus(code Code) int {
	switch code {
	case CodeInvalidInput:
		return http.StatusBadRequest
	case CodeValidationFailed:
		return http.StatusUnprocessableEntity
	case CodeUnauthorized:
		return http.StatusUnauthorized
	case CodeForbidden:
		return http.StatusForbidden
	case CodeNotFound:
		return http.StatusNotFound
	case CodeMethodNotAllowed:
		return http.StatusMethodNotAllowed
	case CodeConflict, CodeLockContention:
		return http.StatusConflict
	case CodeRateLimited:
		return http.StatusTooManyRequests
	case CodeUnavailable:
		return http.StatusServiceUnavailable
	case CodeTimeout:
		return http.StatusGatewayTimeout
	default:
		return http.StatusInternalServerError
	}
}

func defaultPublicMessage(code Code) string {
	switch code {
	case CodeInvalidInput:
		return "invalid request input"
	case CodeValidationFailed:
		return "validation failed"
	case CodeUnauthorized:
		return "authentication required"
	case CodeForbidden:
		return "permission denied"
	case CodeNotFound:
		return "resource not found"
	case CodeMethodNotAllowed:
		return "method not allowed"
	case CodeConflict:
		return "resource conflict"
	case CodeRateLimited:
		return "rate limit exceeded"
	case CodeUnavailable:
		return "service temporarily unavailable"
	case CodeTimeout:
		return "operation timed out"
	default:
		return "internal server error"
	}
}
