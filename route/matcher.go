package route

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

var paramNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

type segment struct {
	literal   string
	paramName string
	isParam   bool
}

type parsedPattern struct {
	canonical string
	shapeKey  string
	segments  []segment
	paramSet  map[string]bool
}

// NormalizePath produces the single canonical v1 path form: leading '/',
// collapsed duplicate slashes, no trailing slash (except root "/").
func NormalizePath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.HasPrefix(trimmed, "/") {
		return "", yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("route path %q must start with '/'", raw))
	}
	if strings.ContainsAny(trimmed, "?#* \t\r\n") {
		return "", yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("route path %q contains forbidden characters (wildcards/query/fragment/whitespace not permitted in v1)", raw))
	}
	for strings.Contains(trimmed, "//") {
		trimmed = strings.ReplaceAll(trimmed, "//", "/")
	}
	if len(trimmed) > 1 {
		trimmed = strings.TrimRight(trimmed, "/")
	}
	return trimmed, nil
}

func parsePattern(raw string) (parsedPattern, error) {
	canon, err := NormalizePath(raw)
	if err != nil {
		return parsedPattern{}, err
	}
	if canon == "/" {
		return parsedPattern{
			canonical: "/",
			shapeKey:  "/",
			paramSet:  map[string]bool{},
		}, nil
	}

	rawSegs := strings.Split(canon[1:], "/")
	segs := make([]segment, 0, len(rawSegs))
	shapeParts := make([]string, 0, len(rawSegs))
	params := make(map[string]bool)

	for _, s := range rawSegs {
		if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
			name := s[1 : len(s)-1]
			if !paramNamePattern.MatchString(name) {
				return parsedPattern{}, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("invalid route parameter %q in path %q (v1 allows simple {name} identifiers only)", s, raw))
			}
			if params[name] {
				return parsedPattern{}, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("duplicate route parameter %q in path %q", name, raw))
			}
			params[name] = true
			segs = append(segs, segment{paramName: name, isParam: true})
			shapeParts = append(shapeParts, "{*}")
		} else {
			if strings.ContainsAny(s, "{}:()") {
				return parsedPattern{}, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("unsupported route segment %q in path %q (v1 permits literal segments and {name} parameters only)", s, raw))
			}
			segs = append(segs, segment{literal: s})
			shapeParts = append(shapeParts, s)
		}
	}

	return parsedPattern{
		canonical: canon,
		shapeKey:  "/" + strings.Join(shapeParts, "/"),
		segments:  segs,
		paramSet:  params,
	}, nil
}

type compiledRoute struct {
	def            Definition
	pattern        parsedPattern
	handlers       map[string]HandlerDefinition
	allowedMethods []string
}

type trieNode struct {
	literals map[string]*trieNode
	param    *trieNode
	route    *compiledRoute
}

func newTrieNode() *trieNode {
	return &trieNode{literals: make(map[string]*trieNode)}
}

func (n *trieNode) insert(r *compiledRoute) {
	cur := n
	for _, seg := range r.pattern.segments {
		if seg.isParam {
			if cur.param == nil {
				cur.param = newTrieNode()
			}
			cur = cur.param
		} else {
			next, ok := cur.literals[seg.literal]
			if !ok {
				next = newTrieNode()
				cur.literals[seg.literal] = next
			}
			cur = next
		}
	}
	cur.route = r
}

// match evaluates literal children strictly before parameter children so literal
// segments always take precedence over {param} segments.
func (n *trieNode) match(segs []string, idx int, captured []string) (*compiledRoute, []string) {
	if idx == len(segs) {
		if n.route != nil {
			return n.route, captured
		}
		return nil, nil
	}
	if child, ok := n.literals[segs[idx]]; ok {
		if r, vals := child.match(segs, idx+1, captured); r != nil {
			return r, vals
		}
	}
	if n.param != nil {
		if r, vals := n.param.match(segs, idx+1, append(captured, segs[idx])); r != nil {
			return r, vals
		}
	}
	return nil, nil
}

// MatchResult describes the result of matching an HTTP request path & method against a Snapshot.
type MatchResult struct {
	MatchedPath    bool
	Route          Definition
	Params         map[string]string
	Handler        *HandlerDefinition
	AllowedMethods []string
}

func formatRouteURL(pat parsedPattern, params map[string]string) (string, error) {
	if pat.canonical == "/" {
		return "/", nil
	}
	parts := make([]string, 0, len(pat.segments))
	for _, seg := range pat.segments {
		if !seg.isParam {
			parts = append(parts, seg.literal)
			continue
		}
		val, ok := params[seg.paramName]
		if !ok || val == "" {
			return "", yerrors.New(yerrors.CodeInvalidInput, fmt.Sprintf("missing route parameter %q for %s", seg.paramName, pat.canonical))
		}
		parts = append(parts, url.PathEscape(val))
	}
	return "/" + strings.Join(parts, "/"), nil
}

func sortedMethodKeys(m map[string]HandlerDefinition) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
