package render

import (
	"fmt"
	"html/template"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/internal/registry"
)

// AssetKind distinguishes CSS stylesheets from JavaScript scripts.
type AssetKind string

const (
	AssetCSS AssetKind = "css"
	AssetJS  AssetKind = "js"
)

// AssetPlacement specifies whether an asset renders in <head> or before </body>.
type AssetPlacement string

const (
	AssetHead   AssetPlacement = "head"
	AssetFooter AssetPlacement = "footer"
)

// Asset describes a deduplicated static CSS or JS resource with explicit dependencies.
type Asset struct {
	ID           string
	Kind         AssetKind
	URL          string
	Placement    AssetPlacement
	Dependencies []string
	Defer        bool
}

// AssetSet collects required assets for a page, deduplicates by ID, preserves
// deterministic dependency order, and separates head and footer tags.
type AssetSet struct {
	seen   map[string]Asset
	order  []string
}

// NewAssetSet creates an empty per-request AssetSet.
func NewAssetSet() *AssetSet {
	return &AssetSet{
		seen: make(map[string]Asset),
	}
}

// Add registers an asset in the page set (deduplicated by ID).
func (s *AssetSet) Add(a Asset) error {
	if a.ID == "" || a.URL == "" {
		return yerrors.New(yerrors.CodeInvalidInput, "asset ID and URL are required")
	}
	if a.Placement == "" {
		if a.Kind == AssetCSS {
			a.Placement = AssetHead
		} else {
			a.Placement = AssetFooter
		}
	}
	if _, exists := s.seen[a.ID]; exists {
		return nil
	}
	s.seen[a.ID] = a
	s.order = append(s.order, a.ID)
	return nil
}

// Resolve returns deduplicated assets ordered topologically by Dependencies,
// split into head and footer lists.
func (s *AssetSet) Resolve() (head []Asset, footer []Asset, err error) {
	if s == nil || len(s.seen) == 0 {
		return nil, nil, nil
	}
	g := registry.NewDependencyGraph()
	for id, a := range s.seen {
		if err := g.AddNode(id, a.Dependencies); err != nil {
			return nil, nil, err
		}
	}
	ordered, err := g.Resolve()
	if err != nil {
		return nil, nil, err
	}
	for _, id := range ordered {
		a := s.seen[id]
		if a.Placement == AssetHead {
			head = append(head, a)
		} else {
			footer = append(footer, a)
		}
	}
	return head, footer, nil
}

// HeadHTML renders safe HTML link/script tags for head assets.
func (s *AssetSet) HeadHTML() (template.HTML, error) {
	head, _, err := s.Resolve()
	if err != nil {
		return "", err
	}
	return renderAssetTags(head), nil
}

// FooterHTML renders safe HTML link/script tags for footer assets.
func (s *AssetSet) FooterHTML() (template.HTML, error) {
	_, footer, err := s.Resolve()
	if err != nil {
		return "", err
	}
	return renderAssetTags(footer), nil
}

func renderAssetTags(assets []Asset) template.HTML {
	var out string
	for _, a := range assets {
		escapedURL := template.HTMLEscapeString(a.URL)
		switch a.Kind {
		case AssetCSS:
			out += fmt.Sprintf(`<link rel="stylesheet" href="%s">`+"\n", escapedURL)
		case AssetJS:
			if a.Defer {
				out += fmt.Sprintf(`<script src="%s" defer></script>`+"\n", escapedURL)
			} else {
				out += fmt.Sprintf(`<script src="%s"></script>`+"\n", escapedURL)
			}
		}
	}
	return template.HTML(out)
}
