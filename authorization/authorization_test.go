package authorization_test

import (
	"context"
	"testing"
	"time"

	"github.com/BrandonYaniz/yframework/auth"
	"github.com/BrandonYaniz/yframework/authorization"
	"github.com/BrandonYaniz/yframework/config"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/internal/testdb"
	"github.com/BrandonYaniz/yframework/migrations"
)

func TestAuthorizationRolesDirectGrantsIntersectionAndRevisionInvalidation(t *testing.T) {
	_, db := testdb.RequireDatabase(t)
	ctx := context.Background()

	regMig := migrations.NewRegistry()
	for _, m := range auth.Migrations() {
		if err := regMig.Register(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := migrations.NewRunner(db, regMig, migrations.RunnerOptions{}).Run(ctx, nil); err != nil {
		t.Fatalf("run migrations: %v", err)
	}

	permReg := authorization.NewRegistry()
	_ = permReg.Register(authorization.PermissionDefinition{
		Name:                 "metadata.read",
		Owner:                "metadata",
		Description:          "Read metadata",
		AllowForApplications: true,
	})
	_ = permReg.Register(authorization.PermissionDefinition{
		Name:                 "metadata.import_submit",
		Owner:                "metadata",
		Description:          "Submit anonymous staged import",
		AllowForApplications: true,
	})
	_ = permReg.Register(authorization.PermissionDefinition{
		Name:                 "article.publish",
		Owner:                "articles",
		Description:          "Publish authoritative articles",
		AllowForApplications: false, // Ordinary write permission: structurally blocked for applications!
	})
	permReg.Freeze()

	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	authSvc, err := auth.NewService(auth.ServiceOptions{
		DB:         db,
		AuthConfig: config.Defaults().Auth,
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	checker, err := authorization.NewChecker(authorization.CheckerOptions{
		DB:       db,
		Registry: permReg,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	user, err := authSvc.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	appClient, err := authSvc.CreateApplication(ctx, "bookdragon", "Book Dragon")
	if err != nil {
		t.Fatal(err)
	}
	install, _, err := authSvc.RegisterInstallation(ctx, appClient.ApplicationID, "dev-1", "v1", now.Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	// Deny-by-default before any grants.
	userActor := &auth.RequestIdentity{User: &user}
	if err := checker.Authorize(ctx, userActor, authorization.PolicyUser, false, "metadata.read"); !yerrors.IsCode(err, yerrors.CodeForbidden) {
		t.Fatalf("expected deny-by-default CodeForbidden, got %v", err)
	}

	// Role + direct grant union.
	if _, err := checker.CreateRole(ctx, "editor", "Editor", ""); err != nil {
		t.Fatal(err)
	}
	if err := checker.SetRolePermissions(ctx, "editor", "metadata.read"); err != nil {
		t.Fatal(err)
	}
	if err := checker.AssignUserRole(ctx, user.UserID, "editor"); err != nil {
		t.Fatal(err)
	}
	if err := checker.GrantUserPermission(ctx, user.UserID, "article.publish"); err != nil {
		t.Fatal(err)
	}

	// Both role permission and direct permission must now succeed immediately (revision cache invalidated!).
	if err := checker.Authorize(ctx, userActor, authorization.PolicyUser, false, "metadata.read", "article.publish"); err != nil {
		t.Fatalf("expected union of role + direct grant to pass, got %v", err)
	}

	// Revoking direct grant must take effect IMMEDIATELY (not waiting for cache TTL!).
	if err := checker.RevokeUserPermission(ctx, user.UserID, "article.publish"); err != nil {
		t.Fatal(err)
	}
	if err := checker.Authorize(ctx, userActor, authorization.PolicyUser, false, "article.publish"); !yerrors.IsCode(err, yerrors.CodeForbidden) {
		t.Fatalf("expected immediate cache invalidation after revoke, got %v", err)
	}

	// Application principal CANNOT be granted ordinary write permission (article.publish).
	if err := checker.GrantApplicationPermission(ctx, appClient.ApplicationID, "article.publish"); !yerrors.IsCode(err, yerrors.CodeForbidden) {
		t.Fatalf("expected structural rejection of write permission on application principal, got %v", err)
	}

	// Grant read + ingest to application, only ingest to installation.
	if err := checker.GrantApplicationPermission(ctx, appClient.ApplicationID, "metadata.read"); err != nil {
		t.Fatal(err)
	}
	if err := checker.GrantApplicationPermission(ctx, appClient.ApplicationID, "metadata.import_submit"); err != nil {
		t.Fatal(err)
	}
	if err := checker.GrantInstallationPermission(ctx, install.InstallationID, "metadata.import_submit"); err != nil {
		t.Fatal(err)
	}

	// Application + Installation intersection: import_submit allowed, read denied (installation lacks it).
	appInstActor := &auth.RequestIdentity{Application: &appClient, Installation: &install}
	if err := checker.Authorize(ctx, appInstActor, authorization.PolicyApplication, false, "metadata.import_submit"); err != nil {
		t.Fatalf("expected app ∩ install import_submit allowed, got %v", err)
	}
	if err := checker.Authorize(ctx, appInstActor, authorization.PolicyApplication, false, "metadata.read"); !yerrors.IsCode(err, yerrors.CodeForbidden) {
		t.Fatalf("expected app ∩ install read denied, got %v", err)
	}

	// Application + User intersection: user has metadata.read (via editor role), app has metadata.read + import_submit.
	// Intersection allows metadata.read, denies metadata.import_submit (user lacks it)!
	bothActor := &auth.RequestIdentity{User: &user, Application: &appClient}
	if err := checker.Authorize(ctx, bothActor, authorization.PolicyApplicationAndUser, false, "metadata.read"); err != nil {
		t.Fatalf("expected user ∩ app metadata.read allowed, got %v", err)
	}
	if err := checker.Authorize(ctx, bothActor, authorization.PolicyApplicationAndUser, false, "metadata.import_submit"); !yerrors.IsCode(err, yerrors.CodeForbidden) {
		t.Fatalf("expected user ∩ app import_submit denied (app cannot elevate user), got %v", err)
	}
}
