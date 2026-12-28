package action

import (
	"context"
	"testing"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/validation"
)

type sampleInput struct {
	ID     uint64 `json:"id"`
	Title  string `json:"title"`
	Active bool   `json:"active"`
}

func (s sampleInput) Validate() error {
	v := validation.New()
	v.Required("title", s.Title)
	return v.Err()
}

type sampleOutput struct {
	Summary string `json:"summary"`
}

func TestActionRegisterDispatchConversionAndValidation(t *testing.T) {
	reg := NewRegistry()
	err := Register(reg, Metadata{
		Name:  "articles.create",
		Owner: "articles",
		Kind:  KindCommand,
	}, Func[sampleInput, sampleOutput](func(ctx context.Context, in sampleInput) (sampleOutput, error) {
		return sampleOutput{Summary: in.Title}, nil
	}))
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	reg.Freeze()

	bound, ok := reg.Get("articles.create")
	if !ok {
		t.Fatalf("expected action articles.create")
	}
	if !bound.HasInputField("id") || !bound.HasInputField("title") || bound.HasInputField("missing") {
		t.Fatalf("unexpected HasInputField results: %+v", bound.InputFields)
	}

	// Valid body + path override.
	res, err := bound.Execute(context.Background(), map[string]any{"id": "42", "active": "true"}, []byte(`{"title":"Hello"}`))
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	out, ok := res.(sampleOutput)
	if !ok || out.Summary != "Hello" {
		t.Fatalf("unexpected output: %#v", res)
	}

	// Bad integer conversion fails with validation error.
	if _, err := bound.Execute(context.Background(), map[string]any{"id": "not-a-num", "title": "Hi"}, nil); !yerrors.IsCode(err, yerrors.CodeValidationFailed) {
		t.Fatalf("expected CodeValidationFailed on bad uint conversion, got %v", err)
	}

	// Missing required title triggers Validatable.Validate().
	if _, err := bound.Execute(context.Background(), map[string]any{"id": "1"}, []byte(`{"title":"   "}`)); !yerrors.IsCode(err, yerrors.CodeValidationFailed) {
		t.Fatalf("expected CodeValidationFailed on blank title, got %v", err)
	}

	// Unknown JSON body field rejected.
	if _, err := bound.Execute(context.Background(), nil, []byte(`{"title":"Hi","rogue":1}`)); !yerrors.IsCode(err, yerrors.CodeInvalidInput) {
		t.Fatalf("expected CodeInvalidInput for unknown body field, got %v", err)
	}
}
