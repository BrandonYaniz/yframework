// Package route implements yFramework's MariaDB-backed dynamic route
// configuration, strict v1 literal/{name} path grammar, structural ambiguity
// rejection, declarative input mapping, and atomic immutable route snapshots.
package route

import (
	"github.com/BrandonYaniz/yframework/migrations"
)

// Migrations returns the framework-owned MariaDB schema migrations for routes,
// route handlers, handler permissions, and declarative input mappings.
func Migrations() []migrations.Definition {
	return []migrations.Definition{
		{
			OwnerType:   migrations.OwnerFramework,
			OwnerName:   "yframework",
			Name:        "0005_routes_core",
			Description: "Create framework_routes, framework_route_handlers, framework_route_handler_permissions, and framework_route_input_mappings",
			Source:      "framework_routes_core_v1",
			Statements: []string{
				`CREATE TABLE framework_routes (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					route_id CHAR(36) NOT NULL,
					name VARCHAR(128) NOT NULL,
					path VARCHAR(512) NOT NULL,
					parent_internal_id BIGINT UNSIGNED NULL,
					enabled TINYINT(1) NOT NULL DEFAULT 1,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
					UNIQUE KEY uq_framework_routes_route_id (route_id),
					UNIQUE KEY uq_framework_routes_name (name),
					UNIQUE KEY uq_framework_routes_path (path),
					CONSTRAINT fk_framework_routes_parent FOREIGN KEY (parent_internal_id) REFERENCES framework_routes(id)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_route_handlers (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					handler_id CHAR(36) NOT NULL,
					route_internal_id BIGINT UNSIGNED NOT NULL,
					method VARCHAR(16) NOT NULL,
					action_name VARCHAR(191) NOT NULL,
					action_kind VARCHAR(16) NOT NULL,
					renderer_name VARCHAR(64) NOT NULL,
					view_name VARCHAR(191) NULL,
					layout_name VARCHAR(191) NULL,
					access_policy VARCHAR(32) NOT NULL DEFAULT 'user',
					recent_auth_required TINYINT(1) NOT NULL DEFAULT 0,
					enabled TINYINT(1) NOT NULL DEFAULT 1,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
					UNIQUE KEY uq_framework_route_handlers_id (handler_id),
					UNIQUE KEY uq_framework_route_handlers_route_method (route_internal_id, method),
					CONSTRAINT fk_framework_route_handlers_route FOREIGN KEY (route_internal_id) REFERENCES framework_routes(id) ON DELETE CASCADE
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_route_handler_permissions (
					handler_internal_id BIGINT UNSIGNED NOT NULL,
					permission_name VARCHAR(191) NOT NULL,
					PRIMARY KEY (handler_internal_id, permission_name),
					CONSTRAINT fk_framework_route_handler_perms FOREIGN KEY (handler_internal_id) REFERENCES framework_route_handlers(id) ON DELETE CASCADE
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_route_input_mappings (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					handler_internal_id BIGINT UNSIGNED NOT NULL,
					destination VARCHAR(128) NOT NULL,
					source_type VARCHAR(32) NOT NULL,
					source_name VARCHAR(128) NULL,
					fixed_value_json TEXT NULL,
					required TINYINT(1) NOT NULL DEFAULT 0,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
					UNIQUE KEY uq_framework_route_input_dest (handler_internal_id, destination),
					CONSTRAINT fk_framework_route_input_handler FOREIGN KEY (handler_internal_id) REFERENCES framework_route_handlers(id) ON DELETE CASCADE
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
			},
		},
	}
}
