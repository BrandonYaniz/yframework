package render

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"html/template"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

func TestHTMLRendererPrecedenceAssetsAndSafeErrors(t *testing.T) {
	componentFS := fstest.MapFS{
		"layouts/base.html":  &fstest.MapFile{Data: []byte(`<!doctype html><html><head>{{headAssets}}</head><body><main>{{template "content" .}}</main><aside>{{area "sidebar"}}</aside>{{footerAssets}}</body></html>`)},
		"views/article.html": &fstest.MapFile{Data: []byte(`{{define "content"}}<h1>Component: {{.Content}}</h1>{{end}}`)},
	}
	appOverrideFS := fstest.MapFS{
		"views/article.html": &fstest.MapFile{Data: []byte(`{{define "content"}}<h1>Override: {{.Content}}</h1>{{end}}`)},
	}

	h, err := NewHTMLRenderer(HTMLOptions{
		DefaultLayout: "layouts/base.html",
		Layers: map[TemplateLayer][]fs.FS{
			LayerComponent:   {componentFS},
			LayerAppOverride: {appOverrideFS},
		},
	})
	if err != nil {
		t.Fatalf("NewHTMLRenderer: %v", err)
	}

	assets := NewAssetSet()
	_ = assets.Add(Asset{ID: "app.js", Kind: AssetJS, URL: "/static/app.js", Placement: AssetFooter, Dependencies: []string{"base.js"}, Defer: true})
	_ = assets.Add(Asset{ID: "base.js", Kind: AssetJS, URL: "/static/base.js", Placement: AssetFooter})
	_ = assets.Add(Asset{ID: "base.js", Kind: AssetJS, URL: "/static/base.js", Placement: AssetFooter}) // Duplicate deduplicated
	_ = assets.Add(Asset{ID: "site.css", Kind: AssetCSS, URL: "/static/site.css", Placement: AssetHead})

	rec := httptest.NewRecorder()
	err = h.Render(context.Background(), rec, http.StatusOK, PageContext{
		View:    "views/article.html",
		Content: "<script>alert(1)</script>",
		Assets:  assets,
		AreaRender: func(areaName string) (template.HTML, error) {
			return template.HTML("<p>widget:" + areaName + "</p>"), nil
		},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Override: &lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("expected override + HTML escaping, got: %s", body)
	}
	if !strings.Contains(body, "<p>widget:sidebar</p>") {
		t.Fatalf("expected rendered widget area, got: %s", body)
	}
	if strings.Count(body, "/static/base.js") != 1 {
		t.Fatalf("expected base.js deduplicated, got: %s", body)
	}
	if strings.Index(body, "/static/base.js") > strings.Index(body, "/static/app.js") {
		t.Fatalf("expected base.js dependency before app.js, got: %s", body)
	}

	// Safe JSON error rendering never leaks internal cause.
	j := NewJSONRenderer()
	recErr := httptest.NewRecorder()
	secretErr := yerrors.Wrap(stderrors.New("sql password=secret123"), yerrors.CodeDatabase, "database error")
	if err := j.RenderError(context.Background(), recErr, secretErr); err != nil {
		t.Fatalf("JSON RenderError: %v", err)
	}
	if recErr.Code != http.StatusInternalServerError {
		t.Fatalf("got status %d, want 500", recErr.Code)
	}
	if strings.Contains(recErr.Body.String(), "secret123") {
		t.Fatalf("JSON error leaked internal cause: %s", recErr.Body.String())
	}
	var payload map[string]ErrorEnvelope
	if err := json.Unmarshal(recErr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("invalid JSON error: %v", err)
	}
	if payload["error"].Code != yerrors.CodeDatabase {
		t.Fatalf("unexpected error envelope: %+v", payload)
	}
}
