// Package mariadb provides MariaDB-only connection construction, release and
// capability verification, and separate foreground/background connection pools.
package mariadb

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/BrandonYaniz/yframework/config"
	yerrors "github.com/BrandonYaniz/yframework/errors"
)

// DriverName is the database/sql driver registered for MariaDB connections.
const DriverName = "mysql"

// DriverConfig converts typed yFramework DatabaseConfig into a safe
// go-sql-driver/mysql.Config with proper escaping, UTC timestamps, timeouts,
// and TLS configuration.
func DriverConfig(cfg config.DatabaseConfig) (*mysql.Config, error) {
	hasHost := strings.TrimSpace(cfg.Host) != ""
	hasSocket := strings.TrimSpace(cfg.Socket) != ""
	if hasHost && hasSocket {
		return nil, yerrors.New(yerrors.CodeConfigInvalid, "cannot configure both database host and unix socket")
	}
	if !hasHost && !hasSocket {
		return nil, yerrors.New(yerrors.CodeConfigInvalid, "database host or unix socket is required")
	}
	if strings.TrimSpace(cfg.Name) == "" {
		return nil, yerrors.New(yerrors.CodeConfigInvalid, "database name is required")
	}
	if strings.TrimSpace(cfg.User) == "" {
		return nil, yerrors.New(yerrors.CodeConfigInvalid, "database user is required")
	}

	mc := mysql.NewConfig()
	mc.User = cfg.User
	mc.Passwd = cfg.Password.Raw()
	mc.DBName = cfg.Name
	mc.ParseTime = true
	mc.Loc = time.UTC
	mc.Collation = "utf8mb4_unicode_ci"
	mc.MultiStatements = false
	mc.RejectReadOnly = true
	mc.Timeout = cfg.ConnectTimeout.Duration
	mc.ReadTimeout = cfg.ReadTimeout.Duration
	mc.WriteTimeout = cfg.WriteTimeout.Duration

	if hasSocket {
		mc.Net = "unix"
		mc.Addr = cfg.Socket
	} else {
		port := cfg.Port
		if port <= 0 {
			port = 3306
		}
		mc.Net = "tcp"
		mc.Addr = net.JoinHostPort(cfg.Host, strconv.Itoa(port))
	}

	tlsVal, err := mapTLSMode(cfg.TLSMode, hasSocket)
	if err != nil {
		return nil, err
	}
	mc.TLSConfig = tlsVal

	return mc, nil
}

func mapTLSMode(mode string, isSocket bool) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "preferred":
		if isSocket {
			return "false", nil
		}
		return "preferred", nil
	case "disable":
		return "false", nil
	case "require", "verify-ca", "verify-full":
		if isSocket {
			return "", yerrors.New(yerrors.CodeConfigInvalid, "TLS mode is not supported on unix domain socket connections")
		}
		return "true", nil
	default:
		return "", yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("unsupported MariaDB tls_mode %q", mode))
	}
}

// OpenStartup opens and pings the dedicated single-connection MariaDB handle used
// during startup compatibility verification and migration execution.
func OpenStartup(ctx context.Context, cfg config.DatabaseConfig) (*sql.DB, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	mc, err := DriverConfig(cfg)
	if err != nil {
		return nil, err
	}
	connector, err := mysql.NewConnector(mc)
	if err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed to construct MariaDB connector")
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(5 * time.Minute)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed to connect to MariaDB startup connection")
	}
	return db, nil
}
