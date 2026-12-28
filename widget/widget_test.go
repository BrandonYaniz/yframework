package widget_test

import (
	"context"
	"encoding/json"
	"html/template"
	"strings"
	"testing"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/render"
	"github.com/BrandonYaniz/yframework/widget"
)

func TestWidgetPlacementExclusionsWinAndDirectivesBounded(t *testing.T) {
	reg := widget.NewRegistry()
	err := reg.Register(widget.Definition{
		Name:  "articles.recent",
		Owner: "articles",
		Assets: []render.Asset{
			{ID: "recent.css", Kind: render.AssetCSS, URL: "/static/recent.css"},
		},
		ValidateConfig: func(raw []byte) error {
			if len(raw) == 0 {
				return nil
			}
			var m map[string]any
			return json.Unmarshal(raw, &m)
		},
		Render: func(ctx context.Context, raw []byte) (template.HTML, error) {
			return template.HTML("<div>recent:" + template.HTMLEscapeString(string(raw)) + "</div>"), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	reg.Freeze()

	snap, err := widget.Compile(
		reg,
		[]string{"sidebar"},
		[]widget.Instance{
			{WidgetID: "w1", WidgetName: "articles.recent", InstanceName: "recent-main", ConfigJSON: `{"count":5}`, Enabled: true},
		},
		[]widget.Placement{
			{
				PlacementID:  "p1",
				AreaName:     "sidebar",
				InstanceName: "recent-main",
				Position:     10,
				Enabled:      true,
				RouteRules: []widget.RouteRule{
					{RouteID: "r-root", Mode: widget.RuleInclude, IncludeDescendants: true},
					{RouteID: "r-excluded", Mode: widget.RuleExclude},
				},
			},
		},
	)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}

	// Child of r-root inherits placement.
	matched := snap.ResolveArea("sidebar", "r-child", []string{"r-root"}, "h1", "articles.view", "query")
	if len(matched) != 1 || matched[0].InstanceName != "recent-main" {
		t.Fatalf("expected inherited widget on r-child, got %+v", matched)
	}

	// Explicitly excluded child suppresses inherited placement (exclusions win!).
	excluded := snap.ResolveArea("sidebar", "r-excluded", []string{"r-root"}, "h1", "articles.view", "query")
	if len(excluded) != 0 {
		t.Fatalf("expected exclusion to win on r-excluded, got %+v", excluded)
	}

	// Directive expansion safely escapes surrounding HTML and does NOT execute Go template syntax.
	assets := render.NewAssetSet()
	out, err := snap.ExpandDirectives(
		context.Background(),
		`Hello <b>world</b> {{.Secret}} {{widget instance="recent-main"}} {{widget name="articles.recent" count="3"}}`,
		widget.DirectiveOptions{Assets: assets, MaxWidgets: 4},
	)
	if err != nil {
		t.Fatalf("ExpandDirectives: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, "&lt;b&gt;world&lt;/b&gt; {{.Secret}}") {
		t.Fatalf("expected non-directive template syntax/HTML to remain escaped literal, got: %s", s)
	}
	if !strings.Contains(s, `<div>recent:{&#34;count&#34;:5}</div>`) {
		t.Fatalf("expected expanded widget instance, got: %s", s)
	}

	// Exceeding max widgets cap fails cleanly.
	_, err = snap.ExpandDirectives(
		context.Background(),
		`{{widget instance="recent-main"}} {{widget instance="recent-main"}}`,
		widget.DirectiveOptions{MaxWidgets: 1},
	)
	if !yerrors.IsCode(err, yerrors.CodeValidationFailed) {
		t.Fatalf("expected CodeValidationFailed when widget cap exceeded, got %v", err)
	}
}
