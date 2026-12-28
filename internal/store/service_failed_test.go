package store_test

import (
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestFailedServiceReceipt(t *testing.T) {
	ctx := t.Context()
	s, raw := openClientMessageStore(t)
	const id = "session-a"
	msg := sentClientMessage("request", 1)
	msg.Kind = store.ServiceSay
	if _, _, err := s.StoreClientMessage(ctx, msg); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: id, Kind: store.KindService, State: "working"},
		store.EnginePrompt{
			ID:            id,
			PromptID:      msg.ID,
			Sender:        store.PromptSenderOwner,
			OwnerVerified: true,
			Text:          "lift hold",
		},
	}, time.Unix(msg.Received, 0)); err != nil {
		t.Fatal(err)
	}
	fail := func() error {
		return s.ChangeClientMessage(ctx, msg.ID, "failed", "unavailable", "lost reply", msg.Received+1)
	}
	// A failed answer write must leave the receipt resumable.
	if _, err := raw.ExecContext(
		ctx,
		"ALTER TABLE events ADD CONSTRAINT reject_reply CHECK (kind <> 'engine_block')",
	); err != nil {
		t.Fatal(err)
	}
	if err := fail(); err == nil {
		t.Fatal("failed receipt committed without its answer")
	}
	if saved, err := s.ClientMessage(ctx, msg.ID); err != nil || saved.State != "sent" || !saved.Told {
		t.Fatal(saved, err)
	}
	if _, err := raw.ExecContext(ctx, "ALTER TABLE events DROP CONSTRAINT reject_reply"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := fail(); err != nil {
			t.Fatal(err)
		}
	}
	if saved, err := s.ClientMessage(ctx, msg.ID); err != nil || saved.State != "failed" || saved.Told {
		t.Fatal(saved, err)
	}
	turns, err := s.ServiceTurns(ctx, id)
	if err != nil || len(turns) != 1 || !strings.Contains(turns[0].Reply, "couldn't confirm") {
		t.Fatal(turns, err)
	}
	var replies int
	if err = raw.QueryRowContext(ctx, "SELECT count(*) FROM events WHERE kind = 'engine_block'").
		Scan(&replies); err != nil ||
		replies != 1 {
		t.Fatal(replies, err)
	}
	rows, err := s.ConversationProjects(ctx, "", false)
	if err != nil || len(rows) != 1 || rows[0].State != "done" || rows[0].LatestReply != turns[0].Reply {
		t.Fatal(rows, err)
	}
}
