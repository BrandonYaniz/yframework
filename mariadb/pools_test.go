package mariadb_test

import (
	"context"
	"testing"

	"github.com/BrandonYaniz/yframework/config"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/mariadb"
)

func TestOpenPoolsRejectsInvalidBoundsAndUnreachableServer(t *testing.T) {
	cfg := config.Defaults().Database
	cfg.Socket = "/tmp/nonexistent-yf-pool.sock"
	cfg.TLSMode = "disable"
	cfg.Name = "appdb"
	cfg.User = "appuser"

	if _, err := mariadb.OpenPools(context.Background(), cfg); !yerrors.IsCode(err, yerrors.CodeDatabase) {
		t.Fatalf("expected CodeDatabase on unreachable server, got %v", err)
	}

	cfg.Foreground.MaxOpenConns = 0
	if _, err := mariadb.OpenPools(context.Background(), cfg); !yerrors.IsCode(err, yerrors.CodeConfigInvalid) {
		t.Fatalf("expected CodeConfigInvalid for zero max_open_conns, got %v", err)
	}
}
