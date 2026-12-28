// Package auth implements yFramework's passkey-only human authentication,
// rotating browser sessions with replay detection, opaque hashed bearer tokens
// (user, application, and installation), and append-only security audit events.
package auth

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// ActorType classifies the principal performing an action or audit event.
type ActorType string

const (
	ActorAnonymous    ActorType = "anonymous"
	ActorUser         ActorType = "user"
	ActorApplication  ActorType = "application"
	ActorInstallation ActorType = "installation"
	ActorSystem       ActorType = "system"
)

// Status represents the lifecycle state of a user, passkey, application, or installation.
type Status string

const (
	StatusActive   Status = "active"
	StatusDisabled Status = "disabled"
)

// AuthMethod identifies how a human identity authenticated.
type AuthMethod string

const (
	AuthMethodPasskeySession AuthMethod = "passkey_session"
	AuthMethodPersonalToken  AuthMethod = "personal_token"
)

// NewPublicID generates a time-ordered RFC 9562 UUIDv7 string for public/correlation identities.
func NewPublicID() string {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.NewString()
	}
	return id.String()
}

// UserIdentity is the safe public identity of an authenticated human user.
// It never exposes internal numeric PKs, token hashes, or passkey key material.
type UserIdentity struct {
	UserID          string
	Status          Status
	AuthMethod      AuthMethod
	AuthRevision    uint64
	AuthenticatedAt time.Time
	RecentAuthAt    time.Time
	SessionID       string
	TokenID         string
}

// HasRecentAuth reports whether the user completed passkey authentication within window.
func (u *UserIdentity) HasRecentAuth(now time.Time, window time.Duration) bool {
	if u == nil || u.RecentAuthAt.IsZero() || window <= 0 {
		return false
	}
	return now.Sub(u.RecentAuthAt) <= window
}

// ClientIdentity is the safe public identity of an authenticated registered application principal.
type ClientIdentity struct {
	ApplicationID string
	Name          string
	Label         string
	Status        Status
	AuthRevision  uint64
	TokenID       string
}

// InstallationIdentity is the safe public identity of an authenticated application installation.
type InstallationIdentity struct {
	InstallationID string
	ApplicationID  string
	Name           string
	Status         Status
	AuthRevision   uint64
	TokenID        string
}

// RequestIdentity carries the framework-established authentication context for a request or job.
// Identity is always established by framework infrastructure, never copied from client input.
type RequestIdentity struct {
	User         *UserIdentity
	Application  *ClientIdentity
	Installation *InstallationIdentity
	SystemActor  string
}

// PrimaryActor returns the most specific ActorType and stable public ID for auditing.
func (r *RequestIdentity) PrimaryActor() (ActorType, string) {
	if r == nil {
		return ActorAnonymous, ""
	}
	if r.User != nil {
		return ActorUser, r.User.UserID
	}
	if r.Installation != nil {
		return ActorInstallation, r.Installation.InstallationID
	}
	if r.Application != nil {
		return ActorApplication, r.Application.ApplicationID
	}
	if r.SystemActor != "" {
		return ActorSystem, r.SystemActor
	}
	return ActorAnonymous, ""
}

type identityCtxKey struct{}

// WithIdentity returns a child context carrying trusted framework RequestIdentity.
func WithIdentity(ctx context.Context, id *RequestIdentity) context.Context {
	if id == nil {
		return ctx
	}
	return context.WithValue(ctx, identityCtxKey{}, id)
}

// IdentityFromContext extracts trusted framework RequestIdentity from ctx, if present.
func IdentityFromContext(ctx context.Context) (*RequestIdentity, bool) {
	if ctx == nil {
		return nil, false
	}
	id, ok := ctx.Value(identityCtxKey{}).(*RequestIdentity)
	return id, ok && id != nil
}
