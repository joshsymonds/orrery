package delivery

import (
	"os"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/store"
)

func TestConversationControlUnbound(t *testing.T) {
	f, ctx := controlConversation(t)
	s := f.state(t)
	s.record.Conversation = ""
	s.Execution = paused
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	read := func(id, part string) (*v1.ReadDesignResponse, error) {
		r := connect.NewRequest(&v1.ReadDesignRequest{DesignId: id, Part: part})
		r.Header().Set(protocol.HeaderSession, controlSession)
		res, err := f.ReadDesign(ctx, r)
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}
	for _, words := range []string{"Attach the Design here", "Inspect Design example", "Inspect Design example here", "Do not attach Design example here", "They said “Attach example here”", "Attach example here?"} {
		_ = f.instructionRequest(t, protocol.NewDeliverySession(engineer), words)
		if _, err := read(s.id, "handoff"); err == nil {
			t.Fatal("exposed a Design", words)
		}
	}
	r := f.instructionRequest(t, "attach", "Attach Design example to this conversation")
	r.Msg.Action = &v1.ControlRequest_DirectorSession{DirectorSession: controlSession}
	if list, err := read("", ""); err != nil || len(list.Designs) != 0 {
		t.Fatal("enumerated private Designs", list, err)
	}
	if _, err := read(s.id, "index"); err == nil {
		t.Fatal("read unbound work")
	}
	view, err := read(s.id, "handoff")
	if err != nil ||
		!proto.Equal(
			view,
			&v1.ReadDesignResponse{Version: s.version, Design: &v1.Design{Generation: 1, Execution: paused}},
		) {
		t.Fatal("handoff projection", view, err)
	}
	other := proto.CloneOf(r.Msg)
	other.Action = &v1.ControlRequest_Execution{Execution: active}
	if _, e := f.Control(ctx, withControlSession(other)); e == nil {
		t.Fatal("unbound control")
	}
	if err = os.Rename(f.repo, f.repo+"-saved"); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(f.repo, 0700); err != nil {
		t.Fatal(err)
	}
	if _, e := f.Control(ctx, r); e == nil {
		t.Fatal("replaced checkout")
	}
	if err = os.Remove(f.repo); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(f.repo+"-saved", f.repo); err != nil {
		t.Fatal(err)
	}
	first, err := f.Control(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := f.restarted().Control(ctx, r)
	if err != nil || !proto.Equal(replay.Msg, first.Msg) {
		t.Fatal(replay, err)
	}
	after := f.state(t)
	if after.DirectorSession != controlSession || after.record.Conversation != controlSession ||
		after.Execution != paused || !proto.Equal(after.agreement(), s.agreement()) || len(after.Grants) != 0 {
		t.Fatal("changed authority", after.Design)
	}
}

func TestConversationControlCompetingOrigins(t *testing.T) {
	f, ctx := controlConversation(t)
	s := f.state(t)
	s.record.Conversation = ""
	s.record.Combination = new(v1.ShippingBatch)
	if s.unbound() {
		t.Fatal("synthetic Design available for handoff")
	}
	s.record.Combination = nil
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	const rival = "bcdeabcdeabcdeabcdeabcdeabcdeabc"
	const words = "Please hand off Design example to this conversation."
	r := f.instructionRequest(t, "claim", words)
	r.Msg.Action = &v1.ControlRequest_DirectorSession{DirectorSession: controlSession}
	if err := f.db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: rival, Kind: store.KindEngine, Host: f.host, Dir: f.repo},
		store.EnginePrompt{
			ID:            rival,
			PromptID:      "claim2",
			Text:          words,
			OwnerVerified: true,
			Sender:        store.PromptSenderOwner,
		},
	}, f.now()); err != nil {
		t.Fatal(err)
	}
	second := connect.NewRequest(proto.CloneOf(r.Msg))
	second.Header().Set(protocol.HeaderSession, rival)
	second.Msg.OperationId = "claim2"
	second.Msg.Action = &v1.ControlRequest_DirectorSession{DirectorSession: rival}
	other := commandPeer(t, f.Controller, rival)
	if !f.attachable(ctx, s, controlSession, words) || !f.attachable(other, s, rival, words) {
		t.Fatal("missing competing claim")
	}
	done := make(chan error, 1)
	go func() { _, err := f.Control(ctx, r); done <- err }()
	_, err := f.Control(other, second)
	first := <-done
	winner := controlSession
	if first != nil {
		winner = rival
	}
	after := f.state(t)
	if (first == nil) == (err == nil) || after.record.Conversation != winner || after.DirectorSession != winner ||
		after.version != s.version+1 {
		t.Fatal(first, err, after.Design)
	}
}
