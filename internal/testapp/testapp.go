// Package testapp is an internal representative consuming application fixture
// that exercises yFramework strictly through its public APIs (zero imports of
// internal/registry or other framework-private machinery).
package testapp

import (
	"context"
	"html/template"
	"io/fs"
	"sync"
	"testing/fstest"

	"github.com/BrandonYaniz/yframework/action"
	"github.com/BrandonYaniz/yframework/application"
	"github.com/BrandonYaniz/yframework/component"
	"github.com/BrandonYaniz/yframework/config"
	"github.com/BrandonYaniz/yframework/config/settings"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/logging"
	"github.com/BrandonYaniz/yframework/render"
	"github.com/BrandonYaniz/yframework/validation"
	"github.com/BrandonYaniz/yframework/widget"
)

// ArticleLookup is an explicit typed cross-component port wired by the application.
type ArticleLookup interface {
	Exists(id uint64) bool
}

// ArticleViewInput is the typed input for articles.view.
type ArticleViewInput struct {
	Slug string `json:"slug"`
}

// ArticleViewOutput is presentation-neutral output for both HTML and JSON renderers.
type ArticleViewOutput struct {
	Slug  string `json:"slug"`
	Title string `json:"title"`
}

// ArticleCreateInput is the typed input for articles.create.
type ArticleCreateInput struct {
	Slug   string `json:"slug"`
	Title  string `json:"title"`
	UserID string `json:"user_id"`
}

func (in ArticleCreateInput) Validate() error {
	v := validation.New()
	v.Required("slug", in.Slug)
	v.Required("title", in.Title)
	return v.Err()
}

// ArticlesComponent is a representative domain component.
type ArticlesComponent struct {
	mu     sync.RWMutex
	known  map[uint64]bool
	bySlug map[string]string
}

func NewArticlesComponent() *ArticlesComponent {
	return &ArticlesComponent{
		known:  map[uint64]bool{1: true},
		bySlug: map[string]string{"hello-world": "Hello World"},
	}
}

func (a *ArticlesComponent) Exists(id uint64) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.known[id]
}

func (a *ArticlesComponent) Descriptor() component.Descriptor {
	return component.Descriptor{
		ID:          "articles",
		Version:     "1.0.0",
		Description: "Representative articles component",
	}
}

func (a *ArticlesComponent) Register(r component.Registrar) error {
	if err := r.Migrations().Register(
		"0001_create_articles",
		"Create articles table",
		`CREATE TABLE testapp_articles (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			title VARCHAR(200) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	); err != nil {
		return err
	}
	if err := r.Permissions().Register("articles.read", "Read articles", true); err != nil {
		return err
	}
	if err := r.Permissions().Register("articles.write", "Create/publish articles", false); err != nil {
		return err
	}
	if err := action.Register(r.Actions(), action.Metadata{
		Name:        "articles.view",
		Owner:       "articles",
		Kind:        action.KindQuery,
		DefaultView: "views/article.html",
	}, action.Func[ArticleViewInput, ArticleViewOutput](func(ctx context.Context, in ArticleViewInput) (ArticleViewOutput, error) {
		a.mu.RLock()
		title, ok := a.bySlug[in.Slug]
		a.mu.RUnlock()
		if !ok {
			return ArticleViewOutput{}, yerrors.New(yerrors.CodeNotFound, "article not found")
		}
		return ArticleViewOutput{Slug: in.Slug, Title: title}, nil
	})); err != nil {
		return err
	}
	if err := action.Register(r.Actions(), action.Metadata{
		Name:  "articles.create",
		Owner: "articles",
		Kind:  action.KindCommand,
	}, action.Func[ArticleCreateInput, ArticleViewOutput](func(ctx context.Context, in ArticleCreateInput) (ArticleViewOutput, error) {
		a.mu.Lock()
		a.bySlug[in.Slug] = in.Title
		a.mu.Unlock()
		return ArticleViewOutput{Slug: in.Slug, Title: in.Title}, nil
	})); err != nil {
		return err
	}
	if err := r.Widgets().Register(widget.Definition{
		Name: "articles.recent",
		Render: func(ctx context.Context, raw []byte) (template.HTML, error) {
			return template.HTML(`<div class="recent-articles">Recent Stories</div>`), nil
		},
	}); err != nil {
		return err
	}
	return settings.Register(r.Settings(), "site.title", "articles", "Site display title", true, false, "Archive Nine", nil)
}

// CommentsComponent depends explicitly on ArticlesComponent via typed ArticleLookup.
type CommentsComponent struct {
	articles ArticleLookup
	mu       sync.Mutex
	notified []string
}

func NewCommentsComponent(articles ArticleLookup) *CommentsComponent {
	return &CommentsComponent{articles: articles}
}

func (c *CommentsComponent) Descriptor() component.Descriptor {
	return component.Descriptor{
		ID:           "comments",
		Version:      "1.0.0",
		Dependencies: []component.ID{"articles"},
		Description:  "Representative comments component",
	}
}

func (c *CommentsComponent) Register(r component.Registrar) error {
	if err := r.Migrations().Register(
		"0001_create_comments",
		"Create comments table referencing articles",
		`CREATE TABLE testapp_comments (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			article_id BIGINT UNSIGNED NOT NULL,
			body TEXT NOT NULL,
			CONSTRAINT fk_testapp_comments_article FOREIGN KEY (article_id) REFERENCES testapp_articles(id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	); err != nil {
		return err
	}
	return r.Events().Subscribe("article.published", func(ctx context.Context, payload any) error {
		if title, ok := payload.(string); ok {
			c.mu.Lock()
			c.notified = append(c.notified, title)
			c.mu.Unlock()
		}
		return nil
	})
}

func (c *CommentsComponent) Notifications() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.notified...)
}

// TemplatesFS provides embedded-style representative HTML templates.
func TemplatesFS() fs.FS {
	return fstest.MapFS{
		"layouts/base.html":  &fstest.MapFile{Data: []byte(`<!doctype html><html><body><main>{{template "content" .}}</main><aside>{{area "sidebar"}}</aside></body></html>`)},
		"views/article.html": &fstest.MapFile{Data: []byte(`{{define "content"}}<h1>{{.Content.Title}}</h1>{{end}}`)},
	}
}

// Compose builds the representative consuming application strictly via public APIs.
func Compose(cfg *config.Config, logger logging.Logger) (*application.Application, *ArticlesComponent, *CommentsComponent, error) {
	articles := NewArticlesComponent()
	comments := NewCommentsComponent(articles)

	builder, err := application.NewBuilder(cfg, logger)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := builder.RegisterHTMLRenderer(render.HTMLOptions{
		DefaultLayout: "layouts/base.html",
		Layers: map[render.TemplateLayer][]fs.FS{
			render.LayerComponent: {TemplatesFS()},
		},
	}); err != nil {
		return nil, nil, nil, err
	}
	if err := builder.RegisterApplicationMigration(
		"0001_app_meta",
		"Create testapp metadata table",
		`CREATE TABLE testapp_meta (
			k VARCHAR(64) NOT NULL PRIMARY KEY,
			v VARCHAR(255) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	); err != nil {
		return nil, nil, nil, err
	}

	// Register in reverse dependency order to prove deterministic dependency resolution.
	if err := builder.RegisterComponent(comments); err != nil {
		return nil, nil, nil, err
	}
	if err := builder.RegisterComponent(articles); err != nil {
		return nil, nil, nil, err
	}

	app, err := builder.Build()
	if err != nil {
		return nil, nil, nil, err
	}
	return app, articles, comments, nil
}
