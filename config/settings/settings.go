// Package settings implements code-registered typed runtime settings backed by
// MariaDB framework_runtime_settings with optimistic revisions, security audit
// events, and atomic snapshot activation.
package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sync/atomic"

	"github.com/BrandonYaniz/yframework/auth"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/internal/registry"
	"github.com/BrandonYaniz/yframework/migrations"
	"github.com/BrandonYaniz/yframework/transaction"
	"github.com/BrandonYaniz/yframework/validation"
)

// Migrations returns the framework MariaDB migration for framework_runtime_settings.
func Migrations() []migrations.Definition {
	return []migrations.Definition{
		{
			OwnerType:   migrations.OwnerFramework,
			OwnerName:   "yframework",
			Name:        "0007_runtime_settings",
			Description: "Create framework_runtime_settings table for registered dynamic settings",
			Source:      "framework_runtime_settings_v1",
			Statements: []string{
				`CREATE TABLE framework_runtime_settings (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					setting_name VARCHAR(191) NOT NULL,
					value_json LONGTEXT NOT NULL,
					revision BIGINT UNSIGNED NOT NULL DEFAULT 1,
					updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
					updated_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
					updated_by_id CHAR(36) NULL,
					UNIQUE KEY uq_framework_runtime_settings_name (setting_name)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
			},
		},
	}
}

// RuntimeSettingSpec describes one compiled, strongly typed setting registered in Go.
type RuntimeSettingSpec struct {
	Name             string
	Owner            string
	Description      string
	Dynamic          bool
	Sensitive        bool
	DefaultValue     any
	TOMLOverride     any
	ParseAndValidate func(rawJSON []byte) (any, error)
}

// SettingRegistry holds frozen compiled runtime setting specifications.
type SettingRegistry struct {
	entries *registry.FrozenMap[RuntimeSettingSpec]
}

// NewRegistry constructs an empty SettingRegistry.
func NewRegistry() *SettingRegistry {
	return &SettingRegistry{
		entries: registry.NewFrozenMap[RuntimeSettingSpec](nil),
	}
}

// Register registers a strongly typed setting definition with compiled default
// and optional validation.
func Register[T any](reg *SettingRegistry, name, owner, description string, dynamic, sensitive bool, defaultVal T, validate func(T) error) error {
	v := validation.New()
	v.Required("setting.name", name)
	if name != "" {
		v.Identifier("setting.name", name)
	}
	v.Required("setting.owner", owner)
	if err := v.ErrWithCode(yerrors.CodeComposition, "invalid runtime setting definition"); err != nil {
		return err
	}
	if validate != nil {
		if err := validate(defaultVal); err != nil {
			return yerrors.Wrap(err, yerrors.CodeComposition, fmt.Sprintf("default value for setting %q failed validation", name))
		}
	}
	spec := RuntimeSettingSpec{
		Name:         name,
		Owner:        owner,
		Description:  description,
		Dynamic:      dynamic,
		Sensitive:    sensitive,
		DefaultValue: defaultVal,
		ParseAndValidate: func(rawJSON []byte) (any, error) {
			var parsed T
			if err := json.Unmarshal(rawJSON, &parsed); err != nil {
				return nil, yerrors.Wrap(err, yerrors.CodeValidationFailed, fmt.Sprintf("invalid JSON value for setting %q", name))
			}
			if validate != nil {
				if err := validate(parsed); err != nil {
					return nil, yerrors.Wrap(err, yerrors.CodeValidationFailed, fmt.Sprintf("setting %q validation failed", name))
				}
			}
			return parsed, nil
		},
	}
	return reg.entries.Register(name, spec)
}

func (r *SettingRegistry) Get(name string) (RuntimeSettingSpec, bool) { return r.entries.Get(name) }
func (r *SettingRegistry) All() []RuntimeSettingSpec                  { return r.entries.Snapshot() }
func (r *SettingRegistry) Freeze()                                    { r.entries.Freeze() }
func (r *SettingRegistry) IsFrozen() bool                             { return r.entries.IsFrozen() }

// SettingEntry holds a resolved immutable setting value and its MariaDB revision (0 if default/TOML).
type SettingEntry struct {
	Value    any
	Revision uint64
	Source   string // "default", "toml", or "database"
}

// RuntimeSnapshot is an immutable resolved view of all registered settings.
type RuntimeSnapshot struct {
	values map[string]SettingEntry
}

// Get retrieves a strongly typed value from snap.
func Get[T any](snap *RuntimeSnapshot, name string) (T, bool) {
	var zero T
	if snap == nil {
		return zero, false
	}
	entry, ok := snap.values[name]
	if !ok {
		return zero, false
	}
	typed, ok := entry.Value.(T)
	return typed, ok
}

// Revision returns the current MariaDB revision for setting name (0 if using default/TOML).
func (s *RuntimeSnapshot) Revision(name string) uint64 {
	if s == nil {
		return 0
	}
	return s.values[name].Revision
}

// RuntimeSettingsStore manages revisioned MariaDB overrides with atomic snapshot
// replacement so an invalid candidate never replaces the active snapshot.
type RuntimeSettingsStore struct {
	db       *sql.DB
	registry *SettingRegistry
	tomlVals map[string]any
	current  atomic.Pointer[RuntimeSnapshot]
}

// NewStore initializes a store with compiled defaults (+ optional permitted TOML overrides).
func NewStore(db *sql.DB, reg *SettingRegistry, tomlOverrides map[string]any) (*RuntimeSettingsStore, error) {
	if reg == nil {
		return nil, yerrors.New(yerrors.CodeComposition, "setting registry is required")
	}
	s := &RuntimeSettingsStore{
		db:       db,
		registry: reg,
		tomlVals: tomlOverrides,
	}
	initial, err := s.buildSnapshot(nil)
	if err != nil {
		return nil, err
	}
	s.current.Store(initial)
	return s, nil
}

// Snapshot returns the currently active immutable RuntimeSnapshot.
func (s *RuntimeSettingsStore) Snapshot() *RuntimeSnapshot {
	return s.current.Load()
}

// Reload loads all rows from framework_runtime_settings, validates every candidate,
// and atomically swaps the active snapshot ONLY if the entire candidate set is valid.
func (s *RuntimeSettingsStore) Reload(ctx context.Context) error {
	if s.db == nil {
		return yerrors.New(yerrors.CodeDatabase, "runtime settings store has no database connection")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT setting_name, value_json, revision FROM framework_runtime_settings ORDER BY setting_name ASC`)
	if err != nil {
		return yerrors.Wrap(err, yerrors.CodeDatabase, "failed loading framework_runtime_settings")
	}
	defer rows.Close()

	type dbRow struct {
		rawJSON  string
		revision uint64
	}
	overrides := make(map[string]dbRow)
	for rows.Next() {
		var name, raw string
		var rev uint64
		if err := rows.Scan(&name, &raw, &rev); err != nil {
			return yerrors.Wrap(err, yerrors.CodeDatabase, "failed scanning framework_runtime_settings")
		}
		overrides[name] = dbRow{rawJSON: raw, revision: rev}
	}
	if err := rows.Err(); err != nil {
		return yerrors.Wrap(err, yerrors.CodeDatabase, "failed iterating framework_runtime_settings")
	}

	rawMap := make(map[string]struct {
		rawJSON  string
		revision uint64
	}, len(overrides))
	for k, v := range overrides {
		rawMap[k] = struct {
			rawJSON  string
			revision uint64
		}{rawJSON: v.rawJSON, revision: v.revision}
	}

	candidate, err := s.buildSnapshot(rawMap)
	if err != nil {
		// Invalid candidate NEVER replaces the active snapshot.
		return err
	}
	s.current.Store(candidate)
	return nil
}

// Set validates, persists with optimistic revision checking, audits, and atomically activates
// a dynamic runtime setting override in MariaDB.
func (s *RuntimeSettingsStore) Set(ctx context.Context, name string, value any, expectedRevision uint64) (uint64, error) {
	spec, ok := s.registry.Get(name)
	if !ok {
		return 0, yerrors.New(yerrors.CodeNotFound, fmt.Sprintf("unknown runtime setting %q", name))
	}
	if !spec.Dynamic {
		return 0, yerrors.New(yerrors.CodeForbidden, fmt.Sprintf("deployment-only setting %q cannot be overridden in MariaDB", name))
	}

	rawJSON, err := json.Marshal(value)
	if err != nil {
		return 0, yerrors.Wrap(err, yerrors.CodeValidationFailed, "failed encoding setting value as JSON")
	}
	if _, err := spec.ParseAndValidate(rawJSON); err != nil {
		return 0, err
	}

	var newRev uint64
	err = transaction.Run(ctx, s.db, nil, func(txCtx context.Context, tx *sql.Tx) error {
		actorType, actorID := actorFromCtx(txCtx)
		var actorPtr *string
		if actorID != "" {
			actorPtr = &actorID
		}
		if expectedRevision == 0 {
			newRev = 1
			_, err := tx.ExecContext(txCtx,
				`INSERT INTO framework_runtime_settings (setting_name, value_json, revision, updated_by_type, updated_by_id)
				 VALUES (?, ?, 1, ?, ?)`,
				name, string(rawJSON), string(actorType), actorPtr,
			)
			if err != nil {
				return yerrors.Wrap(err, yerrors.CodeConflict, "setting already exists; supply current revision for optimistic concurrency")
			}
		} else {
			newRev = expectedRevision + 1
			res, err := tx.ExecContext(txCtx,
				`UPDATE framework_runtime_settings
				 SET value_json = ?, revision = ?, updated_by_type = ?, updated_by_id = ?
				 WHERE setting_name = ? AND revision = ?`,
				string(rawJSON), newRev, string(actorType), actorPtr, name, expectedRevision,
			)
			if err != nil {
				return yerrors.Wrap(err, yerrors.CodeDatabase, "failed updating runtime setting")
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return yerrors.New(yerrors.CodeConflict, "runtime setting revision conflict")
			}
		}

		meta := map[string]any{"setting_name": name, "revision": newRev}
		if !spec.Sensitive {
			meta["value"] = value
		}
		_, err := auth.WriteSecurityEvent(txCtx, tx, auth.SecurityEvent{
			EventName:   "runtime_setting.updated",
			ActorType:   actorType,
			ActorID:     actorID,
			SubjectType: "runtime_setting",
			SubjectID:   "",
			Result:      "success",
			Metadata:    meta,
		})
		return err
	})
	if err != nil {
		return 0, err
	}
	if err := s.Reload(ctx); err != nil {
		return 0, err
	}
	return newRev, nil
}

func (s *RuntimeSettingsStore) buildSnapshot(dbOverrides map[string]struct {
	rawJSON  string
	revision uint64
}) (*RuntimeSnapshot, error) {
	specs := s.registry.All()
	specByName := make(map[string]RuntimeSettingSpec, len(specs))
	values := make(map[string]SettingEntry, len(specs))

	for _, spec := range specs {
		specByName[spec.Name] = spec
		values[spec.Name] = SettingEntry{
			Value:  spec.DefaultValue,
			Source: "default",
		}
		if tomlVal, ok := s.tomlVals[spec.Name]; ok {
			b, err := json.Marshal(tomlVal)
			if err != nil {
				return nil, yerrors.Wrap(err, yerrors.CodeConfigInvalid, fmt.Sprintf("invalid TOML override for setting %q", spec.Name))
			}
			validated, err := spec.ParseAndValidate(b)
			if err != nil {
				return nil, err
			}
			values[spec.Name] = SettingEntry{
				Value:  validated,
				Source: "toml",
			}
		}
	}

	for name, ov := range dbOverrides {
		spec, ok := specByName[name]
		if !ok {
			return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("unregistered runtime setting %q in MariaDB", name))
		}
		if !spec.Dynamic {
			return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("deployment-only setting %q cannot be overridden in MariaDB", name))
		}
		validated, err := spec.ParseAndValidate([]byte(ov.rawJSON))
		if err != nil {
			return nil, err
		}
		values[name] = SettingEntry{
			Value:    validated,
			Revision: ov.revision,
			Source:   "database",
		}
	}

	return &RuntimeSnapshot{values: values}, nil
}

func actorFromCtx(ctx context.Context) (auth.ActorType, string) {
	id, ok := auth.IdentityFromContext(ctx)
	if !ok {
		return auth.ActorSystem, ""
	}
	return id.PrimaryActor()
}
