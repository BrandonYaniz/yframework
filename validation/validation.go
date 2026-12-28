// Package validation provides deterministic structural and input validation
// utilities backed by the canonical yFramework errors.FieldError model.
package validation

import (
	"fmt"
	"math"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

var identifierPattern = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,127}$`)

// Collector accumulates validation field errors in deterministic order.
type Collector struct {
	fields []yerrors.FieldError
}

// New creates an empty validation Collector.
func New() *Collector {
	return &Collector{}
}

// Add appends a field error with an explicit field name, code, and message.
func (c *Collector) Add(field, code, message string) {
	if code == "" {
		code = "invalid"
	}
	c.fields = append(c.fields, yerrors.FieldError{
		Field:   field,
		Code:    code,
		Message: message,
	})
}

// Merge appends all field errors from another collector in order.
func (c *Collector) Merge(other *Collector) {
	if other == nil || len(other.fields) == 0 {
		return
	}
	c.fields = append(c.fields, other.fields...)
}

// HasErrors reports whether any validation errors have been recorded.
func (c *Collector) HasErrors() bool {
	return c != nil && len(c.fields) > 0
}

// Len returns the number of recorded field errors.
func (c *Collector) Len() int {
	if c == nil {
		return 0
	}
	return len(c.fields)
}

// Fields returns a defensive copy of all recorded field errors in order.
func (c *Collector) Fields() []yerrors.FieldError {
	if c == nil || len(c.fields) == 0 {
		return nil
	}
	out := make([]yerrors.FieldError, len(c.fields))
	copy(out, c.fields)
	return out
}

// Err converts recorded field errors into a canonical *errors.Error, or nil if valid.
func (c *Collector) Err() error {
	if !c.HasErrors() {
		return nil
	}
	return yerrors.New(
		yerrors.CodeValidationFailed,
		"validation failed",
		yerrors.WithFields(c.Fields()...),
	)
}

// ErrWithCode converts recorded field errors into a *errors.Error with a custom code and message.
func (c *Collector) ErrWithCode(code yerrors.Code, message string) error {
	if !c.HasErrors() {
		return nil
	}
	return yerrors.New(code, message, yerrors.WithFields(c.Fields()...))
}

// Required ensures value is non-empty after trimming whitespace.
func (c *Collector) Required(field, value string) {
	if strings.TrimSpace(value) == "" {
		c.Add(field, "required", "field is required")
	}
}

// MinLen ensures the trimmed UTF-8 rune count of value is at least min.
func (c *Collector) MinLen(field, value string, min int) {
	if utf8.RuneCountInString(strings.TrimSpace(value)) < min {
		c.Add(field, "min_length", fmt.Sprintf("must be at least %d characters long", min))
	}
}

// MaxLen ensures the trimmed UTF-8 rune count of value is at most max.
func (c *Collector) MaxLen(field, value string, max int) {
	if utf8.RuneCountInString(strings.TrimSpace(value)) > max {
		c.Add(field, "max_length", fmt.Sprintf("must be at most %d characters long", max))
	}
}

// BetweenLen ensures the trimmed UTF-8 rune count of value is within [min, max].
func (c *Collector) BetweenLen(field, value string, min, max int) {
	n := utf8.RuneCountInString(strings.TrimSpace(value))
	if n < min || n > max {
		c.Add(field, "length_out_of_range", fmt.Sprintf("must be between %d and %d characters long", min, max))
	}
}

// IntRange ensures value is within [min, max].
func (c *Collector) IntRange(field string, value, min, max int) {
	if value < min || value > max {
		c.Add(field, "out_of_range", fmt.Sprintf("must be between %d and %d", min, max))
	}
}

// PositiveInt ensures value > 0.
func (c *Collector) PositiveInt(field string, value int) {
	if value <= 0 {
		c.Add(field, "must_be_positive", "must be greater than zero")
	}
}

// NonNegativeInt ensures value >= 0.
func (c *Collector) NonNegativeInt(field string, value int) {
	if value < 0 {
		c.Add(field, "must_be_non_negative", "must be greater than or equal to zero")
	}
}

// PositiveDuration ensures d > 0.
func (c *Collector) PositiveDuration(field string, d time.Duration) {
	if d <= 0 {
		c.Add(field, "must_be_positive", "duration must be greater than zero")
	}
}

// NonNegativeDuration ensures d >= 0.
func (c *Collector) NonNegativeDuration(field string, d time.Duration) {
	if d < 0 {
		c.Add(field, "must_be_non_negative", "duration must be greater than or equal to zero")
	}
}

// OneOf ensures value matches one of the allowed values.
func OneOf[T comparable](c *Collector, field string, value T, allowed ...T) {
	for _, a := range allowed {
		if value == a {
			return
		}
	}
	c.Add(field, "invalid_choice", "value is not an allowed option")
}

// Identifier validates a stable framework identifier (lowercase ASCII, digits, '.', '_', '-').
func (c *Collector) Identifier(field, value string) {
	if !identifierPattern.MatchString(value) {
		c.Add(field, "invalid_identifier", "must start with a lowercase letter and contain only lowercase letters, digits, '.', '_', or '-'")
	}
}

// Email validates a bare RFC 5322 email address (no display name, no whitespace, domain with dot).
func (c *Collector) Email(field, value string) {
	if value == "" {
		return
	}
	if strings.TrimSpace(value) != value || strings.ContainsAny(value, " \t\r\n") {
		c.Add(field, "invalid_email", "must be a valid email address")
		return
	}
	addr, err := mail.ParseAddress(value)
	if err != nil || addr.Address != value || addr.Name != "" {
		c.Add(field, "invalid_email", "must be a valid email address")
		return
	}
	parts := strings.Split(addr.Address, "@")
	if len(parts) != 2 || parts[0] == "" || !strings.Contains(parts[1], ".") || strings.HasPrefix(parts[1], ".") || strings.HasSuffix(parts[1], ".") {
		c.Add(field, "invalid_email", "must be a valid email address")
	}
}

// Origin validates an explicit HTTP or HTTPS browser origin (scheme + host[:port], no path/query/fragment/userinfo).
func (c *Collector) Origin(field, raw string) {
	if raw == "" {
		return
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		c.Add(field, "invalid_origin", "must be an explicit http or https origin without path, query, or fragment")
	}
}

// ParseIntStrict parses a base-10 integer consuming the entire input with no trailing garbage.
func ParseIntStrict(raw string) (int64, error) {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return 0, yerrors.New(yerrors.CodeInvalidInput, "invalid integer value")
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, yerrors.Wrap(err, yerrors.CodeInvalidInput, "invalid integer value")
	}
	return v, nil
}

// ParseFloatStrict parses a finite floating-point number consuming the entire input.
func ParseFloatStrict(raw string) (float64, error) {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return 0, yerrors.New(yerrors.CodeInvalidInput, "invalid numeric value")
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, yerrors.Wrap(err, yerrors.CodeInvalidInput, "invalid numeric value")
	}
	return v, nil
}
