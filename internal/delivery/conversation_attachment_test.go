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
	r := f.instructionRequest(t, "attach", "Attach Design example to this conversation, please.")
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

func TestConversationControlUnstartedHandoff(t *testing.T) {
	f, ctx := controlConversation(t)
	a := &v1.AgreeRequest{
		DesignId:    "list",
		OperationId: "agree",
		Repository:  f.repo,
		Base:        f.base,
		Intent:      "List",
		Blueprints:  []*v1.Blueprint{{Id: "empty", Expected: "Show []"}},
	}
	s, err := f.load(ctx, a.DesignId)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.applyAgreement(ctx, s, a); err != nil {
		t.Fatal(err)
	}
	if err = f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	transfer := func(op, words string) *connect.Request[v1.ControlRequest] {
		r := f.instructionRequest(t, op, words)
		r.Msg.DesignId, r.Msg.ExpectedVersion = s.id, s.version
		r.Msg.Action = &v1.ControlRequest_DirectorSession{DirectorSession: controlSession}
		return r
	}
	read := connect.NewRequest(&v1.ReadDesignRequest{DesignId: s.id, Part: handoffPart})
	read.Header().Set(protocol.HeaderSession, controlSession)
	deny := func(op, words string) {
		t.Helper()
		away := transfer(op, words)
		if _, err := f.ReadDesign(ctx, read); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Error("unexpected handoff view", words, err)
		}
		if _, err := f.Control(ctx, away); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Error("unexpected Director transfer", words, err)
		}
		if after, e := f.load(ctx, s.id); e != nil || !after.unbound() || after.version != s.version {
			t.Fatal("refused handoff changed the Design", words, e)
		}
	}
	deny("away", "Transfer Design list from this chat to the other one.")
	const outgoing = "Transfer Design list in this chat, along with its history, to the other session."
	deny("aside", outgoing)
	deny("notes", "Transfer Design list in this conversation, with its history and notes, to the other session.")
	deny("copy", "Transfer Design list, with a copy to this chat, to the other session.")
	deny("receipt", "From this conversation, transfer Design list elsewhere, then send the receipt to this chat.")
	deny("file", "Find the receipt for Design list, attach it here.")
	deny("forward", "Find the receipt for Design list, transfer it to this chat.")
	r := transfer("handoff", "Transfer Design list from the other one to this chat, please.")
	if _, err = f.ReadDesign(ctx, read); err != nil {
		t.Fatal(err)
	}
	original := s.record.AgreementCheckoutId
	s.record.AgreementCheckoutId = ""
	if f.attachable(ctx, s, controlSession, r.Msg.OwnerInstruction) {
		t.Fatal("attached legacy agreement by path alone")
	}
	s.record.AgreementCheckoutId = original
	if err = os.Rename(f.repo+"/.git", f.repo+"/saved"); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(f.repo+"/.git", 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Control(ctx, r); err == nil {
		t.Fatal("attached replacement checkout")
	}
	if err = os.Remove(f.repo + "/.git"); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(f.repo+"/saved", f.repo+"/.git"); err != nil {
		t.Fatal(err)
	}
	if _, err = f.restarted().Control(ctx, r); err != nil {
		t.Fatal(err)
	}
	after, err := f.load(ctx, s.id)
	if err != nil || after.Execution != paused || after.DirectorSession != controlSession ||
		after.agreement().AuthorizeWork ||
		after.Environment != nil {
		t.Fatal("handoff changed execution inputs or authority", err)
	}

	// Once attached, the same conversation can transfer the Design away.
	// A separate question must not hide the resolved destination in history.
	f.addChat(t, nextChat, "Planning")
	away := transfer("outgoing", "What is pending? "+outgoing)
	away.Msg.ExpectedVersion = after.version
	away.Msg.Action = &v1.ControlRequest_DirectorSession{DirectorSession: "other"}
	if _, err = f.Control(ctx, away); err != nil {
		t.Fatal(err)
	}
	f.addChat(t, thirdChat, "Later")
	if _, err = f.restarted().Control(ctx, away); err != nil {
		t.Fatal(err)
	}
	moved, err := f.load(ctx, s.id)
	if err != nil {
		t.Fatal(err)
	}
	if moved.version != after.version+1 || moved.DirectorSession != nextChat ||
		moved.History[len(moved.History)-1].Detail != nextChat {
		t.Fatal("expected one transfer to the original destination", moved.Design)
	}
}

func TestHandoffNamesOneDesign(t *testing.T) {
	t.Parallel()
	for _, words := range []string{
		"Attach Design other here and inspect list",
		"Attach Design list or Design other here",
		"In this chat, transfer Design list to the other one.",
		"Transfer Design list to the other one. Report back here.",
		"Transfer Design list elsewhere. Send the receipt to this chat.",
		"Transfer Design list elsewhere and send the receipt to this session.",
		"Transfer Design list elsewhere, then send the receipt to this chat.",
		"Transfer Design list elsewhere, send the receipt to this chat.",
		"Transfer Design list elsewhere then post the result in this conversation.",
		"Transfer Design list elsewhere with a copy to this session.",
		"Transfer Design list from my old chat elsewhere with a copy to this session.",
		"Transfer Design list here, to the other session.",
		"Transfer Design list here, with its history, into the other conversation.",
		"Design list, transfer it in this session, including its notes, to the other chat.",
		"Transfer Design list, along with its history, to the other session, send the receipt to this chat.",
		"Transfer Design list in this chat and to the other session.",
		"Transfer Design list here and then to the other session.",
		"Transfer Design list in this chat, then send it to the other session.",
		"Transfer Design list here and hand it off to the other chat.",
		"Transfer Design list to this chat and the other session.",
		"Transfer Design list, with a copy to this chat, elsewhere.",
		"Transfer Design list, to this chat for the receipt, to the other session.",
		"Transfer Design list, send the receipt, to this chat.",
		"Transfer Design list from this chat, with its notes, to this session.",
		"Transfer the receipt for Design list to this chat.",
		"Attach a copy of Design list to this conversation.",
		"Regarding the file for Design list, please attach it to this conversation.",
		"Design list receipt, transfer it to this session.",
		"For Design list, find the receipt, attach it here.",
		"Find the receipt for Design list, hand it off to this chat.",
		"Inspect Design list. Transfer other to this conversation.",
		"Inspect Design list. Transfer _ to this conversation.",
	} {
		if explicitHandoff(words, "list", controlSession) {
			t.Error("ambiguous target", words)
		}
	}
	for _, words := range []string{
		"For Design list, please take over here.",
		"Design list, please transfer it to this conversation.",
		"Design list, please hand it off to this chat.",
		"Regarding Design list, attach it here.",
		"Please attach the Design list to this chat.",
		"Transfer Design list to this chat. Send the receipt to my phone.",
		"Transfer Design list to this chat, then send the receipt to my phone.",
		"Transfer Design list, along with its history, to this chat.",
		"Transfer Design list, with its history and notes, to this chat, please.",
		"Transfer Design list to this chat, send the receipt to my phone.",
		"Transfer Design list here and send the receipt to my phone.",
	} {
		if !explicitHandoff(words, "list", controlSession) {
			t.Error("refused named handoff", words)
		}
	}
}

func TestHandoffDirection(t *testing.T) {
	t.Parallel()
	for _, ref := range []string{"here", "this chat", "this conversation", "this session", controlSession} {
		if explicitHandoff("Transfer Design list here, from "+ref+".", "list", controlSession) {
			t.Error("ignored conflicting source after destination", ref)
		}
		if explicitHandoff("From "+ref+", transfer Design list to this chat.", "list", controlSession) {
			t.Error("ignored conflicting source before verb", ref)
		}
		if explicitHandoff("Transfer Design list from "+ref+" to the other one.", "list", controlSession) {
			t.Error("accepted source as destination", ref)
		}
		if !explicitHandoff("Please transfer Design list from the other one to "+ref+".", "list", controlSession) {
			t.Error("refused destination", ref)
		}
		if !explicitHandoff("From my old chat, transfer Design list, to "+ref+", please.", "list", controlSession) {
			t.Error("refused destination after comma", ref)
		}
	}
}

func TestHandoffTitlePunctuation(t *testing.T) {
	t.Parallel()
	for _, title := range []string{
		"Release (QA)", "Release: QA", "Release, QA", "Release;QA", "Release... QA", "St. Louis", "Go! Team",
		"Release Please", "Release!", "Named Team", "Hand It Off Now", "Chat Project Notes",
	} {
		for _, prefix := range []string{"named ", "called "} {
			words := "Transfer Design list to the chat " + prefix + title + ", please."
			address := handoffDestination(words, "list", controlSession)
			names, other := handoffNames(address)
			if other || matchingAddress(names, nextChat, title) != title {
				t.Errorf("destination %q became %q", title, names)
			}
		}
	}
}
