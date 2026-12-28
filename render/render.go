// Package render implements yFramework's presentation adapters (HTML via
// html/template with 4-level override precedence, JSON, Text, None), safe error
// rendering, and central CSS/JS asset deduplication & dependency ordering.
package render

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"

	"github.com/BrandonYaniz/yframework/auth"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/internal/registry"
)

// PageContext wraps presentation-neutral action output with web/request context.
type PageContext struct {
	SiteName     string
	RouteName    string
	RoutePath    string
	View         string
	Layout       string
	Title        string
	RequestID    string
	TraceID      string
	Identity     *auth.RequestIdentity
	Assets       *AssetSet
	Content      any
	Error        *ErrorEnvelope
	AreaRender   func(areaName string) (template.HTML, error)
	WidgetRender func(instanceName string) (template.HTML, error)
}

// ErrorEnvelope is the external-safe error structure rendered by JSON/HTML/Text adapters.
// Internal causes and stack traces are never placed in ErrorEnvelope.
type ErrorEnvelope struct {
	Code    yerrors.Code         `json:"code"`
	Message string               `json:"message"`
	Fields  []yerrors.FieldError `json:"fields,omitempty"`
}

// NewErrorEnvelope safely translates any error into an HTTP status and safe ErrorEnvelope.
func NewErrorEnvelope(err error) (int, ErrorEnvelope) {
	status := yerrors.HTTPStatusOf(err)
	env := ErrorEnvelope{
		Code:    yerrors.CodeOf(err),
		Message: yerrors.PublicMessageOf(err),
		Fields:  yerrors.FieldsOf(err),
	}
	return status, env
}

// Renderer writes a typed action result or framework error to an HTTP response.
type Renderer interface {
	Name() string
	ContentType() string
	Render(ctx context.Context, w http.ResponseWriter, status int, page PageContext) error
	RenderError(ctx context.Context, w http.ResponseWriter, err error) error
}

// Registry stores named renderers, frozen before request serving.
type Registry struct {
	entries *registry.FrozenMap[Renderer]
}

// NewRegistry creates an empty renderer Registry.
func NewRegistry() *Registry {
	return &Registry{
		entries: registry.NewFrozenMap[Renderer](nil),
	}
}

// Register adds a renderer by its stable Name() before Freeze.
func (r *Registry) Register(rend Renderer) error {
	if rend == nil {
		return yerrors.New(yerrors.CodeComposition, "renderer must not be nil")
	}
	return r.entries.Register(rend.Name(), rend)
}

// Get looks up a registered renderer by name.
func (r *Registry) Get(name string) (Renderer, bool) {
	return r.entries.Get(name)
}

// Names returns all registered renderer names in sorted order.
func (r *Registry) Names() []string { return r.entries.Keys() }

// Freeze locks the renderer registry.
func (r *Registry) Freeze() { r.entries.Freeze() }

// JSONRenderer renders action output and framework errors as JSON.
type JSONRenderer struct{}

func NewJSONRenderer() *JSONRenderer { return &JSONRenderer{} }

func (JSONRenderer) Name() string        { return "json" }
func (JSONRenderer) ContentType() string { return "application/json; charset=utf-8" }

func (j JSONRenderer) Render(ctx context.Context, w http.ResponseWriter, status int, page PageContext) error {
	if status == 0 {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", j.ContentType())
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(page.Content)
}

func (j JSONRenderer) RenderError(ctx context.Context, w http.ResponseWriter, err error) error {
	status, env := NewErrorEnvelope(err)
	w.Header().Set("Content-Type", j.ContentType())
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(map[string]any{"error": env})
}

// TextRenderer renders concise plain text responses.
type TextRenderer struct{}

func NewTextRenderer() *TextRenderer { return &TextRenderer{} }

func (TextRenderer) Name() string        { return "text" }
func (TextRenderer) ContentType() string { return "text/plain; charset=utf-8" }

func (t TextRenderer) Render(ctx context.Context, w http.ResponseWriter, status int, page PageContext) error {
	if status == 0 {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", t.ContentType())
	w.WriteHeader(status)
	if page.Content != nil {
		_, err := fmt.Fprint(w, page.Content)
		return err
	}
	return nil
}

func (t TextRenderer) RenderError(ctx context.Context, w http.ResponseWriter, err error) error {
	status, env := NewErrorEnvelope(err)
	w.Header().Set("Content-Type", t.ContentType())
	w.WriteHeader(status)
	_, werr := fmt.Fprintf(w, "%s: %s\n", env.Code, env.Message)
	return werr
}

// NoneRenderer writes an HTTP status without a response body.
type NoneRenderer struct{}

func NewNoneRenderer() *NoneRenderer { return &NoneRenderer{} }

func (NoneRenderer) Name() string        { return "none" }
func (NoneRenderer) ContentType() string { return "" }

func (NoneRenderer) Render(ctx context.Context, w http.ResponseWriter, status int, page PageContext) error {
	if status == 0 {
		status = http.StatusNoContent
	}
	w.WriteHeader(status)
	return nil
}

func (NoneRenderer) RenderError(ctx context.Context, w http.ResponseWriter, err error) error {
	status, _ := NewErrorEnvelope(err)
	w.WriteHeader(status)
	return nil
}
