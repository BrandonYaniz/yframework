package server

import (
	"context"
	"html/template"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/BrandonYaniz/yframework/action"
	"github.com/BrandonYaniz/yframework/auth"
	"github.com/BrandonYaniz/yframework/authorization"
	"github.com/BrandonYaniz/yframework/config"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/logging"
	"github.com/BrandonYaniz/yframework/render"
	"github.com/BrandonYaniz/yframework/route"
)

// WidgetAreaRenderer optionally renders named widget areas and instances during HTML rendering.
type WidgetAreaRenderer interface {
	RenderArea(ctx context.Context, areaName string, routeID string, ancestors []string, handlerID, actionName, actionKind string, assets *render.AssetSet) (template.HTML, error)
	RenderInstance(ctx context.Context, instanceName string, assets *render.AssetSet) (template.HTML, error)
}

// Options wires the explicit typed dependencies for the yFramework HTTP server.
type Options struct {
	Config        *config.Config
	Logger        logging.Logger
	Auth          *auth.Service
	Authorization *authorization.Checker
	Actions       *action.Registry
	Renderers     *render.Registry
	Routes        *route.SnapshotHolder
	Widgets       WidgetAreaRenderer
	HealthHandler http.Handler
}

// Server serves HTTP over an application-configured Unix domain socket with
// readiness gating, cross-origin protection, identity resolution, and typed dispatch.
type Server struct {
	cfg           *config.Config
	logger        logging.Logger
	authSvc       *auth.Service
	authz         *authorization.Checker
	actions       *action.Registry
	renderers     *render.Registry
	routes        *route.SnapshotHolder
	widgets       WidgetAreaRenderer
	healthHandler http.Handler
	cop           *http.CrossOriginProtection
	ready         atomic.Bool
	httpServer    *http.Server
	listener      *UnixListener
}

// New constructs a Server ready to be bound via ListenAndServe or tested via Handler().
func New(opts Options) (*Server, error) {
	if opts.Config == nil {
		return nil, yerrors.New(yerrors.CodeConfigInvalid, "server requires validated configuration")
	}
	if opts.Actions == nil || opts.Renderers == nil || opts.Routes == nil {
		return nil, yerrors.New(yerrors.CodeComposition, "server requires actions, renderers, and route snapshot holder")
	}
	cop, err := NewCrossOriginProtection(opts.Config.Server.PublicOrigin, opts.Config.Auth.ApprovedOrigins)
	if err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeConfigInvalid, "failed configuring cross-origin protection")
	}

	s := &Server{
		cfg:           opts.Config,
		logger:        opts.Logger,
		authSvc:       opts.Auth,
		authz:         opts.Authorization,
		actions:       opts.Actions,
		renderers:     opts.Renderers,
		routes:        opts.Routes,
		widgets:       opts.Widgets,
		healthHandler: opts.HealthHandler,
		cop:           cop,
	}
	s.httpServer = &http.Server{
		Handler:           s,
		ReadHeaderTimeout: opts.Config.Server.ReadHeaderTimeout.Duration,
		ReadTimeout:       opts.Config.Server.ReadTimeout.Duration,
		WriteTimeout:      opts.Config.Server.WriteTimeout.Duration,
	}
	return s, nil
}

// SetReady toggles whether the server accepts normal traffic (false returns HTTP 503).
func (s *Server) SetReady(ready bool) {
	s.ready.Store(ready)
}

// IsReady reports the current readiness gate state.
func (s *Server) IsReady() bool {
	return s.ready.Load()
}

// Bind validates and binds the configured Unix domain socket without accepting traffic yet.
func (s *Server) Bind() error {
	ln, err := BindUnixSocket(s.cfg.Server.SocketPath, s.cfg.Server.SocketMode)
	if err != nil {
		return err
	}
	s.listener = ln
	return nil
}

// Serve begins accepting HTTP requests on the previously bound Unix domain socket.
func (s *Server) Serve() error {
	if s.listener == nil {
		if err := s.Bind(); err != nil {
			return err
		}
	}
	err := s.httpServer.Serve(s.listener)
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

// Shutdown disables readiness (QUIESCE), drains active HTTP requests within ctx,
// and performs ownership-safe Unix socket cleanup.
func (s *Server) Shutdown(ctx context.Context) error {
	s.SetReady(false)
	err := s.httpServer.Shutdown(ctx)
	if s.listener != nil {
		_ = s.listener.Close()
		s.listener = nil
	}
	return err
}

// ServeHTTP executes the full yFramework HTTP request pipeline.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	// Allow minimal liveness/readiness health endpoint before readiness gating if configured.
	if s.healthHandler != nil && (r.URL.Path == "/healthz" || r.URL.Path == "/readyz") {
		s.healthHandler.ServeHTTP(w, r)
		return
	}

	reqID := auth.NewPublicID()
	traceID := auth.NewPublicID()
	ctx := logging.WithTraceID(logging.WithRequestID(r.Context(), reqID), traceID)
	r = r.WithContext(ctx)
	w.Header().Set("X-Request-Id", reqID)

	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	defer func() {
		if s.logger != nil {
			s.logger.Info(ctx, "request.completed", "http request completed",
				logging.String("method", r.Method),
				logging.String("path", r.URL.Path),
				logging.Int("status", rec.status),
				logging.DurationUS("duration_us", time.Since(start)),
				logging.Int("response_bytes", rec.bytes),
			)
		}
	}()

	// Enforce readiness gate (binding the socket alone never accepts normal requests).
	if !s.ready.Load() {
		s.writeFallbackError(ctx, rec, "json", yerrors.New(yerrors.CodeUnavailable, "service is not ready"))
		return
	}

	// Enforce bounded request body limit.
	if s.cfg.Server.MaxBodyBytes > 0 && r.Body != nil {
		r.Body = http.MaxBytesReader(rec, r.Body, s.cfg.Server.MaxBodyBytes)
	}

	// Step 1: Match path before method selection (produces 405 on unsupported method).
	snap := s.routes.Current()
	match := snap.Match(r.Method, r.URL.Path)
	if !match.MatchedPath {
		s.writeFallbackError(ctx, rec, preferredErrorRenderer(r), yerrors.New(yerrors.CodeNotFound, "route not found"))
		return
	}
	if match.Handler == nil {
		rec.Header().Set("Allow", strings.Join(match.AllowedMethods, ", "))
		s.writeFallbackError(ctx, rec, preferredErrorRenderer(r), yerrors.New(yerrors.CodeMethodNotAllowed, "method not allowed"))
		return
	}
	handler := *match.Handler

	// Step 2: Establish trusted framework identity from cookie and/or Authorization Bearer headers.
	identity, usedCookieAuth, authErr := s.authenticateRequest(ctx, r)
	if authErr != nil {
		s.writeFallbackError(ctx, rec, handler.RendererName, authErr)
		return
	}
	if identity != nil {
		ctx = auth.WithIdentity(ctx, identity)
		if identity.User != nil {
			ctx = logging.WithUserID(ctx, identity.User.UserID)
		}
		r = r.WithContext(ctx)
	}

	// Step 3: Cross-Origin / CSRF protection for unsafe browser requests.
	// Explicit bearer-token-only API requests are exempt; cookie-authenticated browser requests are always checked.
	isUnsafeMethod := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
	hasBearerOnly := !usedCookieAuth && strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization"))), "bearer ")
	if isUnsafeMethod && !hasBearerOnly {
		if err := s.cop.Check(r); err != nil {
			s.writeFallbackError(ctx, rec, handler.RendererName, yerrors.Wrap(err, yerrors.CodeForbidden, "cross-origin request blocked"))
			return
		}
	}

	// Step 4: Coarse route access policy and permission enforcement.
	if s.authz != nil {
		if err := s.authz.Authorize(ctx, identity, handler.AccessPolicy, handler.RecentAuthRequired, handler.Permissions...); err != nil {
			s.writeFallbackError(ctx, rec, handler.RendererName, err)
			return
		}
	} else if handler.AccessPolicy != authorization.PolicyPublic {
		s.writeFallbackError(ctx, rec, handler.RendererName, yerrors.New(yerrors.CodeForbidden, "authorization service unavailable"))
		return
	}

	// Step 5: Declarative input mapping & optional bounded JSON body read.
	mappedInputs, err := route.ResolveInputs(handler, r, match.Params, identity)
	if err != nil {
		s.writeFallbackError(ctx, rec, handler.RendererName, err)
		return
	}

	var rawBody []byte
	if r.Body != nil && isUnsafeMethod && strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		rawBody, err = io.ReadAll(r.Body)
		if err != nil {
			s.writeFallbackError(ctx, rec, handler.RendererName, yerrors.Wrap(err, yerrors.CodeInvalidInput, "failed reading request body"))
			return
		}
	}

	// Step 6: Execute typed action.
	boundAct, ok := s.actions.Get(handler.ActionName)
	if !ok {
		s.writeFallbackError(ctx, rec, handler.RendererName, yerrors.New(yerrors.CodeInternal, "configured action not found"))
		return
	}
	result, err := boundAct.Execute(ctx, mappedInputs, rawBody)
	if err != nil {
		s.writeFallbackError(ctx, rec, handler.RendererName, err)
		return
	}

	// Step 7: Render presentation-neutral action output through selected renderer.
	rend, ok := s.renderers.Get(handler.RendererName)
	if !ok {
		s.writeFallbackError(ctx, rec, "json", yerrors.New(yerrors.CodeInternal, "configured renderer not found"))
		return
	}

	assets := render.NewAssetSet()
	ancestors := snap.AncestorIDs(match.Route.RouteID)
	viewName := handler.ViewName
	if viewName == "" {
		viewName = boundAct.Meta.DefaultView
	}

	page := render.PageContext{
		SiteName:  s.cfg.Application.Name,
		RouteName: match.Route.Name,
		RoutePath: match.Route.Path,
		View:      viewName,
		Layout:    handler.LayoutName,
		RequestID: reqID,
		TraceID:   traceID,
		Identity:  identity,
		Assets:    assets,
		Content:   result,
	}
	if s.widgets != nil {
		page.AreaRender = func(areaName string) (template.HTML, error) {
			return s.widgets.RenderArea(ctx, areaName, match.Route.RouteID, ancestors, handler.HandlerID, handler.ActionName, string(handler.ActionKind), assets)
		}
		page.WidgetRender = func(instanceName string) (template.HTML, error) {
			return s.widgets.RenderInstance(ctx, instanceName, assets)
		}
	}

	if err := rend.Render(ctx, rec, http.StatusOK, page); err != nil {
		if s.logger != nil {
			s.logger.Error(ctx, "render.failed", "response rendering failed", logging.Err(err))
		}
	}
}

func (s *Server) authenticateRequest(ctx context.Context, r *http.Request) (*auth.RequestIdentity, bool, error) {
	if s.authSvc == nil {
		return nil, false, nil
	}
	var id auth.RequestIdentity
	hasAny := false
	usedCookie := false

	// 1. Browser session cookie.
	cookieName := s.cfg.Auth.SessionCookieName
	if cookieName == "" {
		cookieName = "__Host-yf_session"
	}
	if c, err := r.Cookie(cookieName); err == nil && c.Value != "" {
		u, err := s.authSvc.AuthenticateSession(ctx, c.Value)
		if err != nil {
			return nil, true, err
		}
		id.User = u
		hasAny = true
		usedCookie = true
	}

	// 2. Authorization: Bearer <token> (user personal token yfu_ or application token yfa_).
	if authzHdr := strings.TrimSpace(r.Header.Get("Authorization")); authzHdr != "" {
		parts := strings.SplitN(authzHdr, " ", 2)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
			return nil, usedCookie, yerrors.New(yerrors.CodeUnauthorized, "malformed Authorization header")
		}
		rawTok := strings.TrimSpace(parts[1])
		switch {
		case strings.HasPrefix(rawTok, auth.TokenPrefixApplication):
			appID, err := s.authSvc.AuthenticateApplicationToken(ctx, rawTok)
			if err != nil {
				return nil, usedCookie, err
			}
			id.Application = appID
			hasAny = true
		case strings.HasPrefix(rawTok, auth.TokenPrefixSession):
			u, err := s.authSvc.AuthenticateSession(ctx, rawTok)
			if err != nil {
				return nil, usedCookie, err
			}
			id.User = u
			hasAny = true
		default:
			u, err := s.authSvc.AuthenticateUserToken(ctx, rawTok)
			if err != nil {
				return nil, usedCookie, err
			}
			id.User = u
			hasAny = true
		}
	}

	// 3. Optional secondary installation token header for anonymous ingestion (application + installation).
	if instTok := strings.TrimSpace(r.Header.Get("X-Installation-Token")); instTok != "" {
		inst, err := s.authSvc.AuthenticateInstallationToken(ctx, instTok)
		if err != nil {
			return nil, usedCookie, err
		}
		id.Installation = inst
		hasAny = true
	}

	if !hasAny {
		return nil, usedCookie, nil
	}
	return &id, usedCookie, nil
}

func (s *Server) writeFallbackError(ctx context.Context, w http.ResponseWriter, rendererName string, err error) {
	if r, ok := s.renderers.Get(rendererName); ok {
		_ = r.RenderError(ctx, w, err)
		return
	}
	if r, ok := s.renderers.Get("json"); ok {
		_ = r.RenderError(ctx, w, err)
		return
	}
	_ = render.NewJSONRenderer().RenderError(ctx, w, err)
}

func preferredErrorRenderer(r *http.Request) string {
	if strings.Contains(r.Header.Get("Accept"), "text/html") {
		return "html"
	}
	return "json"
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(p []byte) (int, error) {
	n, err := s.ResponseWriter.Write(p)
	s.bytes += n
	return n, err
}
