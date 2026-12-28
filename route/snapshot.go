package route

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/BrandonYaniz/yframework/action"
	"github.com/BrandonYaniz/yframework/authorization"
	yerrors "github.com/BrandonYaniz/yframework/errors"
)

var allowedHTTPMethods = map[string]bool{
	http.MethodGet:     true,
	http.MethodHead:    true,
	http.MethodPost:    true,
	http.MethodPut:     true,
	http.MethodPatch:   true,
	http.MethodDelete:  true,
	http.MethodOptions: true,
}

// CompilerOptions provides the frozen registries used to validate MariaDB routes at startup.
type CompilerOptions struct {
	Actions           *action.Registry
	Permissions       *authorization.Registry
	RendererNames     []string
	HasHTMLTemplate   func(name string) bool
}

// Snapshot is an immutable, pre-validated in-memory route table and trie matcher.
type Snapshot struct {
	root        *trieNode
	byName      map[string]*compiledRoute
	byID        map[string]*compiledRoute
	ancestors   map[string][]string // routeID -> [parentID, grandparentID, ...]
}

// Compile validates every route, hierarchy edge, path shape, handler method,
// action reference, renderer reference, permission reference, access-policy
// compatibility, and declarative input mapping into an immutable Snapshot.
func Compile(defs []Definition, opts CompilerOptions) (*Snapshot, error) {
	if opts.Actions == nil || opts.Permissions == nil {
		return nil, yerrors.New(yerrors.CodeComposition, "route compilation requires frozen action and permission registries")
	}
	rendererSet := make(map[string]bool, len(opts.RendererNames))
	for _, r := range opts.RendererNames {
		rendererSet[r] = true
	}

	root := newTrieNode()
	byName := make(map[string]*compiledRoute, len(defs))
	byID := make(map[string]*compiledRoute, len(defs))
	seenShapes := make(map[string]string, len(defs))

	for _, d := range defs {
		if !d.Enabled {
			continue
		}
		if strings.TrimSpace(d.RouteID) == "" || strings.TrimSpace(d.Name) == "" {
			return nil, yerrors.New(yerrors.CodeConfigInvalid, "route_id and name are required")
		}
		if _, dup := byName[d.Name]; dup {
			return nil, yerrors.New(yerrors.CodeConflict, fmt.Sprintf("duplicate route name %q", d.Name))
		}
		if _, dup := byID[d.RouteID]; dup {
			return nil, yerrors.New(yerrors.CodeConflict, fmt.Sprintf("duplicate route_id %q", d.RouteID))
		}

		pat, err := parsePattern(d.Path)
		if err != nil {
			return nil, err
		}
		// Reject structurally identical parameterized shapes (e.g. /articles/{id} vs /articles/{slug}).
		if existing, clash := seenShapes[pat.shapeKey]; clash {
			return nil, yerrors.New(yerrors.CodeConflict, fmt.Sprintf("ambiguous route shape %q: %q conflicts with %q", pat.shapeKey, d.Path, existing))
		}
		seenShapes[pat.shapeKey] = d.Path
		d.Path = pat.canonical

		handlers := make(map[string]HandlerDefinition)
		for _, h := range d.Handlers {
			if !h.Enabled {
				continue
			}
			method := strings.ToUpper(strings.TrimSpace(h.Method))
			if !allowedHTTPMethods[method] {
				return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("route %q has unsupported HTTP method %q", d.Name, h.Method))
			}
			h.Method = method
			if _, dup := handlers[method]; dup {
				return nil, yerrors.New(yerrors.CodeConflict, fmt.Sprintf("route %q has duplicate enabled handler for method %s", d.Name, method))
			}

			boundAct, ok := opts.Actions.Get(h.ActionName)
			if !ok {
				return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("route %q references unknown action %q", d.Name, h.ActionName))
			}
			if h.ActionKind == "" {
				h.ActionKind = boundAct.Meta.Kind
			}
			if h.ActionKind != boundAct.Meta.Kind {
				return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("route %q handler action_kind %q mismatches registered action %q (%q)", d.Name, h.ActionKind, h.ActionName, boundAct.Meta.Kind))
			}

			// Safe HTTP methods must never invoke authoritative Command mutations.
			if (method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions) && h.ActionKind == action.KindCommand {
				return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("safe HTTP method %s on route %q cannot invoke command action %q", method, d.Name, h.ActionName))
			}

			if err := h.AccessPolicy.Validate(); err != nil {
				return nil, err
			}
			if h.AccessPolicy == authorization.PolicyPublic && (len(h.Permissions) > 0 || h.RecentAuthRequired) {
				return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("public route %q cannot require permissions or recent auth", d.Name))
			}
			// Application tokens may invoke query or ingest actions only, never direct commands.
			if h.AccessPolicy == authorization.PolicyApplication && h.ActionKind == action.KindCommand {
				return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("application-only route %q cannot invoke command action %q", d.Name, h.ActionName))
			}

			for _, perm := range h.Permissions {
				if !opts.Permissions.Exists(perm) {
					return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("route %q references unknown permission %q", d.Name, perm))
				}
			}

			if !rendererSet[h.RendererName] {
				return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("route %q references unknown renderer %q", d.Name, h.RendererName))
			}
			if h.RendererName == "html" && opts.HasHTMLTemplate != nil {
				view := h.ViewName
				if view == "" {
					view = boundAct.Meta.DefaultView
				}
				if view == "" || !opts.HasHTMLTemplate(view) {
					return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("HTML route %q references missing view template %q", d.Name, view))
				}
				h.ViewName = view
			}

			// Validate declarative input mappings against frozen action input fields.
			seenDest := make(map[string]bool, len(h.InputMappings))
			for _, m := range h.InputMappings {
				if seenDest[m.Destination] {
					return nil, yerrors.New(yerrors.CodeConflict, fmt.Sprintf("route %q has duplicate input mapping destination %q", d.Name, m.Destination))
				}
				seenDest[m.Destination] = true
				if !boundAct.HasInputField(m.Destination) {
					return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("route %q maps unknown action input field %q on %q", d.Name, m.Destination, h.ActionName))
				}
				if m.SourceType == SourceHeader && IsBlockedHeader(m.SourceName) {
					return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("route %q cannot map protected framework header %q", d.Name, m.SourceName))
				}
				if m.SourceType == SourcePath && !pat.paramSet[m.SourceName] {
					return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("route %q maps nonexistent path parameter %q", d.Name, m.SourceName))
				}
			}

			handlers[method] = h
		}

		cr := &compiledRoute{
			def:            d,
			pattern:        pat,
			handlers:       handlers,
			allowedMethods: sortedMethodKeys(handlers),
		}
		byName[d.Name] = cr
		byID[d.RouteID] = cr
		root.insert(cr)
	}

	// Validate explicit parent_route_id hierarchy (missing parents and cycles).
	ancestors := make(map[string][]string, len(byID))
	for id, cr := range byID {
		var chain []string
		visited := map[string]bool{id: true}
		cur := cr.def.ParentRouteID
		for cur != "" {
			if visited[cur] {
				return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("route hierarchy cycle detected involving route %q", cr.def.Name))
			}
			parent, ok := byID[cur]
			if !ok {
				return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("route %q references unknown parent_route_id %q", cr.def.Name, cur))
			}
			visited[cur] = true
			chain = append(chain, cur)
			cur = parent.def.ParentRouteID
		}
		ancestors[id] = chain
	}

	return &Snapshot{
		root:      root,
		byName:    byName,
		byID:      byID,
		ancestors: ancestors,
	}, nil
}

// Match matches path first (with literal precedence over {param}), then resolves
// the HTTP method handler so mismatched methods yield HTTP 405 with AllowedMethods.
func (s *Snapshot) Match(method, rawPath string) MatchResult {
	if s == nil {
		return MatchResult{}
	}
	canon, err := NormalizePath(rawPath)
	if err != nil {
		return MatchResult{}
	}
	var segs []string
	if canon != "/" {
		segs = strings.Split(canon[1:], "/")
	}
	cr, captured := s.root.match(segs, 0, nil)
	if cr == nil {
		return MatchResult{}
	}

	params := make(map[string]string, len(captured))
	capIdx := 0
	for _, seg := range cr.pattern.segments {
		if seg.isParam {
			params[seg.paramName] = captured[capIdx]
			capIdx++
		}
	}

	res := MatchResult{
		MatchedPath:    true,
		Route:          cr.def,
		Params:         params,
		AllowedMethods: append([]string(nil), cr.allowedMethods...),
	}
	if h, ok := cr.handlers[strings.ToUpper(method)]; ok {
		hc := h
		res.Handler = &hc
	}
	return res
}

// URL builds a public path for a stable named route without hardcoding URLs in templates/components.
func (s *Snapshot) URL(routeName string, params map[string]string) (string, error) {
	cr, ok := s.byName[routeName]
	if !ok {
		return "", yerrors.New(yerrors.CodeNotFound, fmt.Sprintf("unknown route name %q", routeName))
	}
	return formatRouteURL(cr.pattern, params)
}

// AncestorIDs returns the ordered parent chain [parentID, grandparentID, ...] for routeID.
func (s *Snapshot) AncestorIDs(routeID string) []string {
	if s == nil {
		return nil
	}
	return append([]string(nil), s.ancestors[routeID]...)
}

// SnapshotHolder atomically swaps validated route snapshots; invalid candidates never replace active state.
type SnapshotHolder struct {
	ptr atomic.Pointer[Snapshot]
}

// Swap replaces the active snapshot with snap (must be non-nil).
func (h *SnapshotHolder) Swap(snap *Snapshot) {
	if snap != nil {
		h.ptr.Store(snap)
	}
}

// Current returns the active immutable route snapshot.
func (h *SnapshotHolder) Current() *Snapshot {
	return h.ptr.Load()
}

// LoadFromDB reads enabled routes, handlers, permissions, and declarative input
// mappings from MariaDB and compiles them into a validated immutable Snapshot.
func LoadFromDB(ctx context.Context, db *sql.DB, opts CompilerOptions) (*Snapshot, error) {
	if db == nil {
		return nil, yerrors.New(yerrors.CodeDatabase, "route loader requires a database connection")
	}

	type routeRow struct {
		internalID       uint64
		parentInternalID sql.NullInt64
		def              Definition
	}

	rows, err := db.QueryContext(ctx, `SELECT id, route_id, name, path, parent_internal_id, enabled FROM framework_routes ORDER BY id ASC`)
	if err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed loading framework_routes")
	}
	var routeRows []routeRow
	idMap := make(map[uint64]string)
	byInternal := make(map[uint64]int)
	for rows.Next() {
		var rr routeRow
		if err := rows.Scan(&rr.internalID, &rr.def.RouteID, &rr.def.Name, &rr.def.Path, &rr.parentInternalID, &rr.def.Enabled); err != nil {
			_ = rows.Close()
			return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed scanning framework_routes")
		}
		idMap[rr.internalID] = rr.def.RouteID
		byInternal[rr.internalID] = len(routeRows)
		routeRows = append(routeRows, rr)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed iterating framework_routes")
	}
	for i := range routeRows {
		if routeRows[i].parentInternalID.Valid {
			routeRows[i].def.ParentRouteID = idMap[uint64(routeRows[i].parentInternalID.Int64)]
		}
	}

	// Load handlers.
	hRows, err := db.QueryContext(ctx, `
SELECT id, handler_id, route_internal_id, method, action_name, action_kind, renderer_name, view_name, layout_name, access_policy, recent_auth_required, enabled
FROM framework_route_handlers
ORDER BY id ASC`)
	if err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed loading framework_route_handlers")
	}
	type handlerLocator struct {
		routeIdx   int
		handlerIdx int
	}
	handlerLoc := make(map[uint64]handlerLocator)
	for hRows.Next() {
		var (
			hInternalID uint64
			rInternalID uint64
			viewName    sql.NullString
			layoutName  sql.NullString
			h           HandlerDefinition
		)
		if err := hRows.Scan(&hInternalID, &h.HandlerID, &rInternalID, &h.Method, &h.ActionName, &h.ActionKind, &h.RendererName, &viewName, &layoutName, &h.AccessPolicy, &h.RecentAuthRequired, &h.Enabled); err != nil {
			_ = hRows.Close()
			return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed scanning framework_route_handlers")
		}
		h.ViewName = viewName.String
		h.LayoutName = layoutName.String
		if rIdx, ok := byInternal[rInternalID]; ok {
			hIdx := len(routeRows[rIdx].def.Handlers)
			routeRows[rIdx].def.Handlers = append(routeRows[rIdx].def.Handlers, h)
			handlerLoc[hInternalID] = handlerLocator{routeIdx: rIdx, handlerIdx: hIdx}
		}
	}
	_ = hRows.Close()

	// Load handler permissions.
	pRows, err := db.QueryContext(ctx, `SELECT handler_internal_id, permission_name FROM framework_route_handler_permissions ORDER BY handler_internal_id, permission_name`)
	if err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed loading framework_route_handler_permissions")
	}
	for pRows.Next() {
		var hInternalID uint64
		var perm string
		if err := pRows.Scan(&hInternalID, &perm); err != nil {
			_ = pRows.Close()
			return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed scanning route handler permissions")
		}
		if loc, ok := handlerLoc[hInternalID]; ok {
			routeRows[loc.routeIdx].def.Handlers[loc.handlerIdx].Permissions = append(
				routeRows[loc.routeIdx].def.Handlers[loc.handlerIdx].Permissions,
				authorization.Permission(perm),
			)
		}
	}
	_ = pRows.Close()

	// Load input mappings.
	mRows, err := db.QueryContext(ctx, `SELECT handler_internal_id, destination, source_type, source_name, fixed_value_json, required FROM framework_route_input_mappings ORDER BY id ASC`)
	if err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed loading framework_route_input_mappings")
	}
	for mRows.Next() {
		var (
			hInternalID uint64
			sourceName  sql.NullString
			fixedJSON   sql.NullString
			m           InputMapping
		)
		if err := mRows.Scan(&hInternalID, &m.Destination, &m.SourceType, &sourceName, &fixedJSON, &m.Required); err != nil {
			_ = mRows.Close()
			return nil, yerrors.Wrap(err, yerrors.CodeDatabase, "failed scanning route input mappings")
		}
		m.SourceName = sourceName.String
		m.FixedValueJSON = fixedJSON.String
		if loc, ok := handlerLoc[hInternalID]; ok {
			routeRows[loc.routeIdx].def.Handlers[loc.handlerIdx].InputMappings = append(
				routeRows[loc.routeIdx].def.Handlers[loc.handlerIdx].InputMappings,
				m,
			)
		}
	}
	_ = mRows.Close()

	defs := make([]Definition, len(routeRows))
	for i, rr := range routeRows {
		defs[i] = rr.def
	}
	return Compile(defs, opts)
}
