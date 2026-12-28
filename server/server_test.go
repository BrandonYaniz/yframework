package server_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BrandonYaniz/yframework/action"
	"github.com/BrandonYaniz/yframework/authorization"
	"github.com/BrandonYaniz/yframework/config"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/render"
	"github.com/BrandonYaniz/yframework/route"
	"github.com/BrandonYaniz/yframework/server"
)

func TestUnixSocketStaleCleanupLiveRefusalAndOwnershipCleanup(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "yf-sock-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "app.sock")

	// 1. Refuse regular non-socket file.
	regular := filepath.Join(dir, "not_a_socket")
	if err := os.WriteFile(regular, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := server.BindUnixSocket(regular, "0660"); !yerrors.IsCode(err, yerrors.CodeConflict) {
		t.Fatalf("expected CodeConflict for non-socket file, got %v", err)
	}

	// 2. Bind fresh socket; second bind on live socket must fail!
	ln1, err := server.BindUnixSocket(sock, "0660")
	if err != nil {
		t.Fatalf("BindUnixSocket 1 failed: %v", err)
	}
	if _, err := server.BindUnixSocket(sock, "0660"); !yerrors.IsCode(err, yerrors.CodeConflict) {
		_ = ln1.Close()
		t.Fatalf("expected CodeConflict on live socket, got %v", err)
	}
	if err := ln1.Close(); err != nil {
		t.Fatalf("Close ln1: %v", err)
	}
	// Ownership-safe Close should have removed the socket file.
	if _, err := os.Lstat(sock); !os.IsNotExist(err) {
		t.Fatalf("expected socket removed on Close")
	}

	// 3. Stale socket (bound then unlinked-free raw unix listener closed without removing file).
	rawLn, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	// Go's UnixListener unlinks on Close by default; prevent unlink to simulate a crashed process leaving a stale socket.
	rawLn.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = rawLn.Close()

	ln2, err := server.BindUnixSocket(sock, "0660")
	if err != nil {
		t.Fatalf("BindUnixSocket failed to recover confirmed stale socket: %v", err)
	}
	_ = ln2.Close()
}

func TestReadinessGate405AndCrossOriginProtection(t *testing.T) {
	cfg := config.Defaults()
	cfg.Application.Name = "ycms"
	cfg.Server.SocketPath = filepath.Join(t.TempDir(), "s.sock")
	cfg.Server.PublicOrigin = "https://www.archivenine.com"
	cfg.Database.Host = "127.0.0.1"
	cfg.Database.Name = "db"
	cfg.Database.User = "u"

	actReg := action.NewRegistry()
	_ = action.Register(actReg, action.Metadata{Name: "ping.get", Owner: "core", Kind: action.KindQuery}, action.Func[struct{}, map[string]string](func(ctx context.Context, _ struct{}) (map[string]string, error) {
		return map[string]string{"ok": "yes"}, nil
	}))
	_ = action.Register(actReg, action.Metadata{Name: "ping.post", Owner: "core", Kind: action.KindCommand}, action.Func[struct{}, map[string]string](func(ctx context.Context, _ struct{}) (map[string]string, error) {
		return map[string]string{"posted": "yes"}, nil
	}))
	actReg.Freeze()

	permReg := authorization.NewRegistry()
	permReg.Freeze()

	rendReg := render.NewRegistry()
	_ = rendReg.Register(render.NewJSONRenderer())
	rendReg.Freeze()

	snap, err := route.Compile([]route.Definition{
		{
			RouteID: "r1",
			Name:    "ping",
			Path:    "/ping",
			Enabled: true,
			Handlers: []route.HandlerDefinition{
				{HandlerID: "h1", Method: http.MethodGet, ActionName: "ping.get", ActionKind: action.KindQuery, RendererName: "json", AccessPolicy: authorization.PolicyPublic, Enabled: true},
				{HandlerID: "h2", Method: http.MethodPost, ActionName: "ping.post", ActionKind: action.KindCommand, RendererName: "json", AccessPolicy: authorization.PolicyPublic, Enabled: true},
			},
		},
	}, route.CompilerOptions{Actions: actReg, Permissions: permReg, RendererNames: rendReg.Names()})
	if err != nil {
		t.Fatal(err)
	}
	holder := &route.SnapshotHolder{}
	holder.Swap(snap)

	srv, err := server.New(server.Options{
		Config:    &cfg,
		Actions:   actReg,
		Renderers: rendReg,
		Routes:    holder,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Not ready -> HTTP 503.
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ping", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 before SetReady(true), got %d", rec.Code)
	}

	srv.SetReady(true)

	// Valid GET -> 200 JSON.
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ping", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":"yes"`) {
		t.Fatalf("GET /ping got %d %s", rec.Code, rec.Body.String())
	}

	// Unsupported method -> 405 with Allow header.
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/ping", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") == "" {
		t.Fatalf("DELETE /ping expected 405 with Allow header, got %d Allow=%q", rec.Code, rec.Header().Get("Allow"))
	}

	// Cross-origin POST with untrusted Origin/Sec-Fetch-Site MUST be blocked with 403!
	reqEvil := httptest.NewRequest(http.MethodPost, "/ping", nil)
	reqEvil.Header.Set("Sec-Fetch-Site", "cross-site")
	reqEvil.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, reqEvil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST should be blocked with 403, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Same-origin POST succeeds.
	reqOK := httptest.NewRequest(http.MethodPost, "/ping", nil)
	reqOK.Header.Set("Sec-Fetch-Site", "same-origin")
	reqOK.Header.Set("Origin", "https://www.archivenine.com")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, reqOK)
	if rec.Code != http.StatusOK {
		t.Fatalf("same-origin POST expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
}
