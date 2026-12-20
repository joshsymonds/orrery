package store

import (
	"testing"
	"time"
)

// A Director can work several Designs. Its newest judgment alone cannot
// close the whole session or provide the session title.
func TestOrdinaryDeliverySharedDirectorNeedsIndependentClosure(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	ctx := t.Context()
	if _, ok, err := s.OrdinaryConversation(ctx, "plain"); err != nil || ok {
		t.Fatalf("a conversation without a Design received delivery metadata: ok=%t err=%v", ok, err)
	}
	facts, ok, err := s.OrdinaryConversation(ctx, "writer")
	if err != nil || !ok || facts.Design != graphDesignID {
		t.Fatalf("single Design: %+v %t %v", facts, ok, err)
	}
	other := Design{ID: "second-design", Title: "A second design", Conversation: "writer", Created: time.Unix(200, 0)}
	if err = s.CreateDesign(ctx, other); err != nil {
		t.Fatal(err)
	}
	if facts, ok, err = s.OrdinaryConversation(ctx, "writer"); err != nil || ok {
		t.Fatalf("used one Design to close a shared session: %+v %t %v", facts, ok, err)
	}
}

func TestOrdinaryDeliveryHeadlineRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	at := time.Unix(200, 0)
	if err := s.SetSessionHeadline(ctx, "writer", "Waiting.", "Waiting.", at); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyEngine(ctx, []EngineOp{
		EngineBlock{ID: "writer", Kind: "text", Role: "assistant", MessageID: "final", Text: "Fulfilled."},
		EngineTurnEnded{ID: "writer", Subtype: "success"},
	}, at); err != nil {
		t.Fatal(err)
	}
	due, err := s.MissedDirectorHeadlines(ctx)
	if err != nil || len(due) != 1 || due[0] != "writer" {
		t.Fatalf("missed Director after restart = %v, %v", due, err)
	}
	if err = s.SetSessionHeadline(ctx, "writer", "Fulfilled.", "Fulfilled.", at); err != nil {
		t.Fatal(err)
	}
	if due, err = s.MissedDirectorHeadlines(ctx); err != nil || len(due) != 0 {
		t.Fatalf("already current after restart = %v, %v", due, err)
	}
	if err = s.SetSessionHeadline(ctx, "writer", "Earlier", "Earlier", at); err != nil {
		t.Fatal(err)
	}
	other := Design{ID: "another", Title: "Another", Conversation: "writer", Created: at}
	if err = s.CreateDesign(ctx, other); err != nil {
		t.Fatal(err)
	}
	if due, err = s.MissedDirectorHeadlines(ctx); err != nil || len(due) != 0 {
		t.Fatalf("shared Director after restart = %v, %v", due, err)
	}
}
