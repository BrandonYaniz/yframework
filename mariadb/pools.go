package mariadb

import (
	"context"
	"database/sql"
	stderrors "errors"

	"github.com/go-sql-driver/mysql"

	"github.com/BrandonYaniz/yframework/config"
	yerrors "github.com/BrandonYaniz/yframework/errors"
)

// Pools holds the distinct foreground and background MariaDB connection pools
// constructed after startup migrations complete. Pools are injected explicitly
// into framework services rather than accessed through a global service locator.
type Pools struct {
	Foreground *sql.DB
	Background *sql.DB
}

// OpenPools constructs separate foreground and background MariaDB pools against
// the same configured database, verifies both with PingContext, and cleans up
// partially constructed pools on any error.
func OpenPools(ctx context.Context, cfg config.DatabaseConfig) (*Pools, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validatePoolBounds("foreground", cfg.Foreground); err != nil {
		return nil, err
	}
	if err := validatePoolBounds("background", cfg.Background); err != nil {
		return nil, err
	}

	fg, err := openSinglePool(ctx, cfg, cfg.Foreground, "foreground")
	if err != nil {
		return nil, err
	}

	bg, err := openSinglePool(ctx, cfg, cfg.Background, "background")
	if err != nil {
		_ = fg.Close()
		return nil, err
	}

	return &Pools{
		Foreground: fg,
		Background: bg,
	}, nil
}

// Close closes both foreground and background pools, returning any combined error.
func (p *Pools) Close() error {
	if p == nil {
		return nil
	}
	var errs []error
	if p.Foreground != nil {
		if err := p.Foreground.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if p.Background != nil {
		if err := p.Background.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return stderrors.Join(errs...)
}

func validatePoolBounds(name string, pc config.PoolConfig) error {
	if pc.MaxOpenConns <= 0 {
		return yerrors.New(yerrors.CodeConfigInvalid, name+" pool max_open_conns must be positive")
	}
	if pc.MaxIdleConns < 0 {
		return yerrors.New(yerrors.CodeConfigInvalid, name+" pool max_idle_conns must be non-negative")
	}
	if pc.MaxIdleConns > pc.MaxOpenConns {
		return yerrors.New(yerrors.CodeConfigInvalid, name+" pool max_idle_conns cannot exceed max_open_conns")
	}
	return nil
}

func openSinglePool(ctx context.Context, cfg config.DatabaseConfig, pc config.PoolConfig, label string) (*sql.DB, error) {
	mc, err := DriverConfig(cfg)
	if err != nil {
		return nil, err
	}
	connector, err := mysql.NewConnector(mc)
	if err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed to create MariaDB "+label+" pool connector")
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(pc.MaxOpenConns)
	db.SetMaxIdleConns(pc.MaxIdleConns)
	db.SetConnMaxLifetime(pc.ConnMaxLifetime.Duration)
	db.SetConnMaxIdleTime(pc.ConnMaxIdleTime.Duration)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed to ping MariaDB "+label+" pool")
	}
	return db, nil
}
