package auth

import (
	"context"
	"database/sql"
	stderrors "errors"
	"strings"
	"time"

	"github.com/BrandonYaniz/yframework/config"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/logging"
	"github.com/BrandonYaniz/yframework/transaction"
)

// Service coordinates durable identity, passkeys, browser sessions, opaque bearer tokens,
// client applications, installations, and append-only security audit events against MariaDB.
type Service struct {
	db             *sql.DB
	cfg            config.AuthConfig
	publicOrigin   string
	logger         logging.Logger
	challenges     *ChallengeStore
	now            func() time.Time
	usageThrottle  time.Duration
}

// ServiceOptions configures the auth Service.
type ServiceOptions struct {
	DB            *sql.DB
	AuthConfig    config.AuthConfig
	PublicOrigin  string
	Logger        logging.Logger
	ChallengeTTL  time.Duration
	UsageThrottle time.Duration
	Now           func() time.Time
}

// NewService constructs a MariaDB-backed auth Service.
func NewService(opts ServiceOptions) (*Service, error) {
	if opts.DB == nil {
		return nil, yerrors.New(yerrors.CodeDatabase, "auth service requires a database pool")
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	throttle := opts.UsageThrottle
	if throttle <= 0 {
		throttle = time.Minute
	}
	return &Service{
		db:            opts.DB,
		cfg:           opts.AuthConfig,
		publicOrigin:  opts.PublicOrigin,
		logger:        opts.Logger,
		challenges:    NewChallengeStore(opts.ChallengeTTL, nowFn),
		now:           nowFn,
		usageThrottle: throttle,
	}, nil
}

func (s *Service) approvedOrigins() []string {
	if len(s.cfg.ApprovedOrigins) > 0 {
		return s.cfg.ApprovedOrigins
	}
	if s.publicOrigin != "" {
		return []string{s.publicOrigin}
	}
	return nil
}

// CreateUser creates a minimal framework user identity (no profile data).
func (s *Service) CreateUser(ctx context.Context) (UserIdentity, error) {
	userID := NewPublicID()
	now := s.now()
	err := transaction.Run(ctx, s.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(txCtx,
			`INSERT INTO framework_users (user_id, status, authorization_revision, created_at) VALUES (?, 'active', 1, ?)`,
			userID, now,
		); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed creating framework user")
		}
		actorType, actorID := actorFromCtx(txCtx)
		_, err := WriteSecurityEvent(txCtx, tx, SecurityEvent{
			EventName:   "user.created",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "user",
			SubjectID:   userID,
			Result:      "success",
		})
		return err
	})
	if err != nil {
		return UserIdentity{}, err
	}
	return UserIdentity{
		UserID:       userID,
		Status:       StatusActive,
		AuthRevision: 1,
	}, nil
}

// DisableUser tombstones a user identity, increments authorization_revision, and
// revokes all active sessions and personal tokens transactionally.
func (s *Service) DisableUser(ctx context.Context, userID string) error {
	now := s.now()
	return transaction.Run(ctx, s.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		internalID, err := lookupUserInternalID(txCtx, tx, userID)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx,
			`UPDATE framework_users SET status = 'disabled', disabled_at = ?, authorization_revision = authorization_revision + 1 WHERE id = ?`,
			now, internalID,
		); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed disabling user")
		}
		if _, err := tx.ExecContext(txCtx, `UPDATE framework_user_sessions SET revoked_at = ? WHERE user_internal_id = ? AND revoked_at IS NULL`, now, internalID); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed revoking user sessions")
		}
		if _, err := tx.ExecContext(txCtx, `UPDATE framework_user_tokens SET revoked_at = ? WHERE user_internal_id = ? AND revoked_at IS NULL`, now, internalID); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed revoking user tokens")
		}
		actorType, actorID := actorFromCtx(txCtx)
		_, err = WriteSecurityEvent(txCtx, tx, SecurityEvent{
			EventName:   "user.disabled",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "user",
			SubjectID:   userID,
			Result:      "success",
		})
		return err
	})
}

// BeginPasskeyRegistration issues a one-time WebAuthn registration challenge.
// If the user already has at least one active passkey, adding another passkey
// requires an authenticated session with recent passkey authentication.
func (s *Service) BeginPasskeyRegistration(ctx context.Context, userID string) (Challenge, error) {
	activeCount, err := s.countActivePasskeys(ctx, userID)
	if err != nil {
		return Challenge{}, err
	}
	if activeCount > 0 {
		if err := s.requireRecentUserAuth(ctx, userID); err != nil {
			return Challenge{}, err
		}
	}
	return s.challenges.Issue(CeremonyRegister, userID, s.cfg.WebAuthnRPID, s.approvedOrigins())
}

// CompletePasskeyRegistration validates and consumes the one-time challenge and persists
// the passkey credential bound to userID (UUID user handle).
func (s *Service) CompletePasskeyRegistration(ctx context.Context, userID string, in PasskeyRegistrationInput) (PasskeyMetadata, error) {
	if len(in.CredentialID) == 0 || len(in.PublicKey) == 0 {
		return PasskeyMetadata{}, yerrors.New(yerrors.CodeInvalidInput, "passkey credential_id and public_key are required")
	}
	ch, err := s.challenges.Consume(in.ChallengeID, CeremonyRegister, in.RPID, in.Origin)
	if err != nil {
		return PasskeyMetadata{}, err
	}
	if ch.UserID != userID {
		return PasskeyMetadata{}, yerrors.New(yerrors.CodeUnauthorized, "passkey challenge user mismatch")
	}

	passkeyID := NewPublicID()
	now := s.now()
	err = transaction.Run(ctx, s.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		internalID, status, err := lookupUserForUpdate(txCtx, tx, userID)
		if err != nil {
			return err
		}
		if status != StatusActive {
			return yerrors.New(yerrors.CodeForbidden, "cannot register passkey for disabled user")
		}
		var activeCount int
		if err := tx.QueryRowContext(txCtx, `SELECT COUNT(*) FROM framework_passkeys WHERE user_internal_id = ? AND status = 'active' FOR UPDATE`, internalID).Scan(&activeCount); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed counting active passkeys")
		}
		if activeCount > 0 {
			if err := s.requireRecentUserAuth(txCtx, userID); err != nil {
				return err
			}
		}

		_, err = tx.ExecContext(txCtx,
			`INSERT INTO framework_passkeys (passkey_id, user_internal_id, credential_id, public_key, attestation_type, label, status, sign_count, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, 'active', ?, ?)`,
			passkeyID, internalID, in.CredentialID, in.PublicKey, in.AttestationType, nullableString(in.Label), in.SignCount, now,
		)
		if err != nil {
			return yerrors.Wrap(err, yerrors.CodeConflict, "failed storing passkey credential")
		}
		actorType, actorID := actorFromCtx(txCtx)
		_, err = WriteSecurityEvent(txCtx, tx, SecurityEvent{
			EventName:   "passkey.registered",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "passkey",
			SubjectID:   passkeyID,
			Result:      "success",
			Metadata:    map[string]any{"user_id": userID, "label": in.Label},
		})
		return err
	})
	if err != nil {
		return PasskeyMetadata{}, err
	}
	return PasskeyMetadata{
		PasskeyID:       passkeyID,
		UserID:          userID,
		Label:           in.Label,
		Status:          StatusActive,
		AttestationType: in.AttestationType,
		CreatedAt:       now,
	}, nil
}

// DisablePasskey disables a user's passkey after enforcing recent passkey authentication
// and transactionally guaranteeing the user's final usable passkey cannot be disabled.
func (s *Service) DisablePasskey(ctx context.Context, userID, passkeyID string) error {
	if err := s.requireRecentUserAuth(ctx, userID); err != nil {
		return err
	}
	now := s.now()
	return transaction.Run(ctx, s.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		internalID, err := lookupUserInternalID(txCtx, tx, userID)
		if err != nil {
			return err
		}

		// Lock all active passkey rows for this user to enforce the final-passkey invariant atomically.
		rows, err := tx.QueryContext(txCtx,
			`SELECT passkey_id FROM framework_passkeys WHERE user_internal_id = ? AND status = 'active' FOR UPDATE`,
			internalID,
		)
		if err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed locking user passkeys")
		}
		var activeIDs []string
		found := false
		for rows.Next() {
			var pid string
			if err := rows.Scan(&pid); err != nil {
				_ = rows.Close()
				return yerrors.Wrap(err, yerrors.CodeDatabase, "failed scanning passkey row")
			}
			activeIDs = append(activeIDs, pid)
			if pid == passkeyID {
				found = true
			}
		}
		_ = rows.Close()
		if !found {
			return yerrors.New(yerrors.CodeNotFound, "active passkey not found")
		}
		if len(activeIDs) <= 1 {
			return yerrors.New(yerrors.CodeConflict, "cannot remove or disable the final usable passkey")
		}

		if _, err := tx.ExecContext(txCtx,
			`UPDATE framework_passkeys SET status = 'disabled', disabled_at = ? WHERE passkey_id = ? AND user_internal_id = ?`,
			now, passkeyID, internalID,
		); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed disabling passkey")
		}
		actorType, actorID := actorFromCtx(txCtx)
		_, err = WriteSecurityEvent(txCtx, tx, SecurityEvent{
			EventName:   "passkey.disabled",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "passkey",
			SubjectID:   passkeyID,
			Result:      "success",
			Metadata:    map[string]any{"user_id": userID},
		})
		return err
	})
}

// BeginPasskeyAuthentication issues a one-time WebAuthn authentication challenge.
func (s *Service) BeginPasskeyAuthentication(ctx context.Context) (Challenge, error) {
	return s.challenges.Issue(CeremonyAuthenticate, "", s.cfg.WebAuthnRPID, s.approvedOrigins())
}

// CompletePasskeyAuthentication verifies the one-time challenge, authenticator signature
// callback, sign count progression, and issues a fresh browser session.
func (s *Service) CompletePasskeyAuthentication(ctx context.Context, in PasskeyAssertionInput) (UserIdentity, IssuedToken, error) {
	if len(in.CredentialID) == 0 {
		return UserIdentity{}, IssuedToken{}, yerrors.New(yerrors.CodeUnauthorized, "credential_id is required")
	}
	ch, err := s.challenges.Consume(in.ChallengeID, CeremonyAuthenticate, in.RPID, in.Origin)
	if err != nil {
		return UserIdentity{}, IssuedToken{}, err
	}

	var (
		passkeyInternalID uint64
		passkeyPublicID   string
		userInternalID    uint64
		userPublicID      string
		userStatus        string
		authRev           uint64
		storedPublicKey   []byte
		storedSignCount   uint32
		passkeyStatus     string
	)
	const q = `
SELECT p.id, p.passkey_id, p.user_internal_id, u.user_id, u.status, u.authorization_revision, p.public_key, p.sign_count, p.status
FROM framework_passkeys p
JOIN framework_users u ON u.id = p.user_internal_id
WHERE p.credential_id = ?`
	if err := s.db.QueryRowContext(ctx, q, in.CredentialID).Scan(
		&passkeyInternalID, &passkeyPublicID, &userInternalID, &userPublicID, &userStatus, &authRev, &storedPublicKey, &storedSignCount, &passkeyStatus,
	); err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return UserIdentity{}, IssuedToken{}, yerrors.New(yerrors.CodeUnauthorized, "passkey authentication failed")
		}
		return UserIdentity{}, IssuedToken{}, yerrors.Wrap(err, yerrors.CodeDatabase, "failed looking up passkey")
	}
	if passkeyStatus != string(StatusActive) || userStatus != string(StatusActive) {
		return UserIdentity{}, IssuedToken{}, yerrors.New(yerrors.CodeUnauthorized, "passkey or user is disabled")
	}
	if in.Verify != nil {
		if err := in.Verify(storedPublicKey, ch.Challenge); err != nil {
			return UserIdentity{}, IssuedToken{}, yerrors.Wrap(err, yerrors.CodeUnauthorized, "passkey assertion signature invalid")
		}
	}
	// If either sign count is non-zero, enforce monotonic progression against cloned authenticators.
	if (storedSignCount > 0 || in.SignCount > 0) && in.SignCount <= storedSignCount {
		_, _ = WriteSecurityEvent(ctx, s.db, SecurityEvent{
			EventName:   "passkey.sign_count_regression",
			ActorType:   ActorUser,
			ActorID:     userPublicID,
			SubjectType: "passkey",
			SubjectID:   passkeyPublicID,
			Result:      "denied",
		})
		return UserIdentity{}, IssuedToken{}, yerrors.New(yerrors.CodeUnauthorized, "passkey sign count regression detected")
	}

	now := s.now()
	if in.SignCount > storedSignCount {
		_, _ = s.db.ExecContext(ctx, `UPDATE framework_passkeys SET sign_count = ?, last_used_at = ? WHERE id = ?`, in.SignCount, now, passkeyInternalID)
	} else {
		_, _ = s.db.ExecContext(ctx, `UPDATE framework_passkeys SET last_used_at = ? WHERE id = ?`, now, passkeyInternalID)
	}

	return s.createSessionForInternalUser(ctx, userInternalID, userPublicID, authRev, "", "")
}

// CreateSession creates a fresh browser session for an active user (e.g. after passkey login).
func (s *Service) CreateSession(ctx context.Context, userID string) (UserIdentity, IssuedToken, error) {
	var internalID uint64
	var status string
	var authRev uint64
	if err := s.db.QueryRowContext(ctx, `SELECT id, status, authorization_revision FROM framework_users WHERE user_id = ?`, userID).
		Scan(&internalID, &status, &authRev); err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return UserIdentity{}, IssuedToken{}, yerrors.New(yerrors.CodeNotFound, "user not found")
		}
		return UserIdentity{}, IssuedToken{}, yerrors.Wrap(err, yerrors.CodeDatabase, "failed looking up user")
	}
	if status != string(StatusActive) {
		return UserIdentity{}, IssuedToken{}, yerrors.New(yerrors.CodeForbidden, "user is disabled")
	}
	return s.createSessionForInternalUser(ctx, internalID, userID, authRev, "", "")
}

func (s *Service) createSessionForInternalUser(ctx context.Context, userInternalID uint64, userID string, authRev uint64, familyID, rotatedFrom string) (UserIdentity, IssuedToken, error) {
	rawToken, prefix, hashHex, err := GenerateOpaqueToken(TokenPrefixSession)
	if err != nil {
		return UserIdentity{}, IssuedToken{}, err
	}
	sessionID := NewPublicID()
	if familyID == "" {
		familyID = NewPublicID()
	}
	now := s.now()
	lifetime := s.cfg.SessionLifetime.Duration
	if lifetime <= 0 {
		lifetime = 7 * 24 * time.Hour
	}
	idle := s.cfg.SessionIdleTimeout.Duration
	expiresAt := now.Add(lifetime)
	var idleExpiresAt *time.Time
	if idle > 0 {
		t := now.Add(idle)
		if t.After(expiresAt) {
			t = expiresAt
		}
		idleExpiresAt = &t
	}

	err = transaction.Run(ctx, s.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(txCtx,
			`INSERT INTO framework_user_sessions
			 (session_id, user_internal_id, token_family_id, rotated_from_session_id, token_prefix, token_hash, created_at, last_seen_at, expires_at, idle_expires_at, recent_auth_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sessionID, userInternalID, familyID, nullableString(rotatedFrom), prefix, hashHex, now, now, expiresAt, idleExpiresAt, now,
		)
		if err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed creating browser session")
		}
		_, err = WriteSecurityEvent(txCtx, tx, SecurityEvent{
			EventName:   "session.created",
			ActorType:   ActorUser,
			ActorID:     userID,
			SubjectType: "session",
			SubjectID:   sessionID,
			Result:      "success",
		})
		return err
	})
	if err != nil {
		return UserIdentity{}, IssuedToken{}, err
	}

	expStr := expiresAt.Format(time.RFC3339)
	return UserIdentity{
			UserID:          userID,
			Status:          StatusActive,
			AuthMethod:      AuthMethodPasskeySession,
			AuthRevision:    authRev,
			AuthenticatedAt: now,
			RecentAuthAt:    now,
			SessionID:       sessionID,
		}, IssuedToken{
			TokenID:     sessionID,
			TokenPrefix: prefix,
			RawToken:    rawToken,
			ExpiresAt:   &expStr,
		}, nil
}

// RotateSession issues a new opaque session token in the same token family and revokes
// the predecessor. Subsequent use of the predecessor triggers replay detection and revokes
// the entire session family.
func (s *Service) RotateSession(ctx context.Context, currentRawToken string) (UserIdentity, IssuedToken, error) {
	hashHex := HashToken(currentRawToken)
	now := s.now()

	var (
		sessInternalID uint64
		sessionID      string
		userInternalID uint64
		userID         string
		userStatus     string
		authRev        uint64
		familyID       string
		expiresAt      time.Time
		idleExpiresAt  sql.NullTime
		recentAuthAt   time.Time
		revokedAt      sql.NullTime
		replacedBy     sql.NullString
	)
	const q = `
SELECT s.id, s.session_id, s.user_internal_id, u.user_id, u.status, u.authorization_revision,
       s.token_family_id, s.expires_at, s.idle_expires_at, s.recent_auth_at, s.revoked_at, s.replaced_by_session_id
FROM framework_user_sessions s
JOIN framework_users u ON u.id = s.user_internal_id
WHERE s.token_hash = ?`
	if err := s.db.QueryRowContext(ctx, q, hashHex).Scan(
		&sessInternalID, &sessionID, &userInternalID, &userID, &userStatus, &authRev,
		&familyID, &expiresAt, &idleExpiresAt, &recentAuthAt, &revokedAt, &replacedBy,
	); err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return UserIdentity{}, IssuedToken{}, yerrors.New(yerrors.CodeUnauthorized, "invalid session token")
		}
		return UserIdentity{}, IssuedToken{}, yerrors.Wrap(err, yerrors.CodeDatabase, "failed looking up session")
	}

	if replacedBy.Valid || revokedAt.Valid {
		s.revokeSessionFamilyOnReplay(ctx, familyID, userID, sessionID)
		return UserIdentity{}, IssuedToken{}, yerrors.New(yerrors.CodeUnauthorized, "session token replay detected; session family revoked")
	}
	if userStatus != string(StatusActive) || !now.Before(expiresAt) || (idleExpiresAt.Valid && !now.Before(idleExpiresAt.Time)) {
		return UserIdentity{}, IssuedToken{}, yerrors.New(yerrors.CodeUnauthorized, "session has expired or user is disabled")
	}

	rawToken, prefix, newHashHex, err := GenerateOpaqueToken(TokenPrefixSession)
	if err != nil {
		return UserIdentity{}, IssuedToken{}, err
	}
	newSessionID := NewPublicID()
	var newIdle *time.Time
	if s.cfg.SessionIdleTimeout.Duration > 0 {
		t := now.Add(s.cfg.SessionIdleTimeout.Duration)
		if t.After(expiresAt) {
			t = expiresAt
		}
		newIdle = &t
	}

	err = transaction.Run(ctx, s.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(txCtx,
			`INSERT INTO framework_user_sessions
			 (session_id, user_internal_id, token_family_id, rotated_from_session_id, token_prefix, token_hash, created_at, last_seen_at, expires_at, idle_expires_at, recent_auth_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			newSessionID, userInternalID, familyID, sessionID, prefix, newHashHex, now, now, expiresAt, newIdle, recentAuthAt,
		); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed inserting rotated session")
		}
		if _, err := tx.ExecContext(txCtx,
			`UPDATE framework_user_sessions SET revoked_at = ?, replaced_by_session_id = ? WHERE id = ?`,
			now, newSessionID, sessInternalID,
		); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed marking predecessor session rotated")
		}
		_, err := WriteSecurityEvent(txCtx, tx, SecurityEvent{
			EventName:   "session.rotated",
			ActorType:   ActorUser,
			ActorID:     userID,
			SubjectType: "session",
			SubjectID:   newSessionID,
			Result:      "success",
			Metadata:    map[string]any{"previous_session_id": sessionID},
		})
		return err
	})
	if err != nil {
		return UserIdentity{}, IssuedToken{}, err
	}

	expStr := expiresAt.Format(time.RFC3339)
	return UserIdentity{
			UserID:          userID,
			Status:          StatusActive,
			AuthMethod:      AuthMethodPasskeySession,
			AuthRevision:    authRev,
			AuthenticatedAt: now,
			RecentAuthAt:    recentAuthAt,
			SessionID:       newSessionID,
		}, IssuedToken{
			TokenID:     newSessionID,
			TokenPrefix: prefix,
			RawToken:    rawToken,
			ExpiresAt:   &expStr,
		}, nil
}

// AuthenticateSession validates an opaque session token, detects rotated-token replay
// (revoking the entire token family), and returns the UserIdentity.
func (s *Service) AuthenticateSession(ctx context.Context, rawToken string) (*UserIdentity, error) {
	if strings.TrimSpace(rawToken) == "" {
		return nil, yerrors.New(yerrors.CodeUnauthorized, "missing session token")
	}
	hashHex := HashToken(rawToken)
	now := s.now()

	var (
		sessInternalID uint64
		sessionID      string
		userID         string
		userStatus     string
		authRev        uint64
		familyID       string
		createdAt      time.Time
		lastSeenAt     time.Time
		expiresAt      time.Time
		idleExpiresAt  sql.NullTime
		recentAuthAt   time.Time
		revokedAt      sql.NullTime
		replacedBy     sql.NullString
	)
	const q = `
SELECT s.id, s.session_id, u.user_id, u.status, u.authorization_revision,
       s.token_family_id, s.created_at, s.last_seen_at, s.expires_at, s.idle_expires_at, s.recent_auth_at, s.revoked_at, s.replaced_by_session_id
FROM framework_user_sessions s
JOIN framework_users u ON u.id = s.user_internal_id
WHERE s.token_hash = ?`
	if err := s.db.QueryRowContext(ctx, q, hashHex).Scan(
		&sessInternalID, &sessionID, &userID, &userStatus, &authRev,
		&familyID, &createdAt, &lastSeenAt, &expiresAt, &idleExpiresAt, &recentAuthAt, &revokedAt, &replacedBy,
	); err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return nil, yerrors.New(yerrors.CodeUnauthorized, "invalid session token")
		}
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed authenticating session")
	}

	if replacedBy.Valid {
		// Predecessor reuse after rotation is strong replay evidence -> revoke entire family!
		s.revokeSessionFamilyOnReplay(ctx, familyID, userID, sessionID)
		return nil, yerrors.New(yerrors.CodeUnauthorized, "session replay detected")
	}
	if revokedAt.Valid || userStatus != string(StatusActive) || !now.Before(expiresAt) || (idleExpiresAt.Valid && !now.Before(idleExpiresAt.Time)) {
		return nil, yerrors.New(yerrors.CodeUnauthorized, "session is expired or revoked")
	}

	// Throttled last_seen_at + sliding idle expiry update to avoid write-per-request overhead.
	if now.Sub(lastSeenAt) >= s.usageThrottle {
		var newIdle *time.Time
		if s.cfg.SessionIdleTimeout.Duration > 0 {
			t := now.Add(s.cfg.SessionIdleTimeout.Duration)
			if t.After(expiresAt) {
				t = expiresAt
			}
			newIdle = &t
		}
		_, _ = s.db.ExecContext(ctx, `UPDATE framework_user_sessions SET last_seen_at = ?, idle_expires_at = ? WHERE id = ?`, now, newIdle, sessInternalID)
	}

	return &UserIdentity{
		UserID:          userID,
		Status:          StatusActive,
		AuthMethod:      AuthMethodPasskeySession,
		AuthRevision:    authRev,
		AuthenticatedAt: createdAt,
		RecentAuthAt:    recentAuthAt,
		SessionID:       sessionID,
	}, nil
}

func (s *Service) revokeSessionFamilyOnReplay(ctx context.Context, familyID, userID, replayedSessionID string) {
	now := s.now()
	_, _ = s.db.ExecContext(ctx, `UPDATE framework_user_sessions SET revoked_at = ? WHERE token_family_id = ? AND revoked_at IS NULL`, now, familyID)
	_, _ = WriteSecurityEvent(ctx, s.db, SecurityEvent{
		EventName:   "session.replay_detected",
		ActorType:   ActorUser,
		ActorID:     userID,
		SubjectType: "session_family",
		SubjectID:   familyID,
		Result:      "revoked",
		Metadata:    map[string]any{"replayed_session_id": replayedSessionID},
	})
	if s.logger != nil {
		s.logger.Warn(ctx, "session.replay_detected", "rotated session predecessor reused; revoked session family",
			logging.String("user_id", userID),
			logging.String("session_id", replayedSessionID),
		)
	}
}

// RevokeSession revokes a single browser session by its public session ID.
func (s *Service) RevokeSession(ctx context.Context, sessionID string) error {
	now := s.now()
	return transaction.Run(ctx, s.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(txCtx, `UPDATE framework_user_sessions SET revoked_at = ? WHERE session_id = ? AND revoked_at IS NULL`, now, sessionID)
		if err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed revoking session")
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return yerrors.New(yerrors.CodeNotFound, "active session not found")
		}
		actorType, actorID := actorFromCtx(txCtx)
		_, err = WriteSecurityEvent(txCtx, tx, SecurityEvent{
			EventName:   "session.revoked",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "session",
			SubjectID:   sessionID,
			Result:      "success",
		})
		return err
	})
}

// CreateUserToken issues a personal opaque bearer API token for userID (hash stored only).
func (s *Service) CreateUserToken(ctx context.Context, userID, name string, expiresAt *time.Time) (IssuedToken, error) {
	if strings.TrimSpace(name) == "" {
		return IssuedToken{}, yerrors.New(yerrors.CodeInvalidInput, "token name is required")
	}
	rawToken, prefix, hashHex, err := GenerateOpaqueToken(TokenPrefixUser)
	if err != nil {
		return IssuedToken{}, err
	}
	tokenID := NewPublicID()
	now := s.now()

	err = transaction.Run(ctx, s.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		internalID, status, err := lookupUserForUpdate(txCtx, tx, userID)
		if err != nil {
			return err
		}
		if status != StatusActive {
			return yerrors.New(yerrors.CodeForbidden, "cannot issue token for disabled user")
		}
		if _, err := tx.ExecContext(txCtx,
			`INSERT INTO framework_user_tokens (token_id, user_internal_id, name, token_prefix, token_hash, created_at, expires_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			tokenID, internalID, name, prefix, hashHex, now, expiresAt,
		); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed creating user token")
		}
		actorType, actorID := actorFromCtx(txCtx)
		_, err = WriteSecurityEvent(txCtx, tx, SecurityEvent{
			EventName:   "user_token.created",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "user_token",
			SubjectID:   tokenID,
			Result:      "success",
			Metadata:    map[string]any{"user_id": userID, "name": name},
		})
		return err
	})
	if err != nil {
		return IssuedToken{}, err
	}

	var expStr *string
	if expiresAt != nil {
		s := expiresAt.UTC().Format(time.RFC3339)
		expStr = &s
	}
	return IssuedToken{
		TokenID:     tokenID,
		TokenPrefix: prefix,
		RawToken:    rawToken,
		ExpiresAt:   expStr,
	}, nil
}

// AuthenticateUserToken validates a personal bearer token against its stored SHA-256 verifier.
func (s *Service) AuthenticateUserToken(ctx context.Context, rawToken string) (*UserIdentity, error) {
	if strings.TrimSpace(rawToken) == "" {
		return nil, yerrors.New(yerrors.CodeUnauthorized, "missing bearer token")
	}
	hashHex := HashToken(rawToken)
	now := s.now()

	var (
		tokInternalID uint64
		tokenID       string
		userID        string
		userStatus    string
		authRev       uint64
		createdAt     time.Time
		lastUsedAt    sql.NullTime
		expiresAt     sql.NullTime
		revokedAt     sql.NullTime
	)
	const q = `
SELECT t.id, t.token_id, u.user_id, u.status, u.authorization_revision, t.created_at, t.last_used_at, t.expires_at, t.revoked_at
FROM framework_user_tokens t
JOIN framework_users u ON u.id = t.user_internal_id
WHERE t.token_hash = ?`
	if err := s.db.QueryRowContext(ctx, q, hashHex).Scan(
		&tokInternalID, &tokenID, &userID, &userStatus, &authRev, &createdAt, &lastUsedAt, &expiresAt, &revokedAt,
	); err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return nil, yerrors.New(yerrors.CodeUnauthorized, "invalid bearer token")
		}
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed authenticating bearer token")
	}
	if revokedAt.Valid || userStatus != string(StatusActive) || (expiresAt.Valid && !now.Before(expiresAt.Time)) {
		return nil, yerrors.New(yerrors.CodeUnauthorized, "bearer token is expired or revoked")
	}
	if !lastUsedAt.Valid || now.Sub(lastUsedAt.Time) >= s.usageThrottle {
		_, _ = s.db.ExecContext(ctx, `UPDATE framework_user_tokens SET last_used_at = ? WHERE id = ?`, now, tokInternalID)
	}
	return &UserIdentity{
		UserID:          userID,
		Status:          StatusActive,
		AuthMethod:      AuthMethodPersonalToken,
		AuthRevision:    authRev,
		AuthenticatedAt: createdAt,
		TokenID:         tokenID,
	}, nil
}

// RevokeUserToken revokes a personal bearer token by its public token ID.
func (s *Service) RevokeUserToken(ctx context.Context, tokenID string) error {
	now := s.now()
	return transaction.Run(ctx, s.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(txCtx, `UPDATE framework_user_tokens SET revoked_at = ? WHERE token_id = ? AND revoked_at IS NULL`, now, tokenID)
		if err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed revoking user token")
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return yerrors.New(yerrors.CodeNotFound, "active user token not found")
		}
		actorType, actorID := actorFromCtx(txCtx)
		_, err = WriteSecurityEvent(txCtx, tx, SecurityEvent{
			EventName:   "user_token.revoked",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "user_token",
			SubjectID:   tokenID,
			Result:      "success",
		})
		return err
	})
}

// CreateApplication registers a client application principal (distinct from host application.Application).
func (s *Service) CreateApplication(ctx context.Context, name, label string) (ClientIdentity, error) {
	if strings.TrimSpace(name) == "" {
		return ClientIdentity{}, yerrors.New(yerrors.CodeInvalidInput, "application principal name is required")
	}
	if strings.TrimSpace(label) == "" {
		label = name
	}
	appID := NewPublicID()
	now := s.now()
	err := transaction.Run(ctx, s.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(txCtx,
			`INSERT INTO framework_applications (application_id, name, label, status, authorization_revision, created_at)
			 VALUES (?, ?, ?, 'active', 1, ?)`,
			appID, name, label, now,
		); err != nil {
			return yerrors.Wrap(err, yerrors.CodeConflict, "failed creating registered application")
		}
		actorType, actorID := actorFromCtx(txCtx)
		_, err := WriteSecurityEvent(txCtx, tx, SecurityEvent{
			EventName:   "application.created",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "application",
			SubjectID:   appID,
			Result:      "success",
			Metadata:    map[string]any{"name": name},
		})
		return err
	})
	if err != nil {
		return ClientIdentity{}, err
	}
	return ClientIdentity{
		ApplicationID: appID,
		Name:          name,
		Label:         label,
		Status:        StatusActive,
		AuthRevision:  1,
	}, nil
}

// CreateApplicationToken issues an expiring opaque bearer token for a registered application principal.
func (s *Service) CreateApplicationToken(ctx context.Context, applicationID, name, generation string, expiresAt time.Time) (IssuedToken, error) {
	if strings.TrimSpace(name) == "" {
		return IssuedToken{}, yerrors.New(yerrors.CodeInvalidInput, "application token name is required")
	}
	if !expiresAt.After(s.now()) {
		return IssuedToken{}, yerrors.New(yerrors.CodeInvalidInput, "application tokens must have a future expiration time")
	}
	rawToken, prefix, hashHex, err := GenerateOpaqueToken(TokenPrefixApplication)
	if err != nil {
		return IssuedToken{}, err
	}
	tokenID := NewPublicID()
	now := s.now()

	err = transaction.Run(ctx, s.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		var internalID uint64
		var status string
		if err := tx.QueryRowContext(txCtx, `SELECT id, status FROM framework_applications WHERE application_id = ?`, applicationID).
			Scan(&internalID, &status); err != nil {
			if stderrors.Is(err, sql.ErrNoRows) {
				return yerrors.New(yerrors.CodeNotFound, "registered application not found")
			}
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed looking up registered application")
		}
		if status != string(StatusActive) {
			return yerrors.New(yerrors.CodeForbidden, "cannot issue token for disabled application")
		}
		if _, err := tx.ExecContext(txCtx,
			`INSERT INTO framework_application_tokens (token_id, application_internal_id, name, token_prefix, token_hash, generation, created_at, expires_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			tokenID, internalID, name, prefix, hashHex, nullableString(generation), now, expiresAt.UTC(),
		); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed creating application token")
		}
		actorType, actorID := actorFromCtx(txCtx)
		_, err := WriteSecurityEvent(txCtx, tx, SecurityEvent{
			EventName:   "application_token.created",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "application_token",
			SubjectID:   tokenID,
			Result:      "success",
			Metadata:    map[string]any{"application_id": applicationID, "generation": generation},
		})
		return err
	})
	if err != nil {
		return IssuedToken{}, err
	}

	expStr := expiresAt.UTC().Format(time.RFC3339)
	return IssuedToken{
		TokenID:     tokenID,
		TokenPrefix: prefix,
		RawToken:    rawToken,
		ExpiresAt:   &expStr,
	}, nil
}

// AuthenticateApplicationToken validates an opaque application bearer token.
func (s *Service) AuthenticateApplicationToken(ctx context.Context, rawToken string) (*ClientIdentity, error) {
	if strings.TrimSpace(rawToken) == "" {
		return nil, yerrors.New(yerrors.CodeUnauthorized, "missing application token")
	}
	hashHex := HashToken(rawToken)
	now := s.now()

	var (
		tokInternalID uint64
		tokenID       string
		appID         string
		appName       string
		appLabel      string
		appStatus     string
		authRev       uint64
		lastUsedAt    sql.NullTime
		expiresAt     time.Time
		revokedAt     sql.NullTime
	)
	const q = `
SELECT t.id, t.token_id, a.application_id, a.name, a.label, a.status, a.authorization_revision, t.last_used_at, t.expires_at, t.revoked_at
FROM framework_application_tokens t
JOIN framework_applications a ON a.id = t.application_internal_id
WHERE t.token_hash = ?`
	if err := s.db.QueryRowContext(ctx, q, hashHex).Scan(
		&tokInternalID, &tokenID, &appID, &appName, &appLabel, &appStatus, &authRev, &lastUsedAt, &expiresAt, &revokedAt,
	); err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return nil, yerrors.New(yerrors.CodeUnauthorized, "invalid application token")
		}
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed authenticating application token")
	}
	if revokedAt.Valid || appStatus != string(StatusActive) || !now.Before(expiresAt) {
		return nil, yerrors.New(yerrors.CodeUnauthorized, "application token is expired or revoked")
	}
	if !lastUsedAt.Valid || now.Sub(lastUsedAt.Time) >= s.usageThrottle {
		_, _ = s.db.ExecContext(ctx, `UPDATE framework_application_tokens SET last_used_at = ? WHERE id = ?`, now, tokInternalID)
	}
	return &ClientIdentity{
		ApplicationID: appID,
		Name:          appName,
		Label:         appLabel,
		Status:        StatusActive,
		AuthRevision:  authRev,
		TokenID:       tokenID,
	}, nil
}

// RegisterInstallation creates a random non-fingerprinted installation identity bound
// to applicationID and issues its initial expiring opaque installation token.
func (s *Service) RegisterInstallation(ctx context.Context, applicationID, name, generation string, expiresAt time.Time) (InstallationIdentity, IssuedToken, error) {
	if !expiresAt.After(s.now()) {
		return InstallationIdentity{}, IssuedToken{}, yerrors.New(yerrors.CodeInvalidInput, "installation tokens must have a future expiration time")
	}
	rawToken, prefix, hashHex, err := GenerateOpaqueToken(TokenPrefixInstallation)
	if err != nil {
		return InstallationIdentity{}, IssuedToken{}, err
	}
	installID := NewPublicID()
	tokenID := NewPublicID()
	now := s.now()

	err = transaction.Run(ctx, s.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		var appInternalID uint64
		var appStatus string
		if err := tx.QueryRowContext(txCtx, `SELECT id, status FROM framework_applications WHERE application_id = ?`, applicationID).
			Scan(&appInternalID, &appStatus); err != nil {
			if stderrors.Is(err, sql.ErrNoRows) {
				return yerrors.New(yerrors.CodeNotFound, "registered application not found")
			}
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed looking up registered application")
		}
		if appStatus != string(StatusActive) {
			return yerrors.New(yerrors.CodeForbidden, "cannot register installation for disabled application")
		}
		res, err := tx.ExecContext(txCtx,
			`INSERT INTO framework_installations (installation_id, application_internal_id, name, status, authorization_revision, created_at)
			 VALUES (?, ?, ?, 'active', 1, ?)`,
			installID, appInternalID, nullableString(name), now,
		)
		if err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed creating installation")
		}
		installInternalID, err := res.LastInsertId()
		if err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed reading installation insert ID")
		}
		if _, err := tx.ExecContext(txCtx,
			`INSERT INTO framework_installation_tokens (token_id, installation_internal_id, token_prefix, token_hash, generation, created_at, expires_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			tokenID, installInternalID, prefix, hashHex, nullableString(generation), now, expiresAt.UTC(),
		); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed creating installation token")
		}
		actorType, actorID := actorFromCtx(txCtx)
		_, err = WriteSecurityEvent(txCtx, tx, SecurityEvent{
			EventName:   "installation.registered",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "installation",
			SubjectID:   installID,
			Result:      "success",
			Metadata:    map[string]any{"application_id": applicationID},
		})
		return err
	})
	if err != nil {
		return InstallationIdentity{}, IssuedToken{}, err
	}

	expStr := expiresAt.UTC().Format(time.RFC3339)
	return InstallationIdentity{
			InstallationID: installID,
			ApplicationID:  applicationID,
			Name:           name,
			Status:         StatusActive,
			AuthRevision:   1,
			TokenID:        tokenID,
		}, IssuedToken{
			TokenID:     tokenID,
			TokenPrefix: prefix,
			RawToken:    rawToken,
			ExpiresAt:   &expStr,
		}, nil
}

// AuthenticateInstallationToken validates an opaque installation bearer token.
func (s *Service) AuthenticateInstallationToken(ctx context.Context, rawToken string) (*InstallationIdentity, error) {
	if strings.TrimSpace(rawToken) == "" {
		return nil, yerrors.New(yerrors.CodeUnauthorized, "missing installation token")
	}
	hashHex := HashToken(rawToken)
	now := s.now()

	var (
		tokInternalID uint64
		tokenID       string
		installID     string
		appID         string
		name          sql.NullString
		installStatus string
		appStatus     string
		authRev       uint64
		lastUsedAt    sql.NullTime
		expiresAt     time.Time
		revokedAt     sql.NullTime
	)
	const q = `
SELECT t.id, t.token_id, i.installation_id, a.application_id, i.name, i.status, a.status, i.authorization_revision, t.last_used_at, t.expires_at, t.revoked_at
FROM framework_installation_tokens t
JOIN framework_installations i ON i.id = t.installation_internal_id
JOIN framework_applications a ON a.id = i.application_internal_id
WHERE t.token_hash = ?`
	if err := s.db.QueryRowContext(ctx, q, hashHex).Scan(
		&tokInternalID, &tokenID, &installID, &appID, &name, &installStatus, &appStatus, &authRev, &lastUsedAt, &expiresAt, &revokedAt,
	); err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return nil, yerrors.New(yerrors.CodeUnauthorized, "invalid installation token")
		}
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed authenticating installation token")
	}
	if revokedAt.Valid || installStatus != string(StatusActive) || appStatus != string(StatusActive) || !now.Before(expiresAt) {
		return nil, yerrors.New(yerrors.CodeUnauthorized, "installation token is expired or revoked")
	}
	if !lastUsedAt.Valid || now.Sub(lastUsedAt.Time) >= s.usageThrottle {
		_, _ = s.db.ExecContext(ctx, `UPDATE framework_installation_tokens SET last_used_at = ? WHERE id = ?`, now, tokInternalID)
	}
	return &InstallationIdentity{
		InstallationID: installID,
		ApplicationID:  appID,
		Name:           name.String,
		Status:         StatusActive,
		AuthRevision:   authRev,
		TokenID:        tokenID,
	}, nil
}

func (s *Service) countActivePasskeys(ctx context.Context, userID string) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM framework_passkeys p JOIN framework_users u ON u.id = p.user_internal_id WHERE u.user_id = ? AND p.status = 'active'`,
		userID,
	).Scan(&count)
	if err != nil {
		return 0, yerrors.Wrap(err, yerrors.CodeDatabase, "failed counting active passkeys")
	}
	return count, nil
}

func (s *Service) requireRecentUserAuth(ctx context.Context, targetUserID string) error {
	id, ok := IdentityFromContext(ctx)
	if !ok || id.User == nil {
		return yerrors.New(yerrors.CodeUnauthorized, "authenticated session required")
	}
	if id.User.UserID != targetUserID {
		return yerrors.New(yerrors.CodeForbidden, "cannot manage another user's passkeys")
	}
	if id.User.AuthMethod != AuthMethodPasskeySession {
		return yerrors.New(yerrors.CodeForbidden, "passkey management requires an active browser passkey session")
	}
	window := s.cfg.RecentAuthWindow.Duration
	if window <= 0 {
		window = 10 * time.Minute
	}
	if !id.User.HasRecentAuth(s.now(), window) {
		return yerrors.New(yerrors.CodeForbidden, "recent passkey authentication is required for this operation")
	}
	return nil
}

func lookupUserInternalID(ctx context.Context, exec transaction.Executor, userID string) (uint64, error) {
	var id uint64
	if err := exec.QueryRowContext(ctx, `SELECT id FROM framework_users WHERE user_id = ?`, userID).Scan(&id); err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return 0, yerrors.New(yerrors.CodeNotFound, "user not found")
		}
		return 0, yerrors.Wrap(err, yerrors.CodeDatabase, "failed looking up user")
	}
	return id, nil
}

func lookupUserForUpdate(ctx context.Context, exec transaction.Executor, userID string) (uint64, Status, error) {
	var id uint64
	var status string
	if err := exec.QueryRowContext(ctx, `SELECT id, status FROM framework_users WHERE user_id = ? FOR UPDATE`, userID).Scan(&id, &status); err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return 0, "", yerrors.New(yerrors.CodeNotFound, "user not found")
		}
		return 0, "", yerrors.Wrap(err, yerrors.CodeDatabase, "failed locking user row")
	}
	return id, Status(status), nil
}

func actorFromCtx(ctx context.Context) (ActorType, string) {
	id, ok := IdentityFromContext(ctx)
	if !ok {
		return ActorSystem, ""
	}
	return id.PrimaryActor()
}
