package testapp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/BrandonYaniz/yframework/application"
	"github.com/BrandonYaniz/yframework/auth"
	"github.com/BrandonYaniz/yframework/config"
	"github.com/BrandonYaniz/yframework/internal/testapp"
	"github.com/BrandonYaniz/yframework/internal/testdb"
	"github.com/BrandonYaniz/yframework/logging"
	"github.com/BrandonYaniz/yframework/widget"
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

	if got := app.ComponentOrder(); !reflect.DeepEqual(got, []string{"articles", "comments"}) {
		t.Fatalf("ComponentOrder = %v, want [articles comments]", got)
	}
	if !articles.Exists(1) {
		t.Fatalf("expected article 1 to exist")
	}

	if errs := app.Events().Publish(context.Background(), "article.published", "First Post"); len(errs) != 0 {
		t.Fatalf("Publish returned errors: %v", errs)
	}
	if got := comments.Notifications(); !reflect.DeepEqual(got, []string{"First Post"}) {
		t.Fatalf("comments notifications = %v, want [First Post]", got)
	}

	ctx := context.Background()
	vrep, err := app.ValidateDatabase(ctx)
	if err != nil {
		t.Fatalf("ValidateDatabase failed: %v", err)
	}
	// 7 framework migrations + 1 app migration + 2 component migrations = 10 pending.
	if vrep.HistoryExists || vrep.PendingCount != 10 {
		t.Fatalf("unexpected ValidateDatabase report: %+v", vrep)
	}

	report, err := app.Migrate(ctx)
	if err != nil {
		t.Fatalf("Migrate failed: %v", err)
	}
	if len(report.Applied) != 10 {
		t.Fatalf("expected 10 applied migrations, got %d", len(report.Applied))
	}

	if _, err := db.ExecContext(ctx, `INSERT INTO testapp_articles (title) VALUES ('Hello')`); err != nil {
		t.Fatalf("insert article: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO testapp_comments (article_id, body) VALUES (1, 'Great post')`); err != nil {
		t.Fatalf("insert comment with FK: %v", err)
	}
}

func TestEndToEndVerticalSliceOverRealUnixSocketAndMariaDB(t *testing.T) {
	dbCfg, db := testdb.RequireDatabase(t)
	ctx := context.Background()

	sockDir, err := os.MkdirTemp("/tmp", "yf-e2e-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "app.sock")

	cfg := config.Defaults()
	cfg.Application.Name = "testapp"
	cfg.Server.SocketPath = sockPath
	cfg.Server.SocketMode = "0660"
	cfg.Server.PublicOrigin = "https://www.archivenine.com"
	cfg.Auth.WebAuthnRPID = "archivenine.com"
	cfg.Auth.ApprovedOrigins = []string{"https://www.archivenine.com"}
	cfg.Database = dbCfg

	var logBuf bytes.Buffer
	logger := logging.NewStructuredLogger(logging.Options{
		Service: "testapp",
		Level:   logging.LevelInfo,
		Output:  &logBuf,
	})

	app, _, _, err := testapp.Compose(&cfg, logger)
	if err != nil {
		t.Fatalf("Compose: %v", err)
	}

	// 1. Run migrations so framework_routes, auth, widgets, settings tables exist.
	if _, err := app.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	// 2. Seed MariaDB routes:
	//    - GET /articles/{slug} -> public HTML view
	//    - POST /api/articles   -> user-authenticated JSON command requiring articles.write
	routeHTMLID := auth.NewPublicID()
	res, err := db.ExecContext(ctx, `INSERT INTO framework_routes (route_id, name, path, enabled) VALUES (?, 'articles.view', '/articles/{slug}', 1)`, routeHTMLID)
	if err != nil {
		t.Fatal(err)
	}
	rHTMLInternalID, _ := res.LastInsertId()
	res, err = db.ExecContext(ctx,
		`INSERT INTO framework_route_handlers (handler_id, route_internal_id, method, action_name, action_kind, renderer_name, view_name, access_policy, enabled)
		 VALUES (?, ?, 'GET', 'articles.view', 'query', 'html', 'views/article.html', 'public', 1)`,
		auth.NewPublicID(), rHTMLInternalID,
	)
	if err != nil {
		t.Fatal(err)
	}
	hHTMLInternalID, _ := res.LastInsertId()
	_, err = db.ExecContext(ctx,
		`INSERT INTO framework_route_input_mappings (handler_internal_id, destination, source_type, source_name, required)
		 VALUES (?, 'slug', 'path', 'slug', 1)`,
		hHTMLInternalID,
	)
	if err != nil {
		t.Fatal(err)
	}

	routeAPIID := auth.NewPublicID()
	res, err = db.ExecContext(ctx, `INSERT INTO framework_routes (route_id, name, path, enabled) VALUES (?, 'api.articles.create', '/api/articles', 1)`, routeAPIID)
	if err != nil {
		t.Fatal(err)
	}
	rAPIInternalID, _ := res.LastInsertId()
	res, err = db.ExecContext(ctx,
		`INSERT INTO framework_route_handlers (handler_id, route_internal_id, method, action_name, action_kind, renderer_name, access_policy, enabled)
		 VALUES (?, ?, 'POST', 'articles.create', 'command', 'json', 'user', 1)`,
		auth.NewPublicID(), rAPIInternalID,
	)
	if err != nil {
		t.Fatal(err)
	}
	hAPIInternalID, _ := res.LastInsertId()
	_, err = db.ExecContext(ctx, `INSERT INTO framework_route_handler_permissions (handler_internal_id, permission_name) VALUES (?, 'articles.write')`, hAPIInternalID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx,
		`INSERT INTO framework_route_input_mappings (handler_internal_id, destination, source_type, source_name, required)
		 VALUES (?, 'user_id', 'user_identity', 'user_id', 1)`,
		hAPIInternalID,
	)
	if err != nil {
		t.Fatal(err)
	}

	// 3. Compile widget snapshot for sidebar area.
	widgetSnap, err := widget.Compile(
		app.Widgets(),
		[]string{"sidebar"},
		[]widget.Instance{{WidgetID: "w1", WidgetName: "articles.recent", InstanceName: "recent-box", Enabled: true}},
		[]widget.Placement{{PlacementID: "p1", AreaName: "sidebar", InstanceName: "recent-box", Position: 1, Enabled: true}},
	)
	if err != nil {
		t.Fatalf("widget.Compile: %v", err)
	}

	// 4. Start live runtime over real Unix domain socket.
	rt, err := app.StartRuntime(ctx, application.RuntimeOptions{
		SkipAutoMigrate: true,
		WidgetSnapshot:  widgetSnap,
	})
	if err != nil {
		t.Fatalf("StartRuntime: %v", err)
	}
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- rt.Server.Serve()
	}()
	t.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = rt.Shutdown(shutCtx)
		<-serveErr
	})

	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return net.DialTimeout("unix", sockPath, 2*time.Second)
			},
		},
	}

	// Before SetReady(true), requests over the bound Unix socket return 503.
	resp, err := client.Get("http://unix/articles/hello-world")
	if err != nil {
		t.Fatalf("UDS GET before ready: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 before readiness, got %d", resp.StatusCode)
	}

	rt.Server.SetReady(true)

	// 5. Public HTML route over UDS renders layout + action output + widget area!
	resp, err = client.Get("http://unix/articles/hello-world")
	if err != nil {
		t.Fatalf("UDS GET /articles/hello-world: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	body := string(bodyBytes)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "<h1>Hello World</h1>") || !strings.Contains(body, "Recent Stories") {
		t.Fatalf("unexpected HTML response (%d): %s", resp.StatusCode, body)
	}

	// 6. Wrong method on matched route -> HTTP 405 with Allow header.
	req405, _ := http.NewRequest(http.MethodDelete, "http://unix/articles/hello-world", nil)
	resp, err = client.Do(req405)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "GET" {
		t.Fatalf("expected 405 Allow: GET, got %d Allow=%q", resp.StatusCode, resp.Header.Get("Allow"))
	}

	// 7. Create user + personal bearer token + browser session.
	user, err := rt.Auth.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Now().UTC().Add(24 * time.Hour)
	userTok, err := rt.Auth.CreateUserToken(ctx, user.UserID, "api", &exp)
	if err != nil {
		t.Fatal(err)
	}
	_, sessTok, err := rt.Auth.CreateSession(ctx, user.UserID)
	if err != nil {
		t.Fatal(err)
	}

	// 7a. Unauthenticated POST /api/articles -> 401.
	reqUnauth, _ := http.NewRequest(http.MethodPost, "http://unix/api/articles", strings.NewReader(`{"slug":"new","title":"New"}`))
	reqUnauth.Header.Set("Content-Type", "application/json")
	reqUnauth.Header.Set("Sec-Fetch-Site", "same-origin")
	reqUnauth.Header.Set("Origin", "https://www.archivenine.com")
	resp, err = client.Do(reqUnauth)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", resp.StatusCode)
	}

	// 7b. Cookie-authenticated cross-site POST -> 403 CSRF blocked!
	reqCSRF, _ := http.NewRequest(http.MethodPost, "http://unix/api/articles", strings.NewReader(`{"slug":"evil","title":"Evil"}`))
	reqCSRF.Header.Set("Content-Type", "application/json")
	reqCSRF.Header.Set("Sec-Fetch-Site", "cross-site")
	reqCSRF.Header.Set("Origin", "https://evil.example")
	reqCSRF.AddCookie(&http.Cookie{Name: cfg.Auth.SessionCookieName, Value: sessTok.RawToken})
	resp, err = client.Do(reqCSRF)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF block, got %d", resp.StatusCode)
	}

	// 7c. Bearer token without articles.write permission -> 403 deny-by-default!
	reqDenied, _ := http.NewRequest(http.MethodPost, "http://unix/api/articles", strings.NewReader(`{"slug":"new","title":"New"}`))
	reqDenied.Header.Set("Content-Type", "application/json")
	reqDenied.Header.Set("Authorization", "Bearer "+userTok.RawToken)
	resp, err = client.Do(reqDenied)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without articles.write, got %d", resp.StatusCode)
	}

	// 7d. Grant articles.write -> revision cache immediately invalidated -> POST succeeds with 200 JSON!
	if err := rt.Authz.GrantUserPermission(ctx, user.UserID, "articles.write"); err != nil {
		t.Fatal(err)
	}
	reqOK, _ := http.NewRequest(http.MethodPost, "http://unix/api/articles", strings.NewReader(`{"slug":"second-post","title":"Second Post"}`))
	reqOK.Header.Set("Content-Type", "application/json")
	reqOK.Header.Set("Authorization", "Bearer "+userTok.RawToken)
	resp, err = client.Do(reqOK)
	if err != nil {
		t.Fatal(err)
	}
	createdBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after grant, got %d: %s", resp.StatusCode, string(createdBytes))
	}
	var out testapp.ArticleViewOutput
	if err := json.Unmarshal(createdBytes, &out); err != nil || out.Slug != "second-post" || out.Title != "Second Post" {
		t.Fatalf("unexpected JSON response: %s (err=%v)", string(createdBytes), err)
	}

	// 8. Verify newly created article is immediately viewable via HTML route!
	resp, err = client.Get("http://unix/articles/second-post")
	if err != nil {
		t.Fatal(err)
	}
	html2, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(html2), "<h1>Second Post</h1>") {
		t.Fatalf("expected created article rendered in HTML, got (%d): %s", resp.StatusCode, string(html2))
	}
}
