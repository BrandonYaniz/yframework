package render

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

// TemplateLayer defines the 4-level resolution precedence from highest to lowest:
//  1. LayerAppOverride
//  2. LayerApp
//  3. LayerComponent (typically go:embed fs.FS)
//  4. LayerFrameworkFallback
type TemplateLayer int

const (
	LayerAppOverride TemplateLayer = iota
	LayerApp
	LayerComponent
	LayerFrameworkFallback
)

// HTMLOptions configures the html/template Web renderer.
type HTMLOptions struct {
	DefaultLayout string
	Layers        map[TemplateLayer][]fs.FS
	ExtraFuncs    template.FuncMap
}

// HTMLRenderer renders Go html/template views and layouts with deterministic
// 4-level override precedence, safe HTML escaping, and widget/area helpers.
type HTMLRenderer struct {
	defaultLayout string
	files         map[string]string // logical name (e.g. "layouts/base.html", "views/article.html", "partials/nav.html") -> content
	extraFuncs    template.FuncMap
}

const defaultFrameworkErrorHTML = `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>{{.Error.Code}}</title></head>
<body><h1>{{.Error.Code}}</h1><p>{{.Error.Message}}</p></body>
</html>`

// NewHTMLRenderer loads and resolves templates across all configured layers
// using strict precedence (AppOverride > App > Component > FrameworkFallback).
func NewHTMLRenderer(opts HTMLOptions) (*HTMLRenderer, error) {
	resolved := make(map[string]string)
	// Walk from lowest precedence to highest so higher layers override lower ones.
	order := []TemplateLayer{
		LayerFrameworkFallback,
		LayerComponent,
		LayerApp,
		LayerAppOverride,
	}
	for _, layer := range order {
		for _, fsys := range opts.Layers[layer] {
			if fsys == nil {
				continue
			}
			err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.IsDir() || !strings.HasSuffix(p, ".html") {
					return nil
				}
				data, err := fs.ReadFile(fsys, p)
				if err != nil {
					return err
				}
				norm := path.Clean(strings.TrimPrefix(p, "./"))
				resolved[norm] = string(data)
				return nil
			})
			if err != nil {
				return nil, yerrors.Wrap(err, yerrors.CodeComposition, "failed loading HTML templates")
			}
		}
	}

	if _, ok := resolved["views/error.html"]; !ok {
		resolved["views/error.html"] = defaultFrameworkErrorHTML
	}

	return &HTMLRenderer{
		defaultLayout: opts.DefaultLayout,
		files:         resolved,
		extraFuncs:    opts.ExtraFuncs,
	}, nil
}

func (HTMLRenderer) Name() string        { return "html" }
func (HTMLRenderer) ContentType() string { return "text/html; charset=utf-8" }

// HasTemplate reports whether a normalized template name exists after layer resolution.
func (h *HTMLRenderer) HasTemplate(name string) bool {
	_, ok := h.files[normalizeTemplateName(name)]
	return ok
}

// Render executes the selected view (wrapped in layout if specified or defaultLayout)
// into a buffer before writing HTTP headers so template errors never emit partial HTML.
func (h *HTMLRenderer) Render(ctx context.Context, w http.ResponseWriter, status int, page PageContext) error {
	if status == 0 {
		status = http.StatusOK
	}
	viewName := normalizeTemplateName(page.View)
	if viewName == "" {
		return yerrors.New(yerrors.CodeInternal, "HTML renderer requires a view template name")
	}
	viewSrc, ok := h.files[viewName]
	if !ok {
		return yerrors.New(yerrors.CodeInternal, fmt.Sprintf("HTML view template %q not found", viewName))
	}

	layoutName := normalizeTemplateName(page.Layout)
	if layoutName == "" {
		layoutName = normalizeTemplateName(h.defaultLayout)
	}

	buf, err := h.executeToBuffer(viewName, viewSrc, layoutName, page)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", h.ContentType())
	w.WriteHeader(status)
	_, err = w.Write(buf.Bytes())
	return err
}

// RenderError safely renders a framework error using views/error.html (or framework fallback).
func (h *HTMLRenderer) RenderError(ctx context.Context, w http.ResponseWriter, err error) error {
	status, env := NewErrorEnvelope(err)
	page := PageContext{
		View:  "views/error.html",
		Error: &env,
	}
	viewSrc := h.files["views/error.html"]
	buf, execErr := h.executeToBuffer("views/error.html", viewSrc, "", page)
	if execErr != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(status)
		_, werr := fmt.Fprintf(w, "%s: %s\n", env.Code, env.Message)
		return werr
	}
	w.Header().Set("Content-Type", h.ContentType())
	w.WriteHeader(status)
	_, werr := w.Write(buf.Bytes())
	return werr
}

func (h *HTMLRenderer) executeToBuffer(viewName, viewSrc, layoutName string, page PageContext) (*bytes.Buffer, error) {
	funcs := template.FuncMap{
		"area": func(name string) (template.HTML, error) {
			if page.AreaRender == nil {
				return "", nil
			}
			return page.AreaRender(name)
		},
		"widgetInstance": func(name string) (template.HTML, error) {
			if page.WidgetRender == nil {
				return "", nil
			}
			return page.WidgetRender(name)
		},
		"headAssets": func() (template.HTML, error) {
			if page.Assets == nil {
				return "", nil
			}
			return page.Assets.HeadHTML()
		},
		"footerAssets": func() (template.HTML, error) {
			if page.Assets == nil {
				return "", nil
			}
			return page.Assets.FooterHTML()
		},
	}
	for k, fn := range h.extraFuncs {
		funcs[k] = fn
	}

	root := template.New("root").Funcs(funcs)

	// Load all partials deterministically so views/layouts can invoke {{template "partials/..." .}}.
	partialNames := make([]string, 0)
	for name := range h.files {
		if strings.HasPrefix(name, "partials/") {
			partialNames = append(partialNames, name)
		}
	}
	sort.Strings(partialNames)
	for _, name := range partialNames {
		if _, err := root.New(name).Parse(h.files[name]); err != nil {
			return nil, yerrors.Wrap(err, yerrors.CodeInternal, fmt.Sprintf("failed parsing partial template %q", name))
		}
	}

	if _, err := root.New(viewName).Parse(viewSrc); err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeInternal, fmt.Sprintf("failed parsing view template %q", viewName))
	}

	target := viewName
	if layoutName != "" {
		layoutSrc, ok := h.files[layoutName]
		if !ok {
			return nil, yerrors.New(yerrors.CodeInternal, fmt.Sprintf("HTML layout template %q not found", layoutName))
		}
		if _, err := root.New(layoutName).Parse(layoutSrc); err != nil {
			return nil, yerrors.Wrap(err, yerrors.CodeInternal, fmt.Sprintf("failed parsing layout template %q", layoutName))
		}
		target = layoutName
	}

	var buf bytes.Buffer
	if err := root.ExecuteTemplate(&buf, target, page); err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeInternal, "HTML template execution failed")
	}
	return &buf, nil
}

func normalizeTemplateName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	return path.Clean(strings.TrimPrefix(trimmed, "/"))
}
