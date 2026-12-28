// Package widget implements display-only compiled widget definitions, MariaDB
// widget areas/instances/placements with exclusion-wins filtering, resolved
// placement snapshots, and a narrow bounded directive parser.
package widget

import (
	"github.com/BrandonYaniz/yframework/migrations"
)

// Migrations returns the framework-owned MariaDB schema migrations for widget
// areas, instances, placements, and normalized placement filter relations.
func Migrations() []migrations.Definition {
	return []migrations.Definition{
		{
			OwnerType:   migrations.OwnerFramework,
			OwnerName:   "yframework",
			Name:        "0006_widgets_core",
			Description: "Create framework_widget_areas, instances, placements, and placement filter tables",
			Source:      "framework_widgets_core_v1",
			Statements: []string{
				`CREATE TABLE framework_widget_areas (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					area_id CHAR(36) NOT NULL,
					name VARCHAR(128) NOT NULL,
					label VARCHAR(191) NULL,
					enabled TINYINT(1) NOT NULL DEFAULT 1,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
					UNIQUE KEY uq_framework_widget_areas_id (area_id),
					UNIQUE KEY uq_framework_widget_areas_name (name)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_widget_instances (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					widget_id CHAR(36) NOT NULL,
					widget_name VARCHAR(191) NOT NULL,
					instance_name VARCHAR(128) NOT NULL,
					configuration_json LONGTEXT NULL,
					enabled TINYINT(1) NOT NULL DEFAULT 1,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
					UNIQUE KEY uq_framework_widget_instances_id (widget_id),
					UNIQUE KEY uq_framework_widget_instances_name (instance_name)
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_widget_placements (
					id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
					placement_id CHAR(36) NOT NULL,
					widget_internal_id BIGINT UNSIGNED NOT NULL,
					area_internal_id BIGINT UNSIGNED NOT NULL,
					position INT NOT NULL DEFAULT 0,
					enabled TINYINT(1) NOT NULL DEFAULT 1,
					created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
					updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
					UNIQUE KEY uq_framework_widget_placements_id (placement_id),
					KEY idx_framework_widget_placements_area (area_internal_id, enabled, position),
					CONSTRAINT fk_framework_wp_widget FOREIGN KEY (widget_internal_id) REFERENCES framework_widget_instances(id) ON DELETE CASCADE,
					CONSTRAINT fk_framework_wp_area FOREIGN KEY (area_internal_id) REFERENCES framework_widget_areas(id) ON DELETE CASCADE
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_widget_placement_routes (
					placement_internal_id BIGINT UNSIGNED NOT NULL,
					route_id CHAR(36) NOT NULL,
					rule_mode VARCHAR(16) NOT NULL,
					include_descendants TINYINT(1) NOT NULL DEFAULT 0,
					PRIMARY KEY (placement_internal_id, route_id, rule_mode),
					CONSTRAINT fk_framework_wpr_placement FOREIGN KEY (placement_internal_id) REFERENCES framework_widget_placements(id) ON DELETE CASCADE
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_widget_placement_actions (
					placement_internal_id BIGINT UNSIGNED NOT NULL,
					action_name VARCHAR(191) NOT NULL DEFAULT '',
					action_kind VARCHAR(32) NOT NULL DEFAULT '',
					rule_mode VARCHAR(16) NOT NULL,
					PRIMARY KEY (placement_internal_id, action_name, action_kind, rule_mode),
					CONSTRAINT fk_framework_wpa_placement FOREIGN KEY (placement_internal_id) REFERENCES framework_widget_placements(id) ON DELETE CASCADE
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,

				`CREATE TABLE framework_widget_placement_handlers (
					placement_internal_id BIGINT UNSIGNED NOT NULL,
					handler_id CHAR(36) NOT NULL,
					rule_mode VARCHAR(16) NOT NULL,
					PRIMARY KEY (placement_internal_id, handler_id, rule_mode),
					CONSTRAINT fk_framework_wph_placement FOREIGN KEY (placement_internal_id) REFERENCES framework_widget_placements(id) ON DELETE CASCADE
				) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
			},
		},
	}
}
