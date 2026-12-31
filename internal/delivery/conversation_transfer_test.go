package delivery

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/enginehost"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/store"
	"github.com/joshsymonds/vada/internal/waittest"
)

const (
	nextChat   = "bcdeabcdeabcdeabcdeabcdeabcdeabc"
	thirdChat  = "cdeabcdeabcdeabcdeabcdeabcdeabcd"
	otherWords = "Transfer Design example in this chat, along with its history, to the other session."
)

func boundConversation(t *testing.T) (*captureFixture, context.Context) {
	t.Helper()
	f, ctx := controlConversation(t)
	s := f.state(t)
	s.DirectorSession = controlSession
	s.change("render").Engineer = engineer
	s.Execution = paused
	s.Instructions = []*v1.ShippingInstruction{{Hold: true, Text: "Keep publication on hold"}}
	s.notify(controlSession, engineer, "question format")
	s.Notices[0].QuestionId, s.Notices[0].DeliveredTo = "format", controlSession
	s.notify(controlSession, engineer, "done")
	s.Notices[1].Acknowledged = true
	s.Waits = []*v1.Dependency{
		{Recipient: controlSession, Reason: &v1.Signal{Event: "device"}},
		{Recipient: engineer, Reason: &v1.Signal{Event: "format", QuestionId: "format", Detail: "Which format?"}},
	}
	f.history(s, controlSession, "prior", "note", "keep this", subject(designKind, s.id))
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	return f, ctx
}

func (f *captureFixture) addChat(t *testing.T, id, title string) {
	t.Helper()
	if err := f.db.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: id, Kind: store.KindEngine, Host: f.host, Dir: f.repo},
	}, f.now()); err != nil {
		t.Fatal(err)
	}
	if err := f.db.RenameSession(t.Context(), id, title); err != nil {
		t.Fatal(err)
	}
}

func (f *captureFixture) route(t *testing.T, op, words, to string) *connect.Request[v1.ControlRequest] {
	t.Helper()
	r := f.instructionRequest(t, op, words)
	r.Msg.Action = &v1.ControlRequest_DirectorSession{DirectorSession: to}
	return r
}

func TestConversationControlTransfer(t *testing.T) {
	f, ctx := boundConversation(t)
	f.addChat(t, nextChat, "Planning")
	if err := f.db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: thirdChat, Kind: store.KindEngine, Host: f.host, Dir: t.TempDir()},
		store.EngineAdd{ID: protocol.NewDeliverySession(engineer), Kind: store.KindEngine, Host: f.host, Dir: f.repo},
		store.EnginePrompt{
			ID:            nextChat,
			PromptID:      "old",
			Text:          "Resume Design example",
			OwnerVerified: true,
			Sender:        store.PromptSenderOwner,
		},
	}, f.now()); err != nil {
		t.Fatal(err)
	}
	before := f.state(t)
	r := f.route(t, "handoff", otherWords, "other")
	got, err := f.Control(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	f.addChat(t, "efabcdefabcdefabcdefabcdefabcdef", "Later")
	restart := f.restarted()
	replay, err := restart.Control(ctx, r)
	if err != nil || !proto.Equal(got.Msg, replay.Msg) {
		t.Fatal(replay, err)
	}
	s := f.state(t)
	if s.version != before.version+1 || s.DirectorSession != nextChat || s.record.Conversation != nextChat ||
		s.Execution != paused || !proto.Equal(s.agreement(), before.agreement()) ||
		!proto.Equal(s.Instructions[0], before.Instructions[0]) || !proto.Equal(s.History[0], before.History[0]) ||
		s.History[len(s.History)-1].Detail != nextChat || s.History[len(s.History)-1].Actor != controlSession {
		t.Fatal("changed scope or lost transfer history", s.Design)
	}
	if len(s.Notices) != 3 || s.Notices[0].Recipient != nextChat || s.Notices[0].DeliveredTo != "" ||
		s.Notices[0].QuestionId != "format" || !proto.Equal(s.Notices[1], before.Notices[1]) ||
		s.Waits[0].Recipient != nextChat || s.Waits[0].Satisfied {
		t.Fatal("lost outstanding work", s.Design)
	}
	read := connect.NewRequest(&v1.ReadDesignRequest{DesignId: s.id, Part: "history"})
	read.Header().Set(protocol.HeaderSession, controlSession)
	if _, err = restart.ReadDesign(ctx, read); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal("former reader", err)
	}
	old := f.instructionRequest(t, "former", "Resume Design example")
	old.Msg.Action = &v1.ControlRequest_Execution{Execution: active}
	if _, err = restart.Control(ctx, old); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal("former controller", err)
	}
	dest := commandPeer(t, restart, nextChat)
	read.Header().Set(protocol.HeaderSession, nextChat)
	if _, err = restart.ReadDesign(dest, read); err != nil {
		t.Fatal(err)
	}
	old.Header().Set(protocol.HeaderSession, nextChat)
	old.Msg.OperationId = "resume"
	if _, err = restart.Control(dest, old); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatal("stale destination prompt", err)
	}
	if err = f.db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePrompt{
			ID:            nextChat,
			PromptID:      "new",
			Text:          old.Msg.OwnerInstruction,
			OwnerVerified: true,
			Sender:        store.PromptSenderOwner,
		},
	}, f.now()); err != nil {
		t.Fatal(err)
	}
	if _, err = restart.Control(dest, old); err != nil || f.state(t).Execution != active {
		t.Fatal("destination control", err)
	}
}

func TestConversationControlTransferQuestion(t *testing.T) {
	f, ctx := boundConversation(t)
	f.addChat(t, nextChat, "Planning")
	s := f.state(t)
	s.Execution = active
	// A reminder and the original prompt address one outstanding question.
	s.notify(controlSession, engineer, "question format")
	s.Notices[2].QuestionId = "format"
	s.notify(controlSession, engineer, "question resolved")
	s.Notices[3].QuestionId, s.Notices[3].DeliveredTo = "resolved", controlSession
	s.Waits = append(
		s.Waits,
		&v1.Dependency{
			Recipient: engineer,
			Satisfied: true,
			Reason:    &v1.Signal{Event: "resolved", QuestionId: "resolved"},
		},
	)
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	r := f.route(t, "handoff", "Transfer Design example from this chat to the other session named Planning.", nextChat)
	if _, err := f.Control(ctx, r); err != nil {
		t.Fatal(err)
	}
	restart := f.restarted()
	current, err := restart.load(ctx, s.id)
	if err != nil {
		t.Fatal(err)
	}
	deliverOriginNotice(t, restart, current, "Which format?")
	deliverOriginNotice(t, restart, current, "Director transferred")
	answer := connect.NewRequest(
		&v1.ActRequest{DesignId: s.id, Generation: s.Generation, OperationId: "answer", Action: &v1.ActRequest_Answer{
			Answer: &v1.Signal{Event: "format", QuestionId: "format", Detail: "CSV"},
		}},
	)
	answer.Header().Set(protocol.HeaderSession, controlSession)
	if _, err := restart.Act(ctx, answer); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal("old Director answered", err)
	}
	answer.Header().Set(protocol.HeaderSession, nextChat)
	if _, err := restart.Act(commandPeer(t, restart, nextChat), answer); err != nil || !f.state(t).Waits[1].Satisfied {
		t.Fatal("new Director could not answer", err)
	}
}

func TestConversationControlTransferInFlight(t *testing.T) {
	f, ctx := boundConversation(t)
	f.addChat(t, nextChat, "Planning")
	s := f.state(t)
	s.Execution = active
	s.Notices[0].DeliveredTo = ""
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	started := make(chan context.Context, 1)
	release := make(chan struct{})
	defer close(release)
	f.DirectorEvent = func(dispatch context.Context, _ enginehost.DeliverRequest) error {
		started <- dispatch
		select {
		case <-dispatch.Done():
			return dispatch.Err()
		case <-release:
			return enginehost.ErrSessionBusy
		}
	}
	if err := f.dispatchDirector(ctx, s); err != nil {
		t.Fatal(err)
	}
	guard, stop := waittest.Guard(t)
	defer stop()
	var dispatch context.Context
	select {
	case dispatch = <-started:
	case <-guard:
		t.Fatal("Director wake did not start")
	}
	r := f.route(t, "transfer", otherWords, nextChat)
	if _, err := f.Control(ctx, r); err != nil {
		t.Fatal(err)
	}
	if dispatch.Err() == nil {
		t.Fatal("former Director wake still active")
	}
	f.Wait()
	deliverOriginNotice(t, f.Controller, f.state(t), "Which format?")
}

func TestConversationControlTransferChoice(t *testing.T) {
	f, ctx := boundConversation(t)
	version := f.state(t).version
	deny := func(r *connect.Request[v1.ControlRequest], want connect.Code) {
		t.Helper()
		_, err := f.Control(ctx, r)
		after, e := f.load(ctx, r.Msg.DesignId)
		if e != nil {
			t.Fatal(e)
		}
		if connect.CodeOf(err) != want || after.version != version ||
			after.DirectorSession != controlSession || after.record.Conversation != controlSession {
			t.Fatalf("%s: Director %q at version %d, want %v, got %v",
				r.Msg.OperationId, after.DirectorSession, after.version, want, err)
		}
	}
	deny(f.route(t, "missing", otherWords, "other"), connect.CodePermissionDenied)
	f.addChat(t, nextChat, "Project Notes")
	deny(f.route(t, "location", "Transfer Design example in Project Notes.", nextChat), connect.CodePermissionDenied)
	if err := f.db.RenameSession(ctx, controlSession, "Project Notes"); err != nil {
		t.Fatal(err)
	}
	deny(
		f.route(t, "same-as-origin", "Transfer Design example to Project Notes.", nextChat),
		connect.CodeInvalidArgument,
	)
	if err := f.db.RenameSession(ctx, controlSession, "Current"); err != nil {
		t.Fatal(err)
	}
	deny(
		f.route(t, "qualifier", "Transfer Design example to the other session called Plans.", "other"),
		connect.CodePermissionDenied,
	)
	deny(
		f.route(t, "source", "Transfer Design example from the other session to this chat.", nextChat),
		connect.CodePermissionDenied,
	)
	deny(
		f.route(t, "copy", "Transfer the receipt for Design example to the other session.", nextChat),
		connect.CodePermissionDenied,
	)
	deny(
		f.route(
			t,
			"local",
			"Transfer Design example to this chat, then send the receipt to the other session.",
			nextChat,
		),
		connect.CodePermissionDenied,
	)
	f.addChat(t, thirdChat, "Planning")
	deny(f.route(t, "ambiguous", otherWords, nextChat), connect.CodeInvalidArgument)
	deny(f.route(t, "guess", otherWords, "other"), connect.CodeInvalidArgument)
	deny(f.route(t, "wrong", "Transfer Design example to Project Notes.", thirdChat), connect.CodePermissionDenied)
	deny(f.route(t, "unmentioned", "Pause Design example.", thirdChat), connect.CodePermissionDenied)
	deny(f.route(t, "wrong-id", "Transfer Design example to "+thirdChat+".", nextChat), connect.CodePermissionDenied)
	if err := f.db.RenameSession(ctx, thirdChat, "Project Notes"); err != nil {
		t.Fatal(err)
	}
	deny(f.route(t, "same-title", "Transfer Design example to Project Notes.", nextChat), connect.CodeInvalidArgument)
	if err := f.db.RenameSession(ctx, thirdChat, "Chat Project Notes"); err != nil {
		t.Fatal(err)
	}
	const prefixed = "Transfer Design example to Chat Project Notes."
	deny(f.route(t, "prefix", prefixed, nextChat), connect.CodeInvalidArgument)
	deny(f.route(t, "literal", prefixed, thirdChat), connect.CodeInvalidArgument)
	if err := f.db.RenameSession(ctx, thirdChat, "Project  Notes"); err != nil {
		t.Fatal(err)
	}
	deny(f.route(t, "spacing", "Transfer Design example to Project  Notes.", nextChat), connect.CodeInvalidArgument)
	if err := f.db.RenameSession(ctx, thirdChat, "Project Notes!"); err != nil {
		t.Fatal(err)
	}
	deny(f.route(t, "punctuation", "Transfer Design example to Project Notes!", nextChat), connect.CodeInvalidArgument)
	const withThanks = "Transfer Design example to the chat named Project Notes! Thanks."
	deny(f.route(t, "thanks", withThanks, thirdChat), connect.CodeInvalidArgument)
	deny(f.route(t, "thanks-other", withThanks, nextChat), connect.CodeInvalidArgument)
	if err := f.db.RenameSession(ctx, thirdChat, "Project Notes Please"); err != nil {
		t.Fatal(err)
	}
	deny(
		f.route(t, "courtesy", "Transfer Design example to the chat named Project Notes Please.", nextChat),
		connect.CodeInvalidArgument,
	)
	if err := f.db.RenameSession(ctx, thirdChat, "Planning"); err != nil {
		t.Fatal(err)
	}
	r := f.route(t, "named", withThanks, "Project Notes")
	if _, err := f.Control(ctx, r); err != nil || f.state(t).DirectorSession != nextChat {
		t.Fatal(err)
	}
}

func TestConversationControlTransferTitle(t *testing.T) {
	f, ctx := boundConversation(t)
	f.addChat(t, nextChat, "Release (QA)")
	f.addChat(t, thirdChat, "Release QA")
	before := f.state(t)
	words := "Transfer Design example in this chat, along with its history, to the chat named Release (QA), please."
	r := f.route(t, "wrong-title", words, thirdChat)
	_, err := f.Control(ctx, r)
	after := f.state(t)
	if connect.CodeOf(err) != connect.CodePermissionDenied || after.version != before.version ||
		after.record.Conversation != controlSession || after.DirectorSession != controlSession {
		t.Fatalf("wrong title moved control to %q at version %d: %v", after.DirectorSession, after.version, err)
	}

	// The same verified message authorizes only the literal title.
	r.Msg.OperationId = "right-title"
	r.Msg.Action = &v1.ControlRequest_DirectorSession{DirectorSession: nextChat}
	if _, err = f.Control(ctx, r); err != nil {
		t.Fatal(err)
	}
	after = f.state(t)
	if after.version != before.version+1 || after.record.Conversation != nextChat ||
		after.DirectorSession != nextChat ||
		after.Notices[0].Recipient != nextChat ||
		after.History[len(after.History)-1].Detail != nextChat {
		t.Fatal("wrong destination", after.Design)
	}
}

func TestConversationControlTransferCommit(t *testing.T) {
	f, ctx := boundConversation(t)
	f.addChat(t, nextChat, "First")
	r := f.route(t, "move", otherWords, nextChat)
	s := f.state(t)
	if err := f.conversationControl(ctx, s, controlSession, r.Msg, new(v1.ControlResponse)); err != nil {
		t.Fatal(err)
	}
	f.addChat(t, thirdChat, "Second")
	err := f.save(ctx, s)
	if !errors.Is(err, store.ErrDeliveryConflict) || f.state(t).DirectorSession != controlSession {
		t.Fatal("changed destination set", err)
	}
	r = f.route(t, "prompt", "Transfer Design example to First.", nextChat)
	s = f.state(t)
	if err = f.conversationControl(ctx, s, controlSession, r.Msg, new(v1.ControlResponse)); err != nil {
		t.Fatal(err)
	}
	if err = f.db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePrompt{
			ID:            nextChat,
			PromptID:      "late",
			Text:          "Resume",
			OwnerVerified: true,
			Sender:        store.PromptSenderOwner,
		},
	}, f.now()); err != nil {
		t.Fatal(err)
	}
	err = f.save(ctx, s)
	if !errors.Is(err, store.ErrDeliveryConflict) || f.state(t).DirectorSession != controlSession {
		t.Fatal("changed destination owner turn", err)
	}
	// A title cannot intercept a transfer explicitly addressed by session ID.
	if err = f.db.RenameSession(ctx, nextChat, thirdChat); err != nil {
		t.Fatal(err)
	}
	r = f.route(t, "exact", "Transfer Design example to session "+thirdChat+".", thirdChat)
	if _, err := f.Control(ctx, r); err != nil || f.state(t).DirectorSession != thirdChat {
		t.Fatal(err)
	}
}

// A conversational "." agreement keeps the original checkout separately
// from the controller's retained repository. It has no execution profile yet.
func TestConversationControlTransferAgreement(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.write(projectFile, projectTOML)
	y.agree()
	m := y.publicationProposal()
	m.Repository, m.Decision, m.OwnerInstruction = ".", agreeDecision, "Agree without starting."
	y.ownerDecision(m)
	if _, err := y.recordDecision(m); err != nil {
		t.Fatal(err)
	}
	remoteThreadRows(t, y, store.EngineAdd{ID: nextChat, Kind: store.KindEngine, Host: y.host, Dir: y.repo})
	m.OperationId, m.OwnerInstruction = "transfer", "Transfer Design list in this chat, along with its history, to the other session."
	y.ownerDecision(m)
	s := y.state("list")
	r := &v1.ControlRequest{
		DesignId:         s.id,
		Generation:       s.Generation,
		ExpectedVersion:  s.version,
		OperationId:      m.OperationId,
		OwnerInstruction: m.OwnerInstruction,
		Action:           &v1.ControlRequest_DirectorSession{DirectorSession: "other"},
	}
	ctx := t.Context()
	if err := y.conversationControl(ctx, s, publicationActor, r, new(v1.ControlResponse)); err != nil {
		t.Fatal(err)
	}
	if err := y.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	after := y.state("list")
	if after.DirectorSession != nextChat || after.record.Conversation != nextChat || after.Environment != nil ||
		after.Execution != paused ||
		after.agreement().AuthorizeWork ||
		after.mandate() != nil {
		t.Fatal(after.Design)
	}
}
