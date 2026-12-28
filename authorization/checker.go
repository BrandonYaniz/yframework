package authorization

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"
	"time"

	"github.com/BrandonYaniz/yframework/auth"
	"github.com/BrandonYaniz/yframework/cache"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/logging"
	"github.com/BrandonYaniz/yframework/transaction"
)

type revCacheKey struct {
	kind     string
	id       string
	revision uint64
}

// Checker administers roles/grants and evaluates deny-by-default authorization
// with immediate revision-based cache invalidation (never TTL alone).
type Checker struct {
	db               *sql.DB
	registry         *Registry
	permCache        *cache.Cache[revCacheKey, PermissionSet]
	logger           logging.Logger
	recentAuthWindow time.Duration
	now              func() time.Time
}

// CheckerOptions configures the authorization Checker.
type CheckerOptions struct {
	DB               *sql.DB
	Registry         *Registry
	CacheManager     *cache.Manager
	Logger           logging.Logger
	RecentAuthWindow time.Duration
	Now              func() time.Time
}

// NewChecker constructs an authorization Checker with a hard-purged revision cache.
func NewChecker(opts CheckerOptions) (*Checker, error) {
	if opts.DB == nil {
		return nil, yerrors.New(yerrors.CodeDatabase, "authorization checker requires a database pool")
	}
	if opts.Registry == nil {
		return nil, yerrors.New(yerrors.CodeComposition, "authorization checker requires a permission registry")
	}
	mgr := opts.CacheManager
	if mgr == nil {
		var err error
		mgr, err = cache.NewManager(cache.ManagerOptions{
			InitialMode:     cache.PurgeModeNormal,
			ReducedPurgeTTL: 30 * time.Second,
			HoldPurgeTTL:    5 * time.Minute,
		})
		if err != nil {
			return nil, err
		}
	}
	// Security-sensitive cache: AllowDelayedPurge MUST be false so HardPurge is always immediate.
	c, err := cache.NewCache[revCacheKey, PermissionSet](mgr, cache.Options{
		Name:              "framework_authorization_permissions",
		MaxEntries:        5000,
		IdleTTL:           5 * time.Minute,
		AbsoluteTTL:       15 * time.Minute,
		AllowDelayedPurge: false,
	})
	if err != nil {
		return nil, err
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	win := opts.RecentAuthWindow
	if win <= 0 {
		win = 10 * time.Minute
	}
	return &Checker{
		db:               opts.DB,
		registry:         opts.Registry,
		permCache:        c,
		logger:           opts.Logger,
		recentAuthWindow: win,
		now:              nowFn,
	}, nil
}

// CreateRole defines a flat administrative role (no role inheritance in v1).
func (c *Checker) CreateRole(ctx context.Context, name, label, description string) (string, error) {
	if err := validateName("role name", name); err != nil {
		return "", err
	}
	if label == "" {
		label = name
	}
	roleID := auth.NewPublicID()
	err := transaction.Run(ctx, c.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(txCtx,
			`INSERT INTO framework_roles (role_id, name, label, description, enabled) VALUES (?, ?, ?, ?, 1)`,
			roleID, name, label, description,
		); err != nil {
			return yerrors.Wrap(err, yerrors.CodeConflict, "failed creating role")
		}
		actorType, actorID := actorFromCtx(txCtx)
		_, err := auth.WriteSecurityEvent(txCtx, tx, auth.SecurityEvent{
			EventName:   "role.created",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "role",
			SubjectID:   roleID,
			Result:      "success",
			Metadata:    map[string]any{"name": name},
		})
		return err
	})
	if err != nil {
		return "", err
	}
	return roleID, nil
}

// SetRolePermissions replaces the registered permissions assigned to roleName,
// increments authorization_revision for every user holding that role, and hard-purges caches.
func (c *Checker) SetRolePermissions(ctx context.Context, roleName string, perms ...Permission) error {
	for _, p := range perms {
		if !c.registry.Exists(p) {
			return yerrors.New(yerrors.CodeValidationFailed, fmt.Sprintf("unknown permission %q", p))
		}
	}
	err := transaction.Run(ctx, c.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		var roleInternalID uint64
		var rolePublicID string
		if err := tx.QueryRowContext(txCtx, `SELECT id, role_id FROM framework_roles WHERE name = ? FOR UPDATE`, roleName).
			Scan(&roleInternalID, &rolePublicID); err != nil {
			if stderrors.Is(err, sql.ErrNoRows) {
				return yerrors.New(yerrors.CodeNotFound, "role not found")
			}
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed locking role")
		}
		if _, err := tx.ExecContext(txCtx, `DELETE FROM framework_role_permissions WHERE role_internal_id = ?`, roleInternalID); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed clearing role permissions")
		}
		for _, p := range perms {
			if _, err := tx.ExecContext(txCtx, `INSERT INTO framework_role_permissions (role_internal_id, permission_name) VALUES (?, ?)`, roleInternalID, string(p)); err != nil {
				return yerrors.Wrap(err, yerrors.CodeDatabase, "failed inserting role permission")
			}
		}
		// Bump authorization_revision for every user assigned to this role.
		if _, err := tx.ExecContext(txCtx,
			`UPDATE framework_users u
			 JOIN framework_user_roles ur ON ur.user_internal_id = u.id
			 SET u.authorization_revision = u.authorization_revision + 1
			 WHERE ur.role_internal_id = ?`,
			roleInternalID,
		); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed incrementing user authorization revisions")
		}
		actorType, actorID := actorFromCtx(txCtx)
		_, err := auth.WriteSecurityEvent(txCtx, tx, auth.SecurityEvent{
			EventName:   "role.permissions_updated",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "role",
			SubjectID:   rolePublicID,
			Result:      "success",
			Metadata:    map[string]any{"role_name": roleName, "permission_count": len(perms)},
		})
		return err
	})
	if err != nil {
		return err
	}
	c.permCache.PurgeAllHard()
	return nil
}

// AssignUserRole assigns roleName to userID and bumps the user's authorization_revision.
func (c *Checker) AssignUserRole(ctx context.Context, userID, roleName string) error {
	err := transaction.Run(ctx, c.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		userInternalID, err := lookupUserInternalID(txCtx, tx, userID)
		if err != nil {
			return err
		}
		var roleInternalID uint64
		if err := tx.QueryRowContext(txCtx, `SELECT id FROM framework_roles WHERE name = ?`, roleName).Scan(&roleInternalID); err != nil {
			if stderrors.Is(err, sql.ErrNoRows) {
				return yerrors.New(yerrors.CodeNotFound, "role not found")
			}
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed looking up role")
		}
		actorType, actorID := actorFromCtx(txCtx)
		if _, err := tx.ExecContext(txCtx,
			`INSERT IGNORE INTO framework_user_roles (user_internal_id, role_internal_id, granted_by_type, granted_by_id) VALUES (?, ?, ?, ?)`,
			userInternalID, roleInternalID, string(actorType), nullableStr(actorID),
		); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed assigning user role")
		}
		if _, err := tx.ExecContext(txCtx, `UPDATE framework_users SET authorization_revision = authorization_revision + 1 WHERE id = ?`, userInternalID); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed bumping user authorization revision")
		}
		_, err = auth.WriteSecurityEvent(txCtx, tx, auth.SecurityEvent{
			EventName:   "user.role_assigned",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "user",
			SubjectID:   userID,
			Result:      "success",
			Metadata:    map[string]any{"role_name": roleName},
		})
		return err
	})
	if err != nil {
		return err
	}
	c.permCache.PurgeAllHard()
	return nil
}

// GrantUserPermission grants a direct permission to userID (additive union with roles)
// and bumps authorization_revision immediately.
func (c *Checker) GrantUserPermission(ctx context.Context, userID string, perm Permission) error {
	if !c.registry.Exists(perm) {
		return yerrors.New(yerrors.CodeValidationFailed, fmt.Sprintf("unknown permission %q", perm))
	}
	err := transaction.Run(ctx, c.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		userInternalID, err := lookupUserInternalID(txCtx, tx, userID)
		if err != nil {
			return err
		}
		actorType, actorID := actorFromCtx(txCtx)
		if _, err := tx.ExecContext(txCtx,
			`INSERT IGNORE INTO framework_user_permissions (user_internal_id, permission_name, granted_by_type, granted_by_id) VALUES (?, ?, ?, ?)`,
			userInternalID, string(perm), string(actorType), nullableStr(actorID),
		); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed granting user permission")
		}
		if _, err := tx.ExecContext(txCtx, `UPDATE framework_users SET authorization_revision = authorization_revision + 1 WHERE id = ?`, userInternalID); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed bumping user authorization revision")
		}
		_, err = auth.WriteSecurityEvent(txCtx, tx, auth.SecurityEvent{
			EventName:   "user.permission_granted",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "user",
			SubjectID:   userID,
			Result:      "success",
			Metadata:    map[string]any{"permission": string(perm)},
		})
		return err
	})
	if err != nil {
		return err
	}
	c.permCache.PurgeAllHard()
	return nil
}

// RevokeUserPermission removes a direct permission grant from userID and bumps authorization_revision.
func (c *Checker) RevokeUserPermission(ctx context.Context, userID string, perm Permission) error {
	err := transaction.Run(ctx, c.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		userInternalID, err := lookupUserInternalID(txCtx, tx, userID)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `DELETE FROM framework_user_permissions WHERE user_internal_id = ? AND permission_name = ?`, userInternalID, string(perm)); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed revoking user permission")
		}
		if _, err := tx.ExecContext(txCtx, `UPDATE framework_users SET authorization_revision = authorization_revision + 1 WHERE id = ?`, userInternalID); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed bumping user authorization revision")
		}
		actorType, actorID := actorFromCtx(txCtx)
		_, err = auth.WriteSecurityEvent(txCtx, tx, auth.SecurityEvent{
			EventName:   "user.permission_revoked",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "user",
			SubjectID:   userID,
			Result:      "success",
			Metadata:    map[string]any{"permission": string(perm)},
		})
		return err
	})
	if err != nil {
		return err
	}
	c.permCache.PurgeAllHard()
	return nil
}

// GrantApplicationPermission grants a delegated client capability to a registered application.
// Structurally rejects ordinary write permissions where AllowForApplications is false.
func (c *Checker) GrantApplicationPermission(ctx context.Context, applicationID string, perm Permission) error {
	def, ok := c.registry.Get(perm)
	if !ok {
		return yerrors.New(yerrors.CodeValidationFailed, fmt.Sprintf("unknown permission %q", perm))
	}
	if !def.AllowForApplications {
		return yerrors.New(yerrors.CodeForbidden, fmt.Sprintf("permission %q cannot be delegated to application principals", perm))
	}
	err := transaction.Run(ctx, c.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		var appInternalID uint64
		if err := tx.QueryRowContext(txCtx, `SELECT id FROM framework_applications WHERE application_id = ?`, applicationID).Scan(&appInternalID); err != nil {
			if stderrors.Is(err, sql.ErrNoRows) {
				return yerrors.New(yerrors.CodeNotFound, "registered application not found")
			}
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed looking up registered application")
		}
		actorType, actorID := actorFromCtx(txCtx)
		if _, err := tx.ExecContext(txCtx,
			`INSERT IGNORE INTO framework_application_permissions (application_internal_id, permission_name, granted_by_type, granted_by_id) VALUES (?, ?, ?, ?)`,
			appInternalID, string(perm), string(actorType), nullableStr(actorID),
		); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed granting application permission")
		}
		if _, err := tx.ExecContext(txCtx, `UPDATE framework_applications SET authorization_revision = authorization_revision + 1 WHERE id = ?`, appInternalID); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed bumping application authorization revision")
		}
		_, err := auth.WriteSecurityEvent(txCtx, tx, auth.SecurityEvent{
			EventName:   "application.permission_granted",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "application",
			SubjectID:   applicationID,
			Result:      "success",
			Metadata:    map[string]any{"permission": string(perm)},
		})
		return err
	})
	if err != nil {
		return err
	}
	c.permCache.PurgeAllHard()
	return nil
}

// GrantInstallationPermission grants a delegated capability to an installation (also constrained by AllowForApplications).
func (c *Checker) GrantInstallationPermission(ctx context.Context, installationID string, perm Permission) error {
	def, ok := c.registry.Get(perm)
	if !ok {
		return yerrors.New(yerrors.CodeValidationFailed, fmt.Sprintf("unknown permission %q", perm))
	}
	if !def.AllowForApplications {
		return yerrors.New(yerrors.CodeForbidden, fmt.Sprintf("permission %q cannot be delegated to installations", perm))
	}
	err := transaction.Run(ctx, c.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		var installInternalID uint64
		if err := tx.QueryRowContext(txCtx, `SELECT id FROM framework_installations WHERE installation_id = ?`, installationID).Scan(&installInternalID); err != nil {
			if stderrors.Is(err, sql.ErrNoRows) {
				return yerrors.New(yerrors.CodeNotFound, "installation not found")
			}
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed looking up installation")
		}
		actorType, actorID := actorFromCtx(txCtx)
		if _, err := tx.ExecContext(txCtx,
			`INSERT IGNORE INTO framework_installation_permissions (installation_internal_id, permission_name, granted_by_type, granted_by_id) VALUES (?, ?, ?, ?)`,
			installInternalID, string(perm), string(actorType), nullableStr(actorID),
		); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed granting installation permission")
		}
		if _, err := tx.ExecContext(txCtx, `UPDATE framework_installations SET authorization_revision = authorization_revision + 1 WHERE id = ?`, installInternalID); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed bumping installation authorization revision")
		}
		_, err := auth.WriteSecurityEvent(txCtx, tx, auth.SecurityEvent{
			EventName:   "installation.permission_granted",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "installation",
			SubjectID:   installationID,
			Result:      "success",
			Metadata:    map[string]any{"permission": string(perm)},
		})
		return err
	})
	if err != nil {
		return err
	}
	c.permCache.PurgeAllHard()
	return nil
}

// Authorize evaluates policy, recent-auth requirement, and required permissions against actor.
// Deny-by-default: any missing required identity or missing permission fails cleanly.
func (c *Checker) Authorize(ctx context.Context, actor *auth.RequestIdentity, policy AccessPolicy, recentAuthRequired bool, required ...Permission) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	for _, p := range required {
		if !c.registry.Exists(p) {
			return yerrors.New(yerrors.CodeForbidden, "required permission is not registered")
		}
	}

	switch policy {
	case PolicyPublic:
		if len(required) == 0 && !recentAuthRequired {
			return nil
		}
		return yerrors.New(yerrors.CodeForbidden, "public policy cannot satisfy explicit permission requirements")

	case PolicyUser:
		if actor == nil || actor.User == nil {
			return yerrors.New(yerrors.CodeUnauthorized, "user authentication required")
		}
		if recentAuthRequired && !actor.User.HasRecentAuth(c.now(), c.recentAuthWindow) {
			return yerrors.New(yerrors.CodeForbidden, "recent passkey authentication required")
		}
		perms, err := c.effectiveUserPermissions(ctx, actor.User.UserID)
		if err != nil {
			return err
		}
		if !perms.HasAll(required...) {
			c.logDenied(ctx, actor, policy, required)
			return yerrors.New(yerrors.CodeForbidden, "permission denied")
		}
		return nil

	case PolicyApplication:
		if actor == nil || actor.Application == nil {
			return yerrors.New(yerrors.CodeUnauthorized, "application authentication required")
		}
		effective, err := c.effectiveApplicationPermissions(ctx, actor.Application.ApplicationID)
		if err != nil {
			return err
		}
		if actor.Installation != nil {
			if actor.Installation.ApplicationID != actor.Application.ApplicationID {
				return yerrors.New(yerrors.CodeForbidden, "installation does not belong to application principal")
			}
			instPerms, err := c.effectiveInstallationPermissions(ctx, actor.Installation.InstallationID)
			if err != nil {
				return err
			}
			effective = effective.Intersect(instPerms)
		}
		if !effective.HasAll(required...) {
			c.logDenied(ctx, actor, policy, required)
			return yerrors.New(yerrors.CodeForbidden, "permission denied")
		}
		return nil

	case PolicyApplicationAndUser:
		if actor == nil || actor.User == nil || actor.Application == nil {
			return yerrors.New(yerrors.CodeUnauthorized, "both application and user authentication required")
		}
		if recentAuthRequired && !actor.User.HasRecentAuth(c.now(), c.recentAuthWindow) {
			return yerrors.New(yerrors.CodeForbidden, "recent passkey authentication required")
		}
		userPerms, err := c.effectiveUserPermissions(ctx, actor.User.UserID)
		if err != nil {
			return err
		}
		appPerms, err := c.effectiveApplicationPermissions(ctx, actor.Application.ApplicationID)
		if err != nil {
			return err
		}
		// Intersection: neither application nor user can elevate the other!
		effective := userPerms.Intersect(appPerms)
		if actor.Installation != nil {
			if actor.Installation.ApplicationID != actor.Application.ApplicationID {
				return yerrors.New(yerrors.CodeForbidden, "installation does not belong to application principal")
			}
			instPerms, err := c.effectiveInstallationPermissions(ctx, actor.Installation.InstallationID)
			if err != nil {
				return err
			}
			effective = effective.Intersect(instPerms)
		}
		if !effective.HasAll(required...) {
			c.logDenied(ctx, actor, policy, required)
			return yerrors.New(yerrors.CodeForbidden, "permission denied")
		}
		return nil
	}
	return yerrors.New(yerrors.CodeForbidden, "permission denied")
}

func (c *Checker) effectiveUserPermissions(ctx context.Context, userID string) (PermissionSet, error) {
	var internalID uint64
	var status string
	var rev uint64
	if err := c.db.QueryRowContext(ctx, `SELECT id, status, authorization_revision FROM framework_users WHERE user_id = ?`, userID).
		Scan(&internalID, &status, &rev); err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return nil, yerrors.New(yerrors.CodeUnauthorized, "user not found")
		}
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed reading user authorization revision")
	}
	if status != string(auth.StatusActive) {
		return nil, yerrors.New(yerrors.CodeForbidden, "user is disabled")
	}

	key := revCacheKey{kind: "user", id: userID, revision: rev}
	perms, _, err := c.permCache.GetOrLoad(ctx, key, func(loadCtx context.Context) (PermissionSet, bool, error) {
		set := make(PermissionSet)
		// Union of enabled roles + direct user grants.
		const q = `
SELECT DISTINCT perm_name FROM (
	SELECT rp.permission_name AS perm_name
	FROM framework_user_roles ur
	JOIN framework_roles r ON r.id = ur.role_internal_id AND r.enabled = 1
	JOIN framework_role_permissions rp ON rp.role_internal_id = r.id
	WHERE ur.user_internal_id = ?
	UNION
	SELECT up.permission_name AS perm_name
	FROM framework_user_permissions up
	WHERE up.user_internal_id = ?
) AS combined`
		rows, err := c.db.QueryContext(loadCtx, q, internalID, internalID)
		if err != nil {
			return nil, false, yerrors.Wrap(err, yerrors.CodeDatabase, "failed resolving user permissions")
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, false, yerrors.Wrap(err, yerrors.CodeDatabase, "failed scanning user permission")
			}
			set[Permission(name)] = struct{}{}
		}
		if err := rows.Err(); err != nil {
			return nil, false, yerrors.Wrap(err, yerrors.CodeDatabase, "failed iterating user permissions")
		}
		return set, true, nil
	})
	return perms, err
}

func (c *Checker) effectiveApplicationPermissions(ctx context.Context, applicationID string) (PermissionSet, error) {
	var internalID uint64
	var status string
	var rev uint64
	if err := c.db.QueryRowContext(ctx, `SELECT id, status, authorization_revision FROM framework_applications WHERE application_id = ?`, applicationID).
		Scan(&internalID, &status, &rev); err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return nil, yerrors.New(yerrors.CodeUnauthorized, "registered application not found")
		}
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed reading application authorization revision")
	}
	if status != string(auth.StatusActive) {
		return nil, yerrors.New(yerrors.CodeForbidden, "registered application is disabled")
	}

	key := revCacheKey{kind: "app", id: applicationID, revision: rev}
	perms, _, err := c.permCache.GetOrLoad(ctx, key, func(loadCtx context.Context) (PermissionSet, bool, error) {
		set := make(PermissionSet)
		rows, err := c.db.QueryContext(loadCtx, `SELECT permission_name FROM framework_application_permissions WHERE application_internal_id = ?`, internalID)
		if err != nil {
			return nil, false, yerrors.Wrap(err, yerrors.CodeDatabase, "failed resolving application permissions")
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, false, yerrors.Wrap(err, yerrors.CodeDatabase, "failed scanning application permission")
			}
			set[Permission(name)] = struct{}{}
		}
		return set, true, rows.Err()
	})
	return perms, err
}

func (c *Checker) effectiveInstallationPermissions(ctx context.Context, installationID string) (PermissionSet, error) {
	var internalID uint64
	var status string
	var rev uint64
	if err := c.db.QueryRowContext(ctx, `SELECT id, status, authorization_revision FROM framework_installations WHERE installation_id = ?`, installationID).
		Scan(&internalID, &status, &rev); err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return nil, yerrors.New(yerrors.CodeUnauthorized, "installation not found")
		}
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed reading installation authorization revision")
	}
	if status != string(auth.StatusActive) {
		return nil, yerrors.New(yerrors.CodeForbidden, "installation is disabled")
	}

	key := revCacheKey{kind: "install", id: installationID, revision: rev}
	perms, _, err := c.permCache.GetOrLoad(ctx, key, func(loadCtx context.Context) (PermissionSet, bool, error) {
		set := make(PermissionSet)
		rows, err := c.db.QueryContext(loadCtx, `SELECT permission_name FROM framework_installation_permissions WHERE installation_internal_id = ?`, internalID)
		if err != nil {
			return nil, false, yerrors.Wrap(err, yerrors.CodeDatabase, "failed resolving installation permissions")
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, false, yerrors.Wrap(err, yerrors.CodeDatabase, "failed scanning installation permission")
			}
			set[Permission(name)] = struct{}{}
		}
		return set, true, rows.Err()
	})
	return perms, err
}

func (c *Checker) logDenied(ctx context.Context, actor *auth.RequestIdentity, policy AccessPolicy, required []Permission) {
	if c.logger == nil {
		return
	}
	actorType, actorID := actor.PrimaryActor()
	c.logger.Warn(ctx, "authorization.denied", "authorization denied",
		logging.String("actor_type", string(actorType)),
		logging.String("actor_id", actorID),
		logging.String("access_policy", string(policy)),
		logging.Int("required_permission_count", len(required)),
	)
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

func actorFromCtx(ctx context.Context) (auth.ActorType, string) {
	id, ok := auth.IdentityFromContext(ctx)
	if !ok {
		return auth.ActorSystem, ""
	}
	return id.PrimaryActor()
}

func nullableStr(s string) *string {
	if s == "" {
		return nil
	}
	cp := s
	return &cp
}
