package hooks

import (
	"context"
	stderrors "errors"
	"reflect"
	"testing"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

func TestHookRegistryOrderAbortAndFreeze(t *testing.T) {
	reg := NewRegistry()
	var ran []string

	if err := reg.Register("before.save", "compA", func(ctx context.Context, payload any) error {
		ran = append(ran, "A")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register("before.save", "compB", func(ctx context.Context, payload any) error {
		ran = append(ran, "B")
		return stderrors.New("abort")
	}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register("before.save", "compC", func(ctx context.Context, payload any) error {
		ran = append(ran, "C")
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	reg.Freeze()
	if err := reg.Register("before.save", "late", func(ctx context.Context, payload any) error { return nil }); !yerrors.IsCode(err, yerrors.CodeFrozen) {
		t.Fatalf("expected CodeFrozen, got %v", err)
	}

	if err := reg.Run(context.Background(), "before.save", nil); err == nil {
		t.Fatalf("expected hook abort error")
	}
	if !reflect.DeepEqual(ran, []string{"A", "B"}) {
		t.Fatalf("ran = %v, want [A B]", ran)
	}
}
