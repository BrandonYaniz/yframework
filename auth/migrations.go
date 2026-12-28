package auth

import (
	"github.com/BrandonYaniz/yframework/migrations"
)

// Migrations returns the canonical framework-owned MariaDB schema migrations
// for identity, passkeys, sessions, bearer tokens, authorization, clients,
// installations, and append-only security events.
func Migrations() []migrations.Definition {
	return []migrations.Definition{
		{
			OwnerType:   migrations.OwnerFramework,
			OwnerName:   "yframework",
			Name:        "0001_identity_core",
			Description: "Create framework_users, framework_passkeys, framework_user_sessions, and framework_user_tokens",
			Source:      "framework_identity_core_v1",
			Statements: []string{
				`CREATE TABLE framework_users (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					user_id CHAR(36) NOT NULL,
					status VARCHAR(16) NOT NULL DEFAULT 'active',
					authorization_revision BIGINT UNSIGNED NOT NULL DEFAULT 1,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					disabled_at DATETIME(6) NULL,
					UNIQUE KEY uq_framework_users_user_id (user_id),
					KEY idx_framework_users_status (status)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_passkeys (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					passkey_id CHAR(36) NOT NULL,
					user_internal_id BIGINT UNSIGNED NOT NULL,
					credential_id VARBINARY(255) NOT NULL,
					public_key BLOB NOT NULL,
					attestation_type VARCHAR(64) NOT NULL DEFAULT '',
					transports_json TEXT NULL,
					label VARCHAR(191) NULL,
					status VARCHAR(16) NOT NULL DEFAULT 'active',
					sign_count INT UNSIGNED NOT NULL DEFAULT 0,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					last_used_at DATETIME(6) NULL,
					disabled_at DATETIME(6) NULL,
					UNIQUE KEY uq_framework_passkeys_passkey_id (passkey_id),
					UNIQUE KEY uq_framework_passkeys_credential_id (credential_id),
					KEY idx_framework_passkeys_user_status (user_internal_id, status),
					CONSTRAINT fk_framework_passkeys_user FOREIGN KEY (user_internal_id) REFERENCES framework_users(id)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_user_sessions (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					session_id CHAR(36) NOT NULL,
					user_internal_id BIGINT UNSIGNED NOT NULL,
					token_family_id CHAR(36) NOT NULL,
					rotated_from_session_id CHAR(36) NULL,
					replaced_by_session_id CHAR(36) NULL,
					token_prefix VARCHAR(32) NOT NULL,
					token_hash CHAR(64) NOT NULL,
					user_agent_hash CHAR(64) NULL,
					ip_prefix VARCHAR(64) NULL,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					last_seen_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					expires_at DATETIME(6) NOT NULL,
					idle_expires_at DATETIME(6) NULL,
					recent_auth_at DATETIME(6) NOT NULL,
					revoked_at DATETIME(6) NULL,
					UNIQUE KEY uq_framework_user_sessions_session_id (session_id),
					UNIQUE KEY uq_framework_user_sessions_token_hash (token_hash),
					KEY idx_framework_user_sessions_user (user_internal_id, revoked_at),
					KEY idx_framework_user_sessions_family (token_family_id),
					CONSTRAINT fk_framework_user_sessions_user FOREIGN KEY (user_internal_id) REFERENCES framework_users(id)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_user_tokens (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					token_id CHAR(36) NOT NULL,
					user_internal_id BIGINT UNSIGNED NOT NULL,
					name VARCHAR(191) NOT NULL,
					token_prefix VARCHAR(32) NOT NULL,
					token_hash CHAR(64) NOT NULL,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					last_used_at DATETIME(6) NULL,
					expires_at DATETIME(6) NULL,
					revoked_at DATETIME(6) NULL,
					UNIQUE KEY uq_framework_user_tokens_token_id (token_id),
					UNIQUE KEY uq_framework_user_tokens_token_hash (token_hash),
					KEY idx_framework_user_tokens_user (user_internal_id, revoked_at),
					CONSTRAINT fk_framework_user_tokens_user FOREIGN KEY (user_internal_id) REFERENCES framework_users(id)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
			},
		},
		{
			OwnerType:   migrations.OwnerFramework,
			OwnerName:   "yframework",
			Name:        "0002_authorization_core",
			Description: "Create framework_roles, framework_role_permissions, framework_user_roles, and framework_user_permissions",
			Source:      "framework_authorization_core_v1",
			Statements: []string{
				`CREATE TABLE framework_roles (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					role_id CHAR(36) NOT NULL,
					name VARCHAR(128) NOT NULL,
					label VARCHAR(191) NOT NULL,
					description TEXT NULL,
					enabled TINYINT(1) NOT NULL DEFAULT 1,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
					UNIQUE KEY uq_framework_roles_role_id (role_id),
					UNIQUE KEY uq_framework_roles_name (name)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_role_permissions (
					role_internal_id BIGINT UNSIGNED NOT NULL,
					permission_name VARCHAR(191) NOT NULL,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					PRIMARY KEY (role_internal_id, permission_name),
					CONSTRAINT fk_framework_role_perms_role FOREIGN KEY (role_internal_id) REFERENCES framework_roles(id) ON DELETE CASCADE
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_user_roles (
					user_internal_id BIGINT UNSIGNED NOT NULL,
					role_internal_id BIGINT UNSIGNED NOT NULL,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					granted_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
					granted_by_id CHAR(36) NULL,
					PRIMARY KEY (user_internal_id, role_internal_id),
					KEY idx_framework_user_roles_role (role_internal_id, user_internal_id),
					CONSTRAINT fk_framework_user_roles_user FOREIGN KEY (user_internal_id) REFERENCES framework_users(id),
					CONSTRAINT fk_framework_user_roles_role FOREIGN KEY (role_internal_id) REFERENCES framework_roles(id) ON DELETE CASCADE
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_user_permissions (
					user_internal_id BIGINT UNSIGNED NOT NULL,
					permission_name VARCHAR(191) NOT NULL,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					granted_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
					granted_by_id CHAR(36) NULL,
					PRIMARY KEY (user_internal_id, permission_name),
					CONSTRAINT fk_framework_user_perms_user FOREIGN KEY (user_internal_id) REFERENCES framework_users(id)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
			},
		},
		{
			OwnerType:   migrations.OwnerFramework,
			OwnerName:   "yframework",
			Name:        "0003_clients_and_installations",
			Description: "Create framework_applications, framework_application_permissions, framework_application_tokens, framework_installations, framework_installation_permissions, and framework_installation_tokens",
			Source:      "framework_clients_installations_v1",
			Statements: []string{
				`CREATE TABLE framework_applications (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					application_id CHAR(36) NOT NULL,
					name VARCHAR(128) NOT NULL,
					label VARCHAR(191) NOT NULL,
					status VARCHAR(16) NOT NULL DEFAULT 'active',
					authorization_revision BIGINT UNSIGNED NOT NULL DEFAULT 1,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					disabled_at DATETIME(6) NULL,
					UNIQUE KEY uq_framework_applications_app_id (application_id),
					UNIQUE KEY uq_framework_applications_name (name)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_application_permissions (
					application_internal_id BIGINT UNSIGNED NOT NULL,
					permission_name VARCHAR(191) NOT NULL,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					granted_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
					granted_by_id CHAR(36) NULL,
					PRIMARY KEY (application_internal_id, permission_name),
					CONSTRAINT fk_framework_app_perms_app FOREIGN KEY (application_internal_id) REFERENCES framework_applications(id)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_application_tokens (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					token_id CHAR(36) NOT NULL,
					application_internal_id BIGINT UNSIGNED NOT NULL,
					name VARCHAR(191) NOT NULL,
					token_prefix VARCHAR(32) NOT NULL,
					token_hash CHAR(64) NOT NULL,
					generation VARCHAR(64) NULL,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					last_used_at DATETIME(6) NULL,
					expires_at DATETIME(6) NOT NULL,
					revoked_at DATETIME(6) NULL,
					UNIQUE KEY uq_framework_app_tokens_token_id (token_id),
					UNIQUE KEY uq_framework_app_tokens_token_hash (token_hash),
					KEY idx_framework_app_tokens_app (application_internal_id, revoked_at),
					CONSTRAINT fk_framework_app_tokens_app FOREIGN KEY (application_internal_id) REFERENCES framework_applications(id)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_installations (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					installation_id CHAR(36) NOT NULL,
					application_internal_id BIGINT UNSIGNED NOT NULL,
					name VARCHAR(191) NULL,
					status VARCHAR(16) NOT NULL DEFAULT 'active',
					authorization_revision BIGINT UNSIGNED NOT NULL DEFAULT 1,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					last_seen_at DATETIME(6) NULL,
					disabled_at DATETIME(6) NULL,
					UNIQUE KEY uq_framework_installations_install_id (installation_id),
					KEY idx_framework_installations_app (application_internal_id, status),
					CONSTRAINT fk_framework_installations_app FOREIGN KEY (application_internal_id) REFERENCES framework_applications(id)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_installation_permissions (
					installation_internal_id BIGINT UNSIGNED NOT NULL,
					permission_name VARCHAR(191) NOT NULL,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					granted_by_type VARCHAR(32) NOT NULL DEFAULT 'system',
					granted_by_id CHAR(36) NULL,
					PRIMARY KEY (installation_internal_id, permission_name),
					CONSTRAINT fk_framework_install_perms_install FOREIGN KEY (installation_internal_id) REFERENCES framework_installations(id)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_installation_tokens (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					token_id CHAR(36) NOT NULL,
					installation_internal_id BIGINT UNSIGNED NOT NULL,
					token_prefix VARCHAR(32) NOT NULL,
					token_hash CHAR(64) NOT NULL,
					generation VARCHAR(64) NULL,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					last_used_at DATETIME(6) NULL,
					expires_at DATETIME(6) NOT NULL,
					revoked_at DATETIME(6) NULL,
					UNIQUE KEY uq_framework_install_tokens_token_id (token_id),
					UNIQUE KEY uq_framework_install_tokens_token_hash (token_hash),
					KEY idx_framework_install_tokens_install (installation_internal_id, revoked_at),
					CONSTRAINT fk_framework_install_tokens_install FOREIGN KEY (installation_internal_id) REFERENCES framework_installations(id)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
			},
		},
		{
			OwnerType:   migrations.OwnerFramework,
			OwnerName:   "yframework",
			Name:        "0004_security_events",
			Description: "Create append-only framework_security_events audit table",
			Source:      "framework_security_events_v1",
			Statements: []string{
				`CREATE TABLE framework_security_events (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					security_event_id CHAR(36) NOT NULL,
					event_name VARCHAR(128) NOT NULL,
					actor_type VARCHAR(32) NOT NULL,
					actor_id CHAR(36) NULL,
					subject_type VARCHAR(64) NOT NULL,
					subject_id CHAR(36) NULL,
					result VARCHAR(32) NOT NULL,
					request_id CHAR(36) NULL,
					trace_id CHAR(36) NULL,
					metadata_json TEXT NULL,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					UNIQUE KEY uq_framework_security_events_id (security_event_id),
					KEY idx_framework_security_events_time (created_at),
					KEY idx_framework_security_events_subject (subject_type, subject_id, created_at)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
			},
		},
	}
}
