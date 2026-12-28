// Package action defines yFramework's presentation-neutral typed Action[I, O]
// contract, Query/Command/Ingest metadata, and freeze-once private dispatcher.
package action

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/internal/registry"
	"github.com/BrandonYaniz/yframework/validation"
)

// Kind classifies the side-effect semantics of an action.
type Kind string

const (
	KindQuery   Kind = "query"
	KindCommand Kind = "command"
	KindIngest  Kind = "ingest"
)

// Validate checks whether k is a valid v1 action kind.
func (k Kind) Validate() error {
	switch k {
	case KindQuery, KindCommand, KindIngest:
		return nil
	default:
		return yerrors.New(yerrors.CodeInvalidInput, fmt.Sprintf("invalid action kind %q", k))
	}
}

// Action is the strongly typed, presentation-neutral application capability contract.
// Implementations must return domain result structs, never HTTP/HTML/JSON response objects.
type Action[I any, O any] interface {
	Execute(ctx context.Context, input I) (O, error)
}

// Func adapts a typed function into an Action[I, O].
type Func[I any, O any] func(ctx context.Context, input I) (O, error)

func (f Func[I, O]) Execute(ctx context.Context, input I) (O, error) {
	return f(ctx, input)
}

// Validatable may be implemented by typed action input structs for automatic
// structural validation prior to Execute.
type Validatable interface {
	Validate() error
}

// Metadata declares stable registration metadata for an action.
type Metadata struct {
	Name        string
	Owner       string
	Kind        Kind
	DefaultView string
	Description string
}

// InputFieldSpec describes one declarative mapping destination on an action's typed input struct.
type InputFieldSpec struct {
	Name     string
	GoField  string
	Kind     reflect.Kind
	Required bool
}

// BoundAction is the type-erased runtime entry stored inside the frozen registry
// for dynamic route/MCP/CLI dispatch.
type BoundAction struct {
	Meta        Metadata
	InputFields map[string]InputFieldSpec
	dispatch    func(ctx context.Context, mapped map[string]any, rawBody []byte) (any, error)
}

// Execute converts mapped inputs and optional JSON body into the concrete typed
// input struct I, validates it if Validatable, and invokes Action[I, O].Execute.
func (b BoundAction) Execute(ctx context.Context, mapped map[string]any, rawBody []byte) (any, error) {
	return b.dispatch(ctx, mapped, rawBody)
}

// HasInputField reports whether destination is a valid declared field on the action's input struct.
func (b BoundAction) HasInputField(destination string) bool {
	if destination == "$body" || destination == "" {
		return true
	}
	_, ok := b.InputFields[destination]
	return ok
}

// Registry holds frozen registered actions addressable by stable component-qualified names.
type Registry struct {
	entries *registry.FrozenMap[BoundAction]
}

// NewRegistry creates an empty action Registry.
func NewRegistry() *Registry {
	return &Registry{
		entries: registry.NewFrozenMap[BoundAction](nil),
	}
}

// Register registers a strongly typed Action[I, O] under meta.Name prior to Freeze.
func Register[I any, O any](reg *Registry, meta Metadata, act Action[I, O]) error {
	if reg == nil {
		return yerrors.New(yerrors.CodeComposition, "action registry is nil")
	}
	if act == nil {
		return yerrors.New(yerrors.CodeComposition, "action implementation is nil")
	}
	v := validation.New()
	v.Required("action.name", meta.Name)
	if meta.Name != "" {
		v.Identifier("action.name", meta.Name)
	}
	v.Required("action.owner", meta.Owner)
	if err := meta.Kind.Validate(); err != nil {
		v.Add("action.kind", "invalid_choice", "action kind must be query, command, or ingest")
	}
	if err := v.ErrWithCode(yerrors.CodeComposition, "invalid action metadata"); err != nil {
		return err
	}

	var zeroI I
	inType := reflect.TypeOf(zeroI)
	if inType != nil && inType.Kind() == reflect.Ptr {
		return yerrors.New(yerrors.CodeComposition, fmt.Sprintf("action %q input type must be a value struct, not a pointer", meta.Name))
	}
	if inType != nil && inType.Kind() != reflect.Struct {
		return yerrors.New(yerrors.CodeComposition, fmt.Sprintf("action %q input type must be a struct, got %s", meta.Name, inType.Kind()))
	}

	fieldSpecs, fieldIndex := inspectInputStruct(inType)

	bound := BoundAction{
		Meta:        meta,
		InputFields: fieldSpecs,
		dispatch: func(ctx context.Context, mapped map[string]any, rawBody []byte) (any, error) {
			var input I
			if len(rawBody) > 0 {
				dec := json.NewDecoder(strings.NewReader(string(rawBody)))
				dec.DisallowUnknownFields()
				if err := dec.Decode(&input); err != nil {
					return nil, yerrors.Wrap(err, yerrors.CodeInvalidInput, "invalid JSON request body")
				}
			}
			if len(mapped) > 0 && inType != nil {
				val := reflect.ValueOf(&input).Elem()
				vc := validation.New()
				for dest, rawVal := range mapped {
					idx, ok := fieldIndex[dest]
					if !ok {
						vc.Add(dest, "unknown_field", "unknown action input destination")
						continue
					}
					if err := assignField(val.FieldByIndex(idx), rawVal); err != nil {
						vc.Add(dest, "invalid_type", err.Error())
					}
				}
				if err := vc.Err(); err != nil {
					return nil, err
				}
			}
			if validatable, ok := any(&input).(Validatable); ok {
				if err := validatable.Validate(); err != nil {
					return nil, err
				}
			} else if validatable, ok := any(input).(Validatable); ok {
				if err := validatable.Validate(); err != nil {
					return nil, err
				}
			}
			return act.Execute(ctx, input)
		},
	}

	return reg.entries.Register(meta.Name, bound)
}

// Get retrieves a registered BoundAction by stable name.
func (r *Registry) Get(name string) (BoundAction, bool) {
	return r.entries.Get(name)
}

// Freeze locks the action registry against further registrations.
func (r *Registry) Freeze() { r.entries.Freeze() }

// IsFrozen reports whether the registry is frozen.
func (r *Registry) IsFrozen() bool { return r.entries.IsFrozen() }

// Names returns all registered action names in deterministic sorted order.
func (r *Registry) Names() []string { return r.entries.Keys() }

func inspectInputStruct(t reflect.Type) (map[string]InputFieldSpec, map[string][]int) {
	specs := make(map[string]InputFieldSpec)
	indices := make(map[string][]int)
	if t == nil {
		return specs, indices
	}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name := fieldKeyName(f)
		if name == "-" {
			continue
		}
		specs[name] = InputFieldSpec{
			Name:    name,
			GoField: f.Name,
			Kind:    f.Type.Kind(),
		}
		indices[name] = f.Index
	}
	return specs, indices
}

func fieldKeyName(f reflect.StructField) string {
	if tag := f.Tag.Get("json"); tag != "" {
		parts := strings.Split(tag, ",")
		if parts[0] != "" {
			return parts[0]
		}
	}
	return strings.ToLower(f.Name[:1]) + f.Name[1:]
}

func assignField(dst reflect.Value, raw any) error {
	if raw == nil {
		return nil
	}
	rv := reflect.ValueOf(raw)
	if rv.Type().AssignableTo(dst.Type()) {
		dst.Set(rv)
		return nil
	}
	switch dst.Kind() {
	case reflect.String:
		dst.SetString(fmt.Sprint(raw))
		return nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		switch v := raw.(type) {
		case string:
			n, err := validation.ParseIntStrict(v)
			if err != nil {
				return fmt.Errorf("expected integer")
			}
			if dst.OverflowInt(n) {
				return fmt.Errorf("integer out of range")
			}
			dst.SetInt(n)
			return nil
		case float64:
			if float64(int64(v)) != v {
				return fmt.Errorf("expected integer")
			}
			dst.SetInt(int64(v))
			return nil
		case int:
			dst.SetInt(int64(v))
			return nil
		case int64:
			dst.SetInt(v)
			return nil
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		switch v := raw.(type) {
		case string:
			u, err := strconv.ParseUint(v, 10, 64)
			if err != nil || dst.OverflowUint(u) {
				return fmt.Errorf("expected unsigned integer")
			}
			dst.SetUint(u)
			return nil
		case float64:
			if v < 0 || float64(uint64(v)) != v {
				return fmt.Errorf("expected unsigned integer")
			}
			dst.SetUint(uint64(v))
			return nil
		case uint64:
			dst.SetUint(v)
			return nil
		}
	case reflect.Float32, reflect.Float64:
		switch v := raw.(type) {
		case string:
			f, err := validation.ParseFloatStrict(v)
			if err != nil {
				return fmt.Errorf("expected number")
			}
			dst.SetFloat(f)
			return nil
		case float64:
			dst.SetFloat(v)
			return nil
		}
	case reflect.Bool:
		switch v := raw.(type) {
		case string:
			b, err := strconv.ParseBool(v)
			if err != nil {
				return fmt.Errorf("expected boolean")
			}
			dst.SetBool(b)
			return nil
		case bool:
			dst.SetBool(v)
			return nil
		}
	}
	return fmt.Errorf("cannot assign %T to %s", raw, dst.Type())
}
