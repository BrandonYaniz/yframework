// Package testdb provides isolated disposable MariaDB database helpers for
// integration testing. It never connects to or mutates a shared dev/prod schema.
package testdb

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BrandonYaniz/yframework/config"
	"github.com/BrandonYaniz/yframework/mariadb"
)

// ConfigFromEnv builds a DatabaseConfig from YFRAMEWORK_TEST_DB_* environment variables.
// Returns (cfg, true) when configured; returns (zero, false) when unset.
func ConfigFromEnv() (config.DatabaseConfig, bool) {
	sock := strings.TrimSpace(os.Getenv("YFRAMEWORK_TEST_DB_SOCKET"))
	host := strings.TrimSpace(os.Getenv("YFRAMEWORK_TEST_DB_HOST"))
	if sock == "" && host == "" {
		return config.DatabaseConfig{}, false
	}

	cfg := config.Defaults().Database
	cfg.Socket = sock
	cfg.Host = host
	if p := strings.TrimSpace(os.Getenv("YFRAMEWORK_TEST_DB_PORT")); p != "" {
		if n, err := strconv.Atoi(p); err == nil {
			cfg.Port = n
		}
	}
	cfg.User = strings.TrimSpace(os.Getenv("YFRAMEWORK_TEST_DB_USER"))
	if cfg.User == "" {
		cfg.User = "root"
	}
	cfg.Password = config.Secret(os.Getenv("YFRAMEWORK_TEST_DB_PASSWORD"))
	cfg.Name = strings.TrimSpace(os.Getenv("YFRAMEWORK_TEST_DB_NAME"))
	if cfg.Name == "" {
		cfg.Name = "yframework_test"
	}
	if sock != "" {
		cfg.Host = ""
		cfg.TLSMode = "disable"
	} else if tlsMode := strings.TrimSpace(os.Getenv("YFRAMEWORK_TEST_DB_TLS_MODE")); tlsMode != "" {
		cfg.TLSMode = tlsMode
	} else {
		cfg.TLSMode = "preferred"
	}
	return cfg, true
}

// RequireDatabase provisions an isolated ephemeral MariaDB database for a single
// test (named yframework_test_<random>) and drops it automatically on t.Cleanup.
//
// If YFRAMEWORK_TEST_DB_REQUIRED=1 and no test database is configured, the test fails
// rather than skipping so milestone gates cannot pass silently without MariaDB.
func RequireDatabase(t *testing.T) (config.DatabaseConfig, *sql.DB) {
	t.Helper()

	baseCfg, ok := ConfigFromEnv()
	if !ok {
		if os.Getenv("YFRAMEWORK_TEST_DB_REQUIRED") == "1" {
			t.Fatalf("YFRAMEWORK_TEST_DB_REQUIRED=1 is set, but neither YFRAMEWORK_TEST_DB_SOCKET nor YFRAMEWORK_TEST_DB_HOST is configured")
		}
		t.Skip("real MariaDB test database not configured (set YFRAMEWORK_TEST_DB_SOCKET or YFRAMEWORK_TEST_DB_HOST)")
	}

	// Guard against ever accidentally targeting a non-test database.
	if !strings.Contains(strings.ToLower(baseCfg.Name), "test") {
		t.Fatalf("refusing to run destructive integration test against non-test database %q", baseCfg.Name)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminDB, err := mariadb.OpenStartup(ctx, baseCfg)
	if err != nil {
		t.Fatalf("failed to connect to MariaDB test server: %v", err)
	}

	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		_ = adminDB.Close()
		t.Fatalf("failed generating test schema suffix: %v", err)
	}
	dbName := "yframework_test_" + hex.EncodeToString(rnd[:])

	if _, err := adminDB.ExecContext(ctx, fmt.Sprintf("CREATE DATABASE `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci", dbName)); err != nil {
		_ = adminDB.Close()
		t.Fatalf("failed creating isolated test database %s: %v", dbName, err)
	}

	isolatedCfg := baseCfg
	isolatedCfg.Name = dbName

	db, err := mariadb.OpenStartup(ctx, isolatedCfg)
	if err != nil {
		_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", dbName))
		_ = adminDB.Close()
		t.Fatalf("failed opening isolated test database %s: %v", dbName, err)
	}

	t.Cleanup(func() {
		_ = db.Close()
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer dropCancel()
		_, _ = adminDB.ExecContext(dropCtx, fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", dbName))
		_ = adminDB.Close()
	})

	return isolatedCfg, db
}
