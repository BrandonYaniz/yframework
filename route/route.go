package route

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/BrandonYaniz/yframework/action"
	"github.com/BrandonYaniz/yframework/auth"
	"github.com/BrandonYaniz/yframework/authorization"
	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/logging"
)

// SourceType enumerates allowed declarative route input mapping sources.
// Executable expressions, scripts, and SQL lookups are prohibited.
type SourceType string

const (
	SourcePath                 SourceType = "path"
	SourceQuery                SourceType = "query"
	SourceBody                 SourceType = "body"
	SourceHeader               SourceType = "header"
	SourceFixed                SourceType = "fixed"
	SourceContext              SourceType = "context"
	SourceUserIdentity         SourceType = "user_identity"
	SourceApplicationIdentity  SourceType = "application_identity"
	SourceInstallationIdentity SourceType = "installation_identity"
)

// blockedHeaderNames are protocol/security-sensitive headers consumed exclusively
// by framework infrastructure, never exposed as ordinary route input mappings.
var blockedHeaderNames = map[string]bool{
	"authorization":        true,
	"cookie":               true,
	"set-cookie":           true,
	"forwarded":            true,
	"x-forwarded-for":      true,
	"x-forwarded-host":     true,
	"x-forwarded-proto":    true,
	"x-real-ip":            true,
	"x-installation-token": true,
}

// IsBlockedHeader reports whether name is a protected framework header.
func IsBlockedHeader(name string) bool {
	return blockedHeaderNames[strings.ToLower(strings.TrimSpace(name))]
}

// InputMapping defines a single declarative binding from request/identity state
// into a concrete typed field on the target action's input struct.
type InputMapping struct {
	Destination    string
	SourceType     SourceType
	SourceName     string
	FixedValueJSON string
	Required       bool
}

// HandlerDefinition defines one enabled HTTP method handler on a logical Route.
type HandlerDefinition struct {
	HandlerID          string
	Method             string
	ActionName         string
	ActionKind         action.Kind
	RendererName       string
	ViewName           string
	LayoutName         string
	AccessPolicy       authorization.AccessPolicy
	RecentAuthRequired bool
	Permissions        []authorization.Permission
	InputMappings      []InputMapping
	Enabled            bool
}

// Definition describes a logical MariaDB-backed route and its method handlers.
type Definition struct {
	RouteID       string
	Name          string
	Path          string
	ParentRouteID string
	Enabled       bool
	Handlers      []HandlerDefinition
}

// ResolveInputs evaluates declarative InputMappings against an HTTP request,
// matched path parameters, and trusted framework identity without executing any scripts.
func ResolveInputs(h HandlerDefinition, r *http.Request, pathParams map[string]string, id *auth.RequestIdentity) (map[string]any, error) {
	if len(h.InputMappings) == 0 {
		return nil, nil
	}
	out := make(map[string]any, len(h.InputMappings))
	for _, m := range h.InputMappings {
		var (
			val   any
			found bool
		)
		switch m.SourceType {
		case SourcePath:
			v, ok := pathParams[m.SourceName]
			if ok {
				val, found = v, true
			}
		case SourceQuery:
			q := r.URL.Query()
			if q.Has(m.SourceName) {
				val, found = q.Get(m.SourceName), true
			}
		case SourceHeader:
			if IsBlockedHeader(m.SourceName) {
				return nil, yerrors.New(yerrors.CodeForbidden, "security-sensitive header cannot be mapped as action input")
			}
			if v := r.Header.Get(m.SourceName); v != "" {
				val, found = v, true
			}
		case SourceFixed:
			if m.FixedValueJSON != "" {
				var parsed any
				if err := json.Unmarshal([]byte(m.FixedValueJSON), &parsed); err != nil {
					return nil, yerrors.Wrap(err, yerrors.CodeConfigInvalid, "invalid fixed_value_json in route input mapping")
				}
				val, found = parsed, true
			}
		case SourceContext:
			switch m.SourceName {
			case "request_id":
				if rid := logging.RequestIDFromContext(r.Context()); rid != "" {
					val, found = rid, true
				}
			case "trace_id":
				if tid := logging.TraceIDFromContext(r.Context()); tid != "" {
					val, found = tid, true
				}
			}
		case SourceUserIdentity:
			if id != nil && id.User != nil {
				switch m.SourceName {
				case "", "user_id":
					val, found = id.User.UserID, true
				case "session_id":
					if id.User.SessionID != "" {
						val, found = id.User.SessionID, true
					}
				case "auth_method":
					val, found = string(id.User.AuthMethod), true
				}
			}
		case SourceApplicationIdentity:
			if id != nil && id.Application != nil {
				switch m.SourceName {
				case "", "application_id":
					val, found = id.Application.ApplicationID, true
				case "name":
					val, found = id.Application.Name, true
				}
			}
		case SourceInstallationIdentity:
			if id != nil && id.Installation != nil {
				switch m.SourceName {
				case "", "installation_id":
					val, found = id.Installation.InstallationID, true
				}
			}
		case SourceBody:
			// Full JSON body decoding is handled directly by action.BoundAction.Execute.
			continue
		default:
			return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("unsupported input mapping source_type %q", m.SourceType))
		}

		if !found {
			if m.Required {
				return nil, yerrors.New(yerrors.CodeValidationFailed, "missing required input", yerrors.WithField(m.Destination, "required", "required mapped input is missing"))
			}
			continue
		}
		out[m.Destination] = val
	}
	return out, nil
}
