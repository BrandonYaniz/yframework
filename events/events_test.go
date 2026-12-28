package events

import (
	"bytes"
	"context"
	stderrors "errors"
	"strings"
	"testing"

	yerrors "github.com/BrandonYaniz/yframework/errors"
	"github.com/BrandonYaniz/yframework/logging"
)

func TestBusSubscribeTypedFreezeAndErrorIsolation(t *testing.T) {
	var logBuf bytes.Buffer
	logger := logging.NewStructuredLogger(logging.Options{
		Service: "test",
		Level:   logging.LevelInfo,
		Output:  &logBuf,
	})
	bus := NewBus(logger)

	var seen []string
	if err := SubscribeTyped(bus, "item.created", "sub1", func(ctx context.Context, name string) error {
		seen = append(seen, "sub1:"+name)
		return stderrors.New("sub1 failed")
	}); err != nil {
		t.Fatal(err)
	}
	if err := SubscribeTyped(bus, "item.created", "sub2", func(ctx context.Context, name string) error {
		seen = append(seen, "sub2:"+name)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	bus.Freeze()
	if err := bus.Subscribe("item.created", "late", func(ctx context.Context, payload any) error { return nil }); !yerrors.IsCode(err, yerrors.CodeFrozen) {
		t.Fatalf("expected CodeFrozen after Freeze, got %v", err)
	}

	errs := bus.Publish(context.Background(), "item.created", "book")
	if len(errs) != 1 {
		t.Fatalf("expected 1 subscriber error, got %v", errs)
	}
	if len(seen) != 2 || seen[0] != "sub1:book" || seen[1] != "sub2:book" {
		t.Fatalf("expected sub2 to still run after sub1 error, got %v", seen)
	}
	if !strings.Contains(logBuf.String(), `"event":"event.subscriber.failed"`) {
		t.Fatalf("expected structured event.subscriber.failed log, got: %s", logBuf.String())
	}
}
