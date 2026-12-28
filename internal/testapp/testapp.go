// Package testapp is an internal representative consuming application fixture
// that exercises yFramework strictly through its public APIs (zero imports of
// internal/registry or other framework-private machinery).
package testapp

import (
	"context"
	"sync"

	"github.com/BrandonYaniz/yframework/application"
	"github.com/BrandonYaniz/yframework/component"
	"github.com/BrandonYaniz/yframework/config"
	"github.com/BrandonYaniz/yframework/logging"
)

// ArticleLookup is an explicit typed cross-component port wired by the application
// (demonstrating typed dependency injection rather than a service locator).
type ArticleLookup interface {
	Exists(id uint64) bool
}

// ArticlesComponent is a representative domain component.
type ArticlesComponent struct {
	mu    sync.RWMutex
	known map[uint64]bool
}

func NewArticlesComponent() *ArticlesComponent {
	return &ArticlesComponent{known: map[uint64]bool{1: true}}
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
	return r.Migrations().Register(
		"0001_create_articles",
		"Create articles table",
		`CREATE TABLE testapp_articles (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			title VARCHAR(200) NOT NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	)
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

// Compose builds the representative consuming application strictly via public APIs.
func Compose(cfg *config.Config, logger logging.Logger) (*application.Application, *ArticlesComponent, *CommentsComponent, error) {
	articles := NewArticlesComponent()
	comments := NewCommentsComponent(articles)

	builder, err := application.NewBuilder(cfg, logger)
	if err != nil {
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
