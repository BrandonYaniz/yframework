package testapp_test

import (
	"bytes"
	"context"
	"reflect"
	"testing"

	"github.com/BrandonYaniz/yframework/config"
	"github.com/BrandonYaniz/yframework/internal/testapp"
	"github.com/BrandonYaniz/yframework/internal/testdb"
	"github.com/BrandonYaniz/yframework/logging"
)

func TestPublicConsumerCompositionAndRealMariaDBMigration(t *testing.T) {
	dbCfg, db := testdb.RequireDatabase(t)

	cfg := config.Defaults()
	cfg.Application.Name = "testapp"
	cfg.Server.SocketPath = "/tmp/testapp.sock"
	cfg.Server.PublicOrigin = "https://example.com"
	cfg.Database = dbCfg

	var logBuf bytes.Buffer
	logger := logging.NewStructuredLogger(logging.Options{
		Service: "testapp",
		Level:   logging.LevelInfo,
		Output:  &logBuf,
	})

	app, articles, comments, err := testapp.Compose(&cfg, logger)
	if err != nil {
		t.Fatalf("Compose failed: %v", err)
	}

	// Verify deterministic dependency-first order.
	if got := app.ComponentOrder(); !reflect.DeepEqual(got, []string{"articles", "comments"}) {
		t.Fatalf("ComponentOrder = %v, want [articles comments]", got)
	}

	// Verify typed cross-component injection works without service locator.
	if !articles.Exists(1) {
		t.Fatalf("expected article 1 to exist")
	}

	// Verify synchronous event bus delivers to component subscriber.
	if errs := app.Events().Publish(context.Background(), "article.published", "First Post"); len(errs) != 0 {
		t.Fatalf("Publish returned errors: %v", errs)
	}
	if got := comments.Notifications(); !reflect.DeepEqual(got, []string{"First Post"}) {
		t.Fatalf("comments notifications = %v, want [First Post]", got)
	}

	// Non-mutating ValidateDatabase on clean DB reports 3 pending migrations and does not create tables.
	ctx := context.Background()
	vrep, err := app.ValidateDatabase(ctx)
	if err != nil {
		t.Fatalf("ValidateDatabase failed: %v", err)
	}
	if vrep.HistoryExists || vrep.PendingCount != 3 {
		t.Fatalf("unexpected ValidateDatabase report: %+v", vrep)
	}

	// Migrate applies application -> articles -> comments (with FK from comments to articles!).
	report, err := app.Migrate(ctx)
	if err != nil {
		t.Fatalf("Migrate failed: %v", err)
	}
	if len(report.Applied) != 3 {
		t.Fatalf("expected 3 applied migrations, got %d", len(report.Applied))
	}

	// Prove real tables and foreign key work in MariaDB.
	if _, err := db.ExecContext(ctx, `INSERT INTO testapp_articles (title) VALUES ('Hello')`); err != nil {
		t.Fatalf("insert article: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO testapp_comments (article_id, body) VALUES (1, 'Great post')`); err != nil {
		t.Fatalf("insert comment with FK: %v", err)
	}
}
