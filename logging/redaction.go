package logging

import (
	"fmt"
	"regexp"
	"strings"
)

const RedactedValue = "[REDACTED]"

// sensitiveKeyTokens contains normalized key fragments that must never be logged in clear text.
var sensitiveKeyTokens = []string{
	"authorization",
	"cookie",
	"setcookie",
	"password",
	"passwd",
	"secret",
	"token",
	"privatekey",
	"apikey",
	"credential",
	"dsn",
	"bearer",
	"prompt",
	"rawbody",
}

var (
	dsnPasswordPattern  = regexp.MustCompile(`([a-zA-Z0-9._-]+):([^@\s]+)@(tcp|unix)\(`)
	bearerValuePattern  = regexp.MustCompile(`(?i)\b(bearer\s+)([a-zA-Z0-9._~+/=-]{8,})`)
	kvSecretPattern     = regexp.MustCompile(`(?i)\b(password|passwd|secret|token|api_key|apikey)\s*([:=])\s*([^\s,;'"` + "`" + `]+)`)
)

// IsSensitiveKey reports whether key matches a protected field name.
func IsSensitiveKey(key string) bool {
	norm := normalizeKey(key)
	if norm == "" {
		return false
	}
	// Explicitly safe metadata fields that contain "token" (e.g. token_type, llm_input_tokens).
	switch norm {
	case "tokentype", "llminputtokens", "llmoutputtokens", "llmtotaltokens":
		return false
	}
	for _, tok := range sensitiveKeyTokens {
		if strings.Contains(norm, tok) {
			return true
		}
	}
	return false
}

func normalizeKey(key string) string {
	var b strings.Builder
	b.Grow(len(key))
	for _, r := range strings.ToLower(key) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// RedactValue sanitizes values for sensitive keys or strings containing embedded credentials.
func RedactValue(key string, val any) any {
	if IsSensitiveKey(key) {
		return RedactedValue
	}
	switch v := val.(type) {
	case string:
		return RedactString(v)
	case []string:
		out := make([]string, len(v))
		for i, s := range v {
			out[i] = RedactString(s)
		}
		return out
	case fmt.Stringer:
		return RedactString(v.String())
	default:
		return val
	}
}

// RedactString scrubs common embedded credential patterns (DSN passwords, Bearer tokens, key=value passwords).
func RedactString(s string) string {
	if s == "" {
		return s
	}
	s = dsnPasswordPattern.ReplaceAllString(s, `$1:`+RedactedValue+`@$3(`)
	s = bearerValuePattern.ReplaceAllString(s, `$1`+RedactedValue)
	s = kvSecretPattern.ReplaceAllString(s, `$1$2`+RedactedValue)
	return s
}
