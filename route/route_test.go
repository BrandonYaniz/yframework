package route_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/BrandonYaniz/yframework/action"
	"github.com/BrandonYaniz/yframework/authorization"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/route"
)

type viewIn struct {
	Slug string `json:"slug"`
}
type viewOut struct {
	Slug string `json:"slug"`
}

func newTestCompilerOpts() route.CompilerOptions {
	actReg := action.NewRegistry()
	_ = action.Register(actReg, action.Metadata{Name: "articles.view", Owner: "articles", Kind: action.KindQuery}, action.Func[viewIn, viewOut](func(ctx context.Context, in viewIn) (viewOut, error) {
		return viewOut{Slug: in.Slug}, nil
	}))
	_ = action.Register(actReg, action.Metadata{Name: "articles.featured", Owner: "articles", Kind: action.KindQuery}, action.Func[struct{}, viewOut](func(ctx context.Context, in struct{}) (viewOut, error) {
		return viewOut{Slug: "featured"}, nil
	}))
	_ = action.Register(actReg, action.Metadata{Name: "articles.create", Owner: "articles", Kind: action.KindCommand}, action.Func[viewIn, viewOut](func(ctx context.Context, in viewIn) (viewOut, error) {
		return viewOut{Slug: in.Slug}, nil
	}))
	actReg.Freeze()

	permReg := authorization.NewRegistry()
	_ = permReg.Register(authorization.PermissionDefinition{Name: "articles.read", Owner: "articles", AllowForApplications: true})
	_ = permReg.Register(authorization.PermissionDefinition{Name: "articles.write", Owner: "articles", AllowForApplications: false})
	permReg.Freeze()

	return route.CompilerOptions{
		Actions:       actReg,
		Permissions:   permReg,
		RendererNames: []string{"json", "html"},
	}
}

func TestRouteLiteralPrecedence405AndNamedURLs(t *testing.T) {
	opts := newTestCompilerOpts()
	snap, err := route.Compile([]route.Definition{
		{
			RouteID: "r-root",
			Name:    "articles.index",
			Path:    "/articles",
			Enabled: true,
			Handlers: []route.HandlerDefinition{
				{HandlerID: "h-1", Method: http.MethodPost, ActionName: "articles.create", ActionKind: action.KindCommand, RendererName: "json", AccessPolicy: authorization.PolicyUser, Permissions: []authorization.Permission{"articles.write"}, Enabled: true},
			},
		},
		{
			RouteID:       "r-param",
			Name:          "articles.view",
			Path:          "/articles/{slug}/", // Trailing slash normalized
			ParentRouteID: "r-root",
			Enabled:       true,
			Handlers: []route.HandlerDefinition{
				{
					HandlerID:    "h-2",
					Method:       http.MethodGet,
					ActionName:   "articles.view",
					ActionKind:   action.KindQuery,
					RendererName: "json",
					AccessPolicy: authorization.PolicyPublic,
					Enabled:      true,
					InputMappings: []route.InputMapping{
						{Destination: "slug", SourceType: route.SourcePath, SourceName: "slug", Required: true},
					},
				},
			},
		},
		{
			RouteID:       "r-literal",
			Name:          "articles.featured",
			Path:          "/articles/featured",
			ParentRouteID: "r-root",
			Enabled:       true,
			Handlers: []route.HandlerDefinition{
				{HandlerID: "h-3", Method: http.MethodGet, ActionName: "articles.featured", ActionKind: action.KindQuery, RendererName: "json", AccessPolicy: authorization.PolicyPublic, Enabled: true},
			},
		},
	}, opts)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}

	// Literal segment takes precedence over {slug}.
	m1 := snap.Match(http.MethodGet, "/articles/featured")
	if !m1.MatchedPath || m1.Handler == nil || m1.Route.Name != "articles.featured" {
		t.Fatalf("expected literal route articles.featured, got %+v", m1)
	}

	// Parameter match with trailing slash normalization.
	m2 := snap.Match(http.MethodGet, "/articles/hello-world/")
	if !m2.MatchedPath || m2.Handler == nil || m2.Params["slug"] != "hello-world" {
		t.Fatalf("expected param match hello-world, got %+v", m2)
	}

	// Path-before-method match yields MatchedPath=true, Handler=nil, AllowedMethods=["POST"] -> HTTP 405.
	m405 := snap.Match(http.MethodGet, "/articles")
	if !m405.MatchedPath || m405.Handler != nil || len(m405.AllowedMethods) != 1 || m405.AllowedMethods[0] != http.MethodPost {
		t.Fatalf("expected 405 result for GET /articles, got %+v", m405)
	}

	// Named URL resolution.
	u, err := snap.URL("articles.view", map[string]string{"slug": "my-post"})
	if err != nil || u != "/articles/my-post" {
		t.Fatalf("URL(articles.view) = (%q, %v)", u, err)
	}

	// Hierarchy ancestors.
	anc := snap.AncestorIDs("r-param")
	if len(anc) != 1 || anc[0] != "r-root" {
		t.Fatalf("unexpected ancestors: %v", anc)
	}
}

func TestRouteCompileRejectsAmbiguityWildcardsBlockedHeadersAndBadPolicies(t *testing.T) {
	opts := newTestCompilerOpts()

	// 1. Structurally identical parameter shapes (/articles/{id} vs /articles/{slug}).
	_, err := route.Compile([]route.Definition{
		{RouteID: "r1", Name: "r1", Path: "/articles/{id}", Enabled: true},
		{RouteID: "r2", Name: "r2", Path: "/articles/{slug}", Enabled: true},
	}, opts)
	if !yerrors.IsCode(err, yerrors.CodeConflict) {
		t.Fatalf("expected CodeConflict for structurally ambiguous routes, got %v", err)
	}

	// 2. Wildcard/regex rejected.
	_, err = route.Compile([]route.Definition{
		{RouteID: "r1", Name: "r1", Path: "/files/*", Enabled: true},
	}, opts)
	if !yerrors.IsCode(err, yerrors.CodeConfigInvalid) {
		t.Fatalf("expected CodeConfigInvalid for wildcard path, got %v", err)
	}

	// 3. Protected framework header (Authorization) rejected in input mapping.
	_, err = route.Compile([]route.Definition{
		{
			RouteID: "r1", Name: "r1", Path: "/articles/{slug}", Enabled: true,
			Handlers: []route.HandlerDefinition{
				{
					HandlerID: "h1", Method: http.MethodGet, ActionName: "articles.view", ActionKind: action.KindQuery,
					RendererName: "json", AccessPolicy: authorization.PolicyPublic, Enabled: true,
					InputMappings: []route.InputMapping{
						{Destination: "slug", SourceType: route.SourceHeader, SourceName: "Authorization"},
					},
				},
			},
		},
	}, opts)
	if !yerrors.IsCode(err, yerrors.CodeConfigInvalid) {
		t.Fatalf("expected CodeConfigInvalid for Authorization header mapping, got %v", err)
	}

	// 4. Application-only policy cannot invoke Command action.
	_, err = route.Compile([]route.Definition{
		{
			RouteID: "r1", Name: "r1", Path: "/articles", Enabled: true,
			Handlers: []route.HandlerDefinition{
				{
					HandlerID: "h1", Method: http.MethodPost, ActionName: "articles.create", ActionKind: action.KindCommand,
					RendererName: "json", AccessPolicy: authorization.PolicyApplication, Enabled: true,
				},
			},
		},
	}, opts)
	if !yerrors.IsCode(err, yerrors.CodeConfigInvalid) {
		t.Fatalf("expected CodeConfigInvalid for application policy on command action, got %v", err)
	}

	// 5. Safe GET method cannot invoke Command action.
	_, err = route.Compile([]route.Definition{
		{
			RouteID: "r1", Name: "r1", Path: "/articles", Enabled: true,
			Handlers: []route.HandlerDefinition{
				{
					HandlerID: "h1", Method: http.MethodGet, ActionName: "articles.create", ActionKind: action.KindCommand,
					RendererName: "json", AccessPolicy: authorization.PolicyUser, Enabled: true,
				},
			},
		},
	}, opts)
	if !yerrors.IsCode(err, yerrors.CodeConfigInvalid) {
		t.Fatalf("expected CodeConfigInvalid for GET on command action, got %v", err)
	}
}
