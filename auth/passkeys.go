package auth

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
	"sync"
	"time"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

// CeremonyKind identifies a WebAuthn ceremony type.
type CeremonyKind string

const (
	CeremonyRegister     CeremonyKind = "register"
	CeremonyAuthenticate CeremonyKind = "authenticate"
)

// Challenge represents a one-time server-generated WebAuthn ceremony challenge.
type Challenge struct {
	ID              string
	Challenge       string
	Kind            CeremonyKind
	UserID          string
	RPID            string
	ApprovedOrigins []string
	CreatedAt       time.Time
	ExpiresAt       time.Time
}

// ChallengeStore manages cryptographically random one-time WebAuthn challenges
// with bounded TTL and atomic single-use consumption to prevent replay.
type ChallengeStore struct {
	mu         sync.Mutex
	ttl        time.Duration
	now        func() time.Time
	challenges map[string]Challenge
}

// NewChallengeStore constructs a ChallengeStore with the given TTL (default 5 minutes).
func NewChallengeStore(ttl time.Duration, nowFn func() time.Time) *ChallengeStore {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	return &ChallengeStore{
		ttl:        ttl,
		now:        nowFn,
		challenges: make(map[string]Challenge),
	}
}

// Issue creates and stores a fresh 32-byte base64url one-time WebAuthn challenge.
func (s *ChallengeStore) Issue(kind CeremonyKind, userID, rpID string, approvedOrigins []string) (Challenge, error) {
	if rpID == "" {
		return Challenge{}, yerrors.New(yerrors.CodeConfigInvalid, "WebAuthn RP ID is required")
	}
	if len(approvedOrigins) == 0 {
		return Challenge{}, yerrors.New(yerrors.CodeConfigInvalid, "at least one approved WebAuthn origin is required")
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return Challenge{}, yerrors.Wrap(err, yerrors.CodeInternal, "failed generating WebAuthn challenge")
	}
	now := s.now()
	ch := Challenge{
		ID:              NewPublicID(),
		Challenge:       base64.RawURLEncoding.EncodeToString(raw[:]),
		Kind:            kind,
		UserID:          userID,
		RPID:            strings.ToLower(strings.TrimSpace(rpID)),
		ApprovedOrigins: append([]string(nil), approvedOrigins...),
		CreatedAt:       now,
		ExpiresAt:       now.Add(s.ttl),
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// Opportunistically prune expired challenges.
	for k, existing := range s.challenges {
		if !now.Before(existing.ExpiresAt) {
			delete(s.challenges, k)
		}
	}
	s.challenges[ch.ID] = ch
	return ch, nil
}

// Consume atomically removes and validates a one-time challenge matching kind, origin, and RP ID.
// Any replay attempt fails with CodeUnauthorized.
func (s *ChallengeStore) Consume(challengeID string, kind CeremonyKind, rpID, origin string) (Challenge, error) {
	s.mu.Lock()
	ch, ok := s.challenges[challengeID]
	if ok {
		delete(s.challenges, challengeID)
	}
	s.mu.Unlock()

	if !ok {
		return Challenge{}, yerrors.New(yerrors.CodeUnauthorized, "WebAuthn challenge is invalid or already consumed")
	}
	now := s.now()
	if !now.Before(ch.ExpiresAt) {
		return Challenge{}, yerrors.New(yerrors.CodeUnauthorized, "WebAuthn challenge has expired")
	}
	if ch.Kind != kind {
		return Challenge{}, yerrors.New(yerrors.CodeUnauthorized, "WebAuthn challenge kind mismatch")
	}
	if !strings.EqualFold(ch.RPID, strings.TrimSpace(rpID)) {
		return Challenge{}, yerrors.New(yerrors.CodeUnauthorized, "WebAuthn RP ID mismatch")
	}
	originOK := false
	for _, allowed := range ch.ApprovedOrigins {
		if strings.EqualFold(allowed, strings.TrimSpace(origin)) {
			originOK = true
			break
		}
	}
	if !originOK {
		return Challenge{}, yerrors.New(yerrors.CodeUnauthorized, "WebAuthn origin is not approved")
	}
	return ch, nil
}

// PasskeyMetadata is the safe public description of a user's registered passkey.
// Raw public keys and internal numeric IDs are never exposed.
type PasskeyMetadata struct {
	PasskeyID       string
	UserID          string
	Label           string
	Status          Status
	AttestationType string
	CreatedAt       time.Time
	LastUsedAt      *time.Time
	DisabledAt      *time.Time
}

// PasskeyRegistrationInput carries verified WebAuthn credential registration data.
type PasskeyRegistrationInput struct {
	ChallengeID     string
	RPID            string
	Origin          string
	CredentialID    []byte
	PublicKey       []byte
	AttestationType string
	SignCount       uint32
	Label           string
}

// PasskeyAssertionInput carries verified WebAuthn assertion response data.
type PasskeyAssertionInput struct {
	ChallengeID  string
	RPID         string
	Origin       string
	CredentialID []byte
	SignCount    uint32
	Verify       func(storedPublicKey []byte, challenge string) error
}
