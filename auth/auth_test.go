package auth_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/BrandonYaniz/yframework/auth"
	"github.com/BrandonYaniz/yframework/config"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/internal/testdb"
	"github.com/BrandonYaniz/yframework/migrations"
)

func setupAuthDB(t *testing.T, nowFn func() time.Time) (*auth.Service, context.Context) {
	t.Helper()
	_, db := testdb.RequireDatabase(t)
	ctx := context.Background()

	reg := migrations.NewRegistry()
	for _, m := range auth.Migrations() {
		if err := reg.Register(m); err != nil {
			t.Fatalf("register auth migration %s: %v", m.Name, err)
		}
	}
	if _, err := migrations.NewRunner(db, reg, migrations.RunnerOptions{}).Run(ctx, nil); err != nil {
		t.Fatalf("run auth migrations: %v", err)
	}

	authCfg := config.Defaults().Auth
	authCfg.WebAuthnRPID = "archivenine.com"
	authCfg.ApprovedOrigins = []string{"https://www.archivenine.com"}

	svc, err := auth.NewService(auth.ServiceOptions{
		DB:           db,
		AuthConfig:   authCfg,
		PublicOrigin: "https://www.archivenine.com",
		Now:          nowFn,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc, ctx
}

func TestPasskeyLifecycleFinalPasskeyGuardAndReplayRejection(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	svc, ctx := setupAuthDB(t, func() time.Time { return now })

	user, err := svc.CreateUser(ctx)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	// Register first passkey (initial enrollment requires no existing session).
	ch1, err := svc.BeginPasskeyRegistration(ctx, user.UserID)
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration 1: %v", err)
	}

	// Wrong origin must fail and consume challenge so replay also fails.
	_, err = svc.CompletePasskeyRegistration(ctx, user.UserID, auth.PasskeyRegistrationInput{
		ChallengeID:  ch1.ID,
		RPID:         "archivenine.com",
		Origin:       "https://evil.example",
		CredentialID: []byte("cred-1"),
		PublicKey:    []byte("pk-1"),
		Label:        "iCloud Keychain",
	})
	if !yerrors.IsCode(err, yerrors.CodeUnauthorized) {
		t.Fatalf("expected CodeUnauthorized for unapproved origin, got %v", err)
	}

	// Replaying the consumed challenge must fail even with valid origin.
	_, err = svc.CompletePasskeyRegistration(ctx, user.UserID, auth.PasskeyRegistrationInput{
		ChallengeID:  ch1.ID,
		RPID:         "archivenine.com",
		Origin:       "https://www.archivenine.com",
		CredentialID: []byte("cred-1"),
		PublicKey:    []byte("pk-1"),
	})
	if !yerrors.IsCode(err, yerrors.CodeUnauthorized) {
		t.Fatalf("expected CodeUnauthorized on challenge replay, got %v", err)
	}

	// Valid registration of passkey 1.
	ch1b, err := svc.BeginPasskeyRegistration(ctx, user.UserID)
	if err != nil {
		t.Fatal(err)
	}
	pk1, err := svc.CompletePasskeyRegistration(ctx, user.UserID, auth.PasskeyRegistrationInput{
		ChallengeID:  ch1b.ID,
		RPID:         "archivenine.com",
		Origin:       "https://www.archivenine.com",
		CredentialID: []byte("cred-1"),
		PublicKey:    []byte("pk-1"),
		SignCount:    1,
		Label:        "iCloud Keychain",
	})
	if err != nil {
		t.Fatalf("CompletePasskeyRegistration 1: %v", err)
	}

	// Authenticate with passkey 1 -> produces session with RecentAuthAt == now.
	authCh, err := svc.BeginPasskeyAuthentication(ctx)
	if err != nil {
		t.Fatal(err)
	}
	uid, sessTok, err := svc.CompletePasskeyAuthentication(ctx, auth.PasskeyAssertionInput{
		ChallengeID:  authCh.ID,
		RPID:         "archivenine.com",
		Origin:       "https://www.archivenine.com",
		CredentialID: []byte("cred-1"),
		SignCount:    2,
		Verify: func(storedPublicKey []byte, challenge string) error {
			if string(storedPublicKey) != "pk-1" || challenge != authCh.Challenge {
				t.Fatalf("unexpected verify inputs")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("CompletePasskeyAuthentication: %v", err)
	}
	if strings.Contains(sessTok.String(), sessTok.RawToken) {
		t.Fatalf("IssuedToken.String() leaked raw secret")
	}

	// Attempting to disable final usable passkey MUST fail transactionally!
	authedCtx := auth.WithIdentity(ctx, &auth.RequestIdentity{User: &uid})
	if err := svc.DisablePasskey(authedCtx, user.UserID, pk1.PasskeyID); !yerrors.IsCode(err, yerrors.CodeConflict) {
		t.Fatalf("expected CodeConflict preventing disabling final usable passkey, got %v", err)
	}

	// Register a second passkey while recently authenticated.
	ch2, err := svc.BeginPasskeyRegistration(authedCtx, user.UserID)
	if err != nil {
		t.Fatalf("BeginPasskeyRegistration 2: %v", err)
	}
	pk2, err := svc.CompletePasskeyRegistration(authedCtx, user.UserID, auth.PasskeyRegistrationInput{
		ChallengeID:  ch2.ID,
		RPID:         "archivenine.com",
		Origin:       "https://www.archivenine.com",
		CredentialID: []byte("cred-2"),
		PublicKey:    []byte("pk-2"),
		Label:        "YubiKey",
	})
	if err != nil {
		t.Fatalf("CompletePasskeyRegistration 2: %v", err)
	}

	// Disabling pk1 now succeeds because pk2 remains active.
	if err := svc.DisablePasskey(authedCtx, user.UserID, pk1.PasskeyID); err != nil {
		t.Fatalf("DisablePasskey pk1 with 2 active passkeys failed: %v", err)
	}

	// Disabling pk2 (now the final usable passkey) MUST fail.
	if err := svc.DisablePasskey(authedCtx, user.UserID, pk2.PasskeyID); !yerrors.IsCode(err, yerrors.CodeConflict) {
		t.Fatalf("expected CodeConflict for final remaining passkey, got %v", err)
	}

	// Recent auth expiration blocks adding another passkey.
	now = now.Add(15 * time.Minute)
	if _, err := svc.BeginPasskeyRegistration(authedCtx, user.UserID); !yerrors.IsCode(err, yerrors.CodeForbidden) {
		t.Fatalf("expected CodeForbidden after recent-auth window expired, got %v", err)
	}
}

func TestSessionRotationReplayRevokesFamilyAndOpaqueTokens(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	svc, ctx := setupAuthDB(t, func() time.Time { return now })

	user, err := svc.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, tok1, err := svc.CreateSession(ctx, user.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AuthenticateSession(ctx, tok1.RawToken); err != nil {
		t.Fatalf("AuthenticateSession tok1: %v", err)
	}

	// Rotate tok1 -> tok2.
	_, tok2, err := svc.RotateSession(ctx, tok1.RawToken)
	if err != nil {
		t.Fatalf("RotateSession: %v", err)
	}
	if _, err := svc.AuthenticateSession(ctx, tok2.RawToken); err != nil {
		t.Fatalf("AuthenticateSession tok2: %v", err)
	}

	// Replaying predecessor tok1 MUST fail AND revoke tok2 (the entire token family)!
	if _, err := svc.AuthenticateSession(ctx, tok1.RawToken); !yerrors.IsCode(err, yerrors.CodeUnauthorized) {
		t.Fatalf("expected CodeUnauthorized on predecessor replay, got %v", err)
	}
	if _, err := svc.AuthenticateSession(ctx, tok2.RawToken); !yerrors.IsCode(err, yerrors.CodeUnauthorized) {
		t.Fatalf("expected rotated successor tok2 to be revoked after replay detection, got %v", err)
	}

	// Personal bearer token + revocation.
	exp := now.Add(24 * time.Hour)
	utok, err := svc.CreateUserToken(ctx, user.UserID, "cli-token", &exp)
	if err != nil {
		t.Fatalf("CreateUserToken: %v", err)
	}
	uid, err := svc.AuthenticateUserToken(ctx, utok.RawToken)
	if err != nil || uid.UserID != user.UserID || uid.AuthMethod != auth.AuthMethodPersonalToken {
		t.Fatalf("AuthenticateUserToken failed: uid=%+v err=%v", uid, err)
	}
	if err := svc.RevokeUserToken(ctx, utok.TokenID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AuthenticateUserToken(ctx, utok.RawToken); !yerrors.IsCode(err, yerrors.CodeUnauthorized) {
		t.Fatalf("expected revoked user token rejected, got %v", err)
	}

	// Application + installation tokens.
	appPrincipal, err := svc.CreateApplication(ctx, "bookdragon-ios", "Book Dragon iOS")
	if err != nil {
		t.Fatal(err)
	}
	appTok, err := svc.CreateApplicationToken(ctx, appPrincipal.ApplicationID, "gen-1", "v1", now.Add(48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	authedApp, err := svc.AuthenticateApplicationToken(ctx, appTok.RawToken)
	if err != nil || authedApp.ApplicationID != appPrincipal.ApplicationID {
		t.Fatalf("AuthenticateApplicationToken: %+v err=%v", authedApp, err)
	}

	inst, instTok, err := svc.RegisterInstallation(ctx, appPrincipal.ApplicationID, "phone-1", "v1", now.Add(48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	authedInst, err := svc.AuthenticateInstallationToken(ctx, instTok.RawToken)
	if err != nil || authedInst.InstallationID != inst.InstallationID || authedInst.ApplicationID != appPrincipal.ApplicationID {
		t.Fatalf("AuthenticateInstallationToken: %+v err=%v", authedInst, err)
	}
}
