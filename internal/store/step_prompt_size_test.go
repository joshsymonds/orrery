package store

import (
	"context"
	"reflect"
	"testing"
)

func TestPromptSizeRoundTripsRoleBytesAndSections(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	add := stepAddOf("s1")
	add.Role = "example-role"
	add.PromptBytes = 4096
	add.PromptSections = []PromptSection{{Name: "example-plan", Bytes: 3000}, {Name: "example-rules", Bytes: 900}}
	if err := s.ApplyEngine(ctx, []EngineOp{add}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine add: %v", err)
	}

	got, err := s.Step(ctx, "s1")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if got.Role != "example-role" || got.PromptBytes != 4096 ||
		!reflect.DeepEqual(got.PromptSections, add.PromptSections) {
		t.Fatalf("prompt size: got role %q bytes %d sections %+v, want example-role 4096 %+v",
			got.Role, got.PromptBytes, got.PromptSections, add.PromptSections)
	}
}

func TestPromptSizeReadsEmptyForRowAddedWithNone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	if err := s.ApplyEngine(ctx, []EngineOp{stepAddOf("s1")}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine add: %v", err)
	}

	got, err := s.Step(ctx, "s1")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if got.Role != "" || got.PromptBytes != 0 || got.PromptSections != nil {
		t.Fatalf("prompt size of a row added with none: got role %q bytes %d sections %+v, want empty, 0 and none",
			got.Role, got.PromptBytes, got.PromptSections)
	}
}
