package widget

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"regexp"
	"strings"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/render"
)

var (
	directivePattern = regexp.MustCompile(`\{\{\s*(area|widget)\s+([^}]+?)\s*\}\}`)
	attrPattern      = regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_-]*)="([^"]*)"`)
)

// DirectiveOptions bounds stored-content widget directive expansion against cycles,
// excessive nesting, and unbounded widget counts.
type DirectiveOptions struct {
	MaxDepth   int
	MaxWidgets int
	RouteID    string
	Ancestors  []string
	HandlerID  string
	ActionName string
	ActionKind string
	Assets     *render.AssetSet
}

// ExpandDirectives parses ONLY narrow {{area name="..."}} and {{widget ...}}
// directives in stored content (never executing arbitrary Go html/template logic).
// Non-directive text is HTML-escaped. Cycles, nesting depth, and widget counts are bounded.
func (s *Snapshot) ExpandDirectives(ctx context.Context, content string, opts DirectiveOptions) (template.HTML, error) {
	if opts.MaxDepth <= 0 {
		opts.MaxDepth = s.maxDepth
	}
	if opts.MaxWidgets <= 0 {
		opts.MaxWidgets = s.maxPerReq
	}
	state := &expandState{
		maxDepth:   opts.MaxDepth,
		maxWidgets: opts.MaxWidgets,
		visiting:   make(map[string]bool),
	}
	out, err := s.expandRecursive(ctx, content, opts, 0, state)
	if err != nil {
		return "", err
	}
	return template.HTML(out), nil
}

type expandState struct {
	maxDepth   int
	maxWidgets int
	count      int
	visiting   map[string]bool
}

func (s *Snapshot) expandRecursive(ctx context.Context, content string, opts DirectiveOptions, depth int, st *expandState) (string, error) {
	if depth > st.maxDepth {
		return "", yerrors.New(yerrors.CodeValidationFailed, "widget directive nesting depth exceeded")
	}

	var b strings.Builder
	last := 0
	matches := directivePattern.FindAllStringSubmatchIndex(content, -1)
	for _, m := range matches {
		b.WriteString(template.HTMLEscapeString(content[last:m[0]]))
		last = m[1]

		kind := content[m[2]:m[3]]
		rawAttrs := content[m[4]:m[5]]
		attrs, err := parseDirectiveAttrs(rawAttrs)
		if err != nil {
			return "", err
		}

		st.count++
		if st.count > st.maxWidgets {
			return "", yerrors.New(yerrors.CodeValidationFailed, "maximum widgets per request exceeded")
		}

		switch kind {
		case "area":
			areaName := attrs["name"]
			if areaName == "" {
				return "", yerrors.New(yerrors.CodeValidationFailed, "area directive requires name attribute")
			}
			key := "area:" + areaName
			if st.visiting[key] {
				return "", yerrors.New(yerrors.CodeValidationFailed, fmt.Sprintf("widget directive cycle detected on %s", key))
			}
			st.visiting[key] = true
			rendered, err := s.RenderArea(ctx, areaName, opts.RouteID, opts.Ancestors, opts.HandlerID, opts.ActionName, opts.ActionKind, opts.Assets)
			delete(st.visiting, key)
			if err != nil {
				return "", err
			}
			b.WriteString(string(rendered))

		case "widget":
			if instName := attrs["instance"]; instName != "" {
				key := "instance:" + instName
				if st.visiting[key] {
					return "", yerrors.New(yerrors.CodeValidationFailed, fmt.Sprintf("widget directive cycle detected on %s", key))
				}
				st.visiting[key] = true
				rendered, err := s.RenderInstance(ctx, instName, opts.Assets)
				delete(st.visiting, key)
				if err != nil {
					return "", err
				}
				b.WriteString(string(rendered))
				continue
			}

			widgetName := attrs["name"]
			if widgetName == "" {
				return "", yerrors.New(yerrors.CodeValidationFailed, "widget directive requires instance or name attribute")
			}
			def, ok := s.registry.Get(widgetName)
			if !ok {
				return "", yerrors.New(yerrors.CodeNotFound, fmt.Sprintf("unknown widget %q in directive", widgetName))
			}
			cfgMap := make(map[string]string)
			for k, v := range attrs {
				if k != "name" {
					cfgMap[k] = v
				}
			}
			cfgBytes, _ := json.Marshal(cfgMap)
			if def.ValidateConfig != nil {
				if err := def.ValidateConfig(cfgBytes); err != nil {
					return "", err
				}
			}
			if opts.Assets != nil {
				for _, a := range def.Assets {
					_ = opts.Assets.Add(a)
				}
			}
			rendered, err := def.Render(ctx, cfgBytes)
			if err != nil {
				return "", err
			}
			b.WriteString(string(rendered))
		}
	}
	b.WriteString(template.HTMLEscapeString(content[last:]))
	return b.String(), nil
}

func parseDirectiveAttrs(raw string) (map[string]string, error) {
	attrs := make(map[string]string)
	cleaned := attrPattern.ReplaceAllStringFunc(raw, func(match string) string {
		sub := attrPattern.FindStringSubmatch(match)
		attrs[sub[1]] = sub[2]
		return ""
	})
	if strings.TrimSpace(cleaned) != "" {
		return nil, yerrors.New(yerrors.CodeValidationFailed, fmt.Sprintf("malformed widget directive attributes: %q", strings.TrimSpace(cleaned)))
	}
	return attrs, nil
}
