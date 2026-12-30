package enginehost

import (
	"testing"

	"github.com/joshsymonds/vada/internal/hostexec"
	"github.com/joshsymonds/vada/internal/store"
)

func TestConversationMoveAuthority(t *testing.T) {
	t.Parallel()
	m, _ := newTestManager(t, fakeClaudePath(t))
	m.files = hostexec.LocalHosts()
	ctx := t.Context()
	db, err := m.placementStore()
	if err != nil {
		t.Fatal(err)
	}
	const id = "12345678901234567890123456789012"
	if err = db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: id, Kind: store.KindEngine, Host: testHostName, Dir: t.TempDir()},
	}, m.now()); err != nil {
		t.Fatal(err)
	}
	req := MoveRequest{ID: id, Host: testHostName, Operation: "place", Model: "sonnet"}
	ask := func(key, words string, verified bool) {
		t.Helper()
		req.instruction = words
		if err := db.ApplyEngine(ctx, []store.EngineOp{
			store.EnginePrompt{
				ID:            id,
				PromptID:      key,
				Text:          words,
				OwnerVerified: verified,
				Sender:        store.PromptSenderOwner,
			},
		}, m.now()); err != nil {
			t.Fatal(err)
		}
	}
	refuse := func() {
		t.Helper()
		if _, e := m.Move(ctx, req); e == nil {
			t.Fatal("moved", req)
		}
	}
	const words = "Move to " + testHostName + " using sonnet"
	ask("fake", words, false)
	refuse()
	ask("quoted", "They said “"+words+"”", true)
	refuse()
	ask("other", "Move to some-other-host using sonnet", true)
	refuse()
	ask("question", "Is it possible to "+words+"?", true)
	refuse()
	ask("wrong host", "Move to another using sonnet. Why not "+testHostName+" instead?", true)
	refuse()
	ask("move", words+". How long will it take?", true)
	p, err := m.Move(ctx, req)
	if err != nil || p.Generation != 1 || p.Desired.Model != "sonnet" {
		t.Fatal(p, err)
	}
	if err = m.restoreMoves(ctx); err != nil {
		t.Fatal(err)
	}
	if p, err = m.Move(ctx, req); err != nil || p.Generation != 1 {
		t.Fatal("lost receipt", p, err)
	}
	req.ExpectedGeneration = 1
	req.Operation = "again"
	refuse()
}
