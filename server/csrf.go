package server

import (
	"net/http"
	"strings"
	"time"

	"github.com/BrandonYaniz/yframework/config"
)

// NewCrossOriginProtection constructs Go 1.25+'s standard-library Fetch Metadata
// and Origin CSRF defense configured with the application's explicit approved origins.
func NewCrossOriginProtection(publicOrigin string, approvedOrigins []string) (*http.CrossOriginProtection, error) {
	cop := http.NewCrossOriginProtection()
	seen := make(map[string]bool)
	add := func(orig string) error {
		orig = strings.TrimSpace(orig)
		if orig == "" || seen[orig] {
			return nil
		}
		seen[orig] = true
		return cop.AddTrustedOrigin(orig)
	}
	if err := add(publicOrigin); err != nil {
		return nil, err
	}
	for _, o := range approvedOrigins {
		if err := add(o); err != nil {
			return nil, err
		}
	}
	return cop, nil
}

// NewSessionCookie builds a hardened v1 browser session cookie with HttpOnly,
// SameSite=Lax, Path=/, and Secure (automatically enabled for https:// public origins).
func NewSessionCookie(authCfg config.AuthConfig, publicOrigin, rawSessionToken string, expires time.Time) *http.Cookie {
	name := authCfg.SessionCookieName
	if name == "" {
		name = "__Host-yf_session"
	}
	isHTTPS := strings.HasPrefix(strings.ToLower(strings.TrimSpace(publicOrigin)), "https://")
	return &http.Cookie{
		Name:     name,
		Value:    rawSessionToken,
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		Secure:   isHTTPS,
		SameSite: http.SameSiteLaxMode,
	}
}

// ClearSessionCookie returns an expired cookie that clears the browser session cookie.
func ClearSessionCookie(authCfg config.AuthConfig, publicOrigin string) *http.Cookie {
	c := NewSessionCookie(authCfg, publicOrigin, "", time.Unix(0, 0))
	c.MaxAge = -1
	return c
}
