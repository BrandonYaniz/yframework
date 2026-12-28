package mariadb_test

import (
	"context"
	"strings"
	"testing"

	"github.com/BrandonYaniz/yframework/config"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/internal/testdb"
	"github.com/BrandonYaniz/yframework/mariadb"
)

func TestDriverConfigValidationAndEscaping(t *testing.T) {
	cfg := config.Defaults().Database
	cfg.Host = "127.0.0.1"
	cfg.Port = 3306
	cfg.Name = "appdb"
	cfg.User = "appuser"
	cfg.Password = config.Secret("p@ss/w:rd?&=special")

	mc, err := mariadb.DriverConfig(cfg)
	if err != nil {
		t.Fatalf("DriverConfig failed: %v", err)
	}
	if mc.Net != "tcp" || mc.Addr != "127.0.0.1:3306" || mc.Passwd != "p@ss/w:rd?&=special" {
		t.Fatalf("unexpected mysql.Config: net=%q addr=%q", mc.Net, mc.Addr)
	}
	if !mc.ParseTime || mc.MultiStatements {
		t.Fatalf("expected ParseTime=true and MultiStatements=false")
	}

	// Contradictory host + socket must fail.
	bad := cfg
	bad.Socket = "/tmp/mariadb.sock"
	if _, err := mariadb.DriverConfig(bad); !yerrors.IsCode(err, yerrors.CodeConfigInvalid) {
		t.Fatalf("expected CodeConfigInvalid for contradictory host+socket, got %v", err)
	}

	// Invalid TLS mode on unix socket must fail.
	sockBad := config.Defaults().Database
	sockBad.Socket = "/tmp/mariadb.sock"
	sockBad.Name = "appdb"
	sockBad.User = "appuser"
	sockBad.TLSMode = "verify-full"
	if _, err := mariadb.DriverConfig(sockBad); !yerrors.IsCode(err, yerrors.CodeConfigInvalid) {
		t.Fatalf("expected CodeConfigInvalid for TLS on unix socket, got %v", err)
	}
}

func TestParseMariaDBVersion(t *testing.T) {
	v, err := mariadb.ParseMariaDBVersion("13.1.2-MariaDB")
	if err != nil {
		t.Fatalf("ParseMariaDBVersion failed: %v", err)
	}
	if v.Major != 13 || v.Minor != 1 || v.Patch != 2 {
		t.Fatalf("unexpected parsed version: %+v", v)
	}
	if !v.AtLeast(mariadb.Version{Major: 11, Minor: 4, Patch: 0}) {
		t.Fatalf("expected 13.1.2 >= 11.4.0")
	}
	if v.AtLeast(mariadb.Version{Major: 14, Minor: 0, Patch: 0}) {
		t.Fatalf("expected 13.1.2 < 14.0.0")
	}

	// Must reject MySQL servers.
	if _, err := mariadb.ParseMariaDBVersion("8.4.2"); !yerrors.IsCode(err, yerrors.CodeUnsupportedDB) {
		t.Fatalf("expected CodeUnsupportedDB for non-MariaDB server, got %v", err)
	}
}

func TestOpenStartupRedactsPasswordOnError(t *testing.T) {
	cfg := config.Defaults().Database
	cfg.Socket = "/tmp/does-not-exist-yframework-mariadb.sock"
	cfg.TLSMode = "disable"
	cfg.Name = "appdb"
	cfg.User = "appuser"
	cfg.Password = config.Secret("very-secret-pw-999")

	_, err := mariadb.OpenStartup(context.Background(), cfg)
	if !yerrors.IsCode(err, yerrors.CodeDatabase) {
		t.Fatalf("expected CodeDatabase, got %v", err)
	}
	if strings.Contains(err.Error(), "very-secret-pw-999") {
		t.Fatalf("OpenStartup error leaked password: %s", err.Error())
	}
}

func TestRealMariaDBCompatibilityAndDistinctPools(t *testing.T) {
	cfg, db := testdb.RequireDatabase(t)
	ctx := context.Background()

	// Supported baseline must succeed.
	info, err := mariadb.VerifyCompatibility(ctx, db, mariadb.MinSupportedVersion)
	if err != nil {
		t.Fatalf("VerifyCompatibility failed: %v", err)
	}
	if !info.HasAdvisoryLocks || !info.HasSkipLocked {
		t.Fatalf("expected full capabilities, got %+v", info)
	}

	// Higher minimum version must fail with CodeUnsupportedDB and leave zero tables created.
	_, err = mariadb.VerifyCompatibility(ctx, db, mariadb.Version{Major: 99, Minor: 0, Patch: 0})
	if !yerrors.IsCode(err, yerrors.CodeUnsupportedDB) {
		t.Fatalf("expected CodeUnsupportedDB for higher minVersion, got %v", err)
	}
	var tableCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE()`).Scan(&tableCount); err != nil {
		t.Fatalf("count tables: %v", err)
	}
	if tableCount != 0 {
		t.Fatalf("unsupported version check mutated schema (%d tables)", tableCount)
	}

	// Open distinct foreground and background pools with independent limits.
	cfg.Foreground.MaxOpenConns = 12
	cfg.Foreground.MaxIdleConns = 4
	cfg.Background.MaxOpenConns = 3
	cfg.Background.MaxIdleConns = 1

	pools, err := mariadb.OpenPools(ctx, cfg)
	if err != nil {
		t.Fatalf("OpenPools failed: %v", err)
	}
	defer pools.Close()

	if pools.Foreground == pools.Background {
		t.Fatalf("foreground and background pools must be distinct *sql.DB instances")
	}
	if pools.Foreground.Stats().MaxOpenConnections != 12 {
		t.Fatalf("fg max open = %d, want 12", pools.Foreground.Stats().MaxOpenConnections)
	}
	if pools.Background.Stats().MaxOpenConnections != 3 {
		t.Fatalf("bg max open = %d, want 3", pools.Background.Stats().MaxOpenConnections)
	}

	// Invalid background bounds must fail without returning pools.
	badCfg := cfg
	badCfg.Background.MaxIdleConns = 10
	badCfg.Background.MaxOpenConns = 2
	if _, err := mariadb.OpenPools(ctx, badCfg); !yerrors.IsCode(err, yerrors.CodeConfigInvalid) {
		t.Fatalf("expected CodeConfigInvalid for invalid pool bounds, got %v", err)
	}
}
