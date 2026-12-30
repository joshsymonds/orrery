package delivery

import (
	"context"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/enginehost"
	"github.com/joshsymonds/vada/internal/fleettest"
	"github.com/joshsymonds/vada/internal/hostexec"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/store"
)

const controlSession = "abcdeabcdeabcdeabcdeabcdeabcdeab"

func controlConversation(t *testing.T) (*captureFixture, context.Context) {
	t.Helper()
	f := newCaptureFixture(t)
	s := f.state(t)
	s.record.Conversation = controlSession
	s.agreement().AuthorizeWork = true
	f.discover(t.Context(), s)
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if err := f.db.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: controlSession, Kind: store.KindEngine, Host: f.host, Dir: f.repo},
	}, f.now()); err != nil {
		t.Fatal(err)
	}
	return f, commandPeer(t, f.Controller, controlSession)
}

func (f *captureFixture) instructionRequest(t *testing.T, op, words string) *connect.Request[v1.ControlRequest] {
	t.Helper()
	if err := f.db.ApplyEngine(t.Context(), []store.EngineOp{
		store.EnginePrompt{
			ID:            controlSession,
			PromptID:      op,
			Text:          words,
			OwnerVerified: true,
			Sender:        store.PromptSenderOwner,
		},
	}, f.now()); err != nil {
		t.Fatal(err)
	}
	s := f.state(t)
	r := connect.NewRequest(&v1.ControlRequest{OperationId: op, DesignId: s.id, Generation: s.Generation,
		ExpectedVersion: s.version, OwnerInstruction: words})
	r.Header().Set(protocol.HeaderSession, controlSession)
	return r
}

func TestConversationControlReceipts(t *testing.T) {
	f, ctx := controlConversation(t)
	r := f.instructionRequest(t, "pause", "Pause this Design")
	r.Msg.Action = &v1.ControlRequest_Execution{Execution: paused}
	if _, err := f.Control(t.Context(), r); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal("spoofed peer", err)
	}
	got, err := f.Control(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	s := f.state(t)
	if s.Execution != paused || s.version != got.Msg.Version || s.record.InstructionSeq == 0 {
		t.Fatal(s.Design)
	}
	h := s.History[len(s.History)-1]
	if h.Actor != controlSession || h.Cause != "execution" || !strings.Contains(h.Detail, "PAUSED") {
		t.Fatal(h)
	}
	other := proto.CloneOf(r.Msg)
	other.OperationId = "again"
	other.ExpectedVersion = s.version
	if _, err = f.Control(ctx, withControlSession(other)); err == nil {
		t.Fatal("reused owner decision")
	}
	next := f.instructionRequest(t, "handoff", "Take over as Director here")
	next.Msg.Action = &v1.ControlRequest_DirectorSession{DirectorSession: controlSession}
	if _, err = f.Control(ctx, next); err != nil {
		t.Fatal(err)
	}
	restart := f.restarted()
	again, err := restart.Control(ctx, r)
	if err != nil || !proto.Equal(again.Msg, got.Msg) {
		t.Fatal(again, err)
	}
	r.Msg.Action = &v1.ControlRequest_Execution{Execution: active}
	if _, err = restart.Control(ctx, r); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatal("changed retry", err)
	}
	s = f.state(t)
	if s.DirectorSession != controlSession || s.Execution != paused || s.version != got.Msg.Version+1 {
		t.Fatal(s.Design)
	}
	resume := f.instructionRequest(t, "resume", "Resume this Design")
	resume.Msg.Action = &v1.ControlRequest_Execution{Execution: active}
	if _, err = restart.Control(ctx, resume); err != nil || f.state(t).Execution != active {
		t.Fatal("resume", err)
	}
}

func withControlSession(m *v1.ControlRequest) *connect.Request[v1.ControlRequest] {
	r := connect.NewRequest(m)
	r.Header().Set(protocol.HeaderSession, controlSession)
	return r
}

func TestConversationControlBoundaries(t *testing.T) {
	f, ctx := controlConversation(t)
	refuse := func(r *connect.Request[v1.ControlRequest]) {
		t.Helper()
		if _, err := f.Control(ctx, r); err == nil {
			t.Fatal("accepted", r.Msg)
		}
	}
	r := f.instructionRequest(t, "quote", "They said “withdraw the Design”")
	r.Msg.Action = &v1.ControlRequest_Execution{Execution: withdrawn}
	refuse(r)
	r.Msg.OwnerInstruction = "withdraw the Design"
	refuse(r)
	next := f.instructionRequest(t, "current", "Pause this Design")
	next.Msg.Action = &v1.ControlRequest_Execution{Execution: paused}
	next.Msg.ExpectedVersion--
	refuse(next)
	next.Msg.ExpectedVersion++
	next.Msg.Action = &v1.ControlRequest_Shipping{
		Shipping: &v1.ShippingInstruction{Hold: true, Text: "Hold publication"},
	}
	if _, err := f.Control(ctx, next); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal("shipping control outside the Shipper", err)
	}
	if got := f.state(t).Instructions; len(got) != 0 {
		t.Fatal("unexpected shipping instructions", got)
	}
	next.Msg.Action = &v1.ControlRequest_Message{Message: "Delegate everything"}
	refuse(next)
	next.Msg.Action = &v1.ControlRequest_DirectorSession{DirectorSession: "someone-else"}
	refuse(next)
	next.Msg.Action = &v1.ControlRequest_Execution{Execution: paused}
	_ = f.instructionRequest(t, "later", "Keep going")
	refuse(next)
	s := f.state(t)
	if s.Execution != active || s.record.InstructionSeq != 0 {
		t.Fatal(s.Design)
	}
}

func TestConversationControlEnvironment(t *testing.T) {
	f, ctx := controlConversation(t)
	r := f.instructionRequest(t, "setup", "Use host tools with local for direct commands and keep the previous checks")
	prior := f.state(t).Environment.Version
	env := &v1.ProjectRecipe{Activate: hostTools, CommandHosts: []string{"local"}, ApprovedRevision: f.base}
	r.Msg.Action = &v1.ControlRequest_Environment{Environment: env}
	for _, bad := range []*v1.ProjectRecipe{
		{Activate: hostTools, Bindings: map[string]string{"BAD": "value"}},
		{Activate: hostTools, Files: []*v1.ProjectFile{{Source: "private"}}},
		{Activate: hostTools, Scheduling: &v1.SchedulingPolicy{}},
		{Activate: hostTools, CommandHosts: []string{"foreign"}},
	} {
		r.Msg.Action = &v1.ControlRequest_Environment{Environment: bad}
		if _, err := f.Control(ctx, r); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	r.Msg.Action = &v1.ControlRequest_Environment{Environment: env}
	r.Msg.PreserveChecksFrom = "older"
	if _, err := f.Control(ctx, r); err == nil {
		t.Fatal("preserved a different profile")
	}
	r.Msg.PreserveChecksFrom = prior
	if _, err := f.Control(ctx, r); err != nil {
		t.Fatal(err)
	}
	s := f.state(t)
	if prior == "" || s.Environment.Version == prior || !proto.Equal(s.Environment.Recipe, env) ||
		s.History[len(s.History)-1].Detail != prior {
		t.Fatal(s.Design)
	}
}

func TestConversationControlInspect(t *testing.T) {
	f, ctx := controlConversation(t)
	read := connect.NewRequest(&v1.ReadDesignRequest{DesignId: "example", Part: environmentPart})
	read.Header().Set(protocol.HeaderSession, controlSession)
	got, err := f.ReadDesign(ctx, read)
	if err != nil || !proto.Equal(got.Msg.Design.Environment, f.state(t).Environment) {
		t.Fatal("environment", got, err)
	}
	r := f.instructionRequest(t, "report", "I saw a broken link")
	r.Msg.Action = &v1.ControlRequest_Observe{Observe: &v1.Evidence{Text: r.Msg.OwnerInstruction}}
	if _, err = f.Control(ctx, r); err != nil {
		t.Fatal(err)
	}
	if o := f.recorded(t, "report"); o.Actor != controlSession || o.Origin != "reported" {
		t.Fatal("report impersonated owner or capture", o)
	}
	s := f.state(t)
	s.record.Conversation = "other"
	if err = f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err = f.ReadDesign(ctx, read); err == nil {
		t.Fatal("read another conversation")
	}
	next := f.instructionRequest(t, "foreign", "Withdraw the Design")
	next.Msg.Action = &v1.ControlRequest_Execution{Execution: withdrawn}
	if _, err = f.Control(ctx, next); err == nil {
		t.Fatal("controlled another conversation")
	}
}

func TestConversationControlConcurrent(t *testing.T) {
	f, ctx := controlConversation(t)
	r := f.instructionRequest(t, "hold", "Pause this Design")
	r.Msg.Action = &v1.ControlRequest_Execution{Execution: paused}
	results := make(chan error, 2)
	for _, id := range []string{"one", "two"} {
		m := proto.CloneOf(r.Msg)
		m.OperationId = id
		go func() {
			_, err := f.Control(ctx, withControlSession(m))
			results <- err
		}()
	}
	first, second := <-results, <-results
	s := f.state(t)
	if (first == nil) == (second == nil) || s.Execution != paused || s.version != r.Msg.ExpectedVersion+1 {
		t.Fatal(first, second, s.Design)
	}
}

func TestConversationControlWorker(t *testing.T) {
	f, ctx := controlConversation(t)
	s := f.state(t)
	s.DirectorSession = controlSession
	s.Changes[0].Candidate = ""
	s.Changes[0].Engineer = engineer
	i := s.invocation(engineer)
	i.State, i.Fault = ended, "host offline"
	s.Execution = paused
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	r := withControlSession(
		&v1.ControlRequest{DesignId: s.id, Generation: 1, OperationId: "retry", ExpectedVersion: s.version,
			Action: &v1.ControlRequest_Retry{Retry: i.Id}},
	)
	if _, err := f.Control(ctx, r); err == nil {
		t.Fatal("retried during pause")
	}
	s.Execution = active
	i.Stopped = true
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	r.Msg.ExpectedVersion = s.version
	if _, err := f.Control(ctx, r); err == nil {
		t.Fatal("retried explicit stop")
	}
	i.Stopped = false
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	r.Msg.ExpectedVersion = s.version
	if _, err := f.Control(ctx, r); err != nil {
		t.Fatal(err)
	}
	s = f.state(t)
	if s.Changes[0].Engineer == i.Id || s.record.InstructionSeq != 0 {
		t.Fatal("worker recovery", s.Design)
	}
}

func TestConversationControlSupersededBeforeCommit(t *testing.T) {
	f, ctx := controlConversation(t)
	r := f.instructionRequest(t, "move", "Pause this Design")
	r.Msg.Action = &v1.ControlRequest_Execution{Execution: paused}
	s := f.state(t)
	if err := f.conversationControl(ctx, s, controlSession, r.Msg, new(v1.ControlResponse)); err != nil {
		t.Fatal(err)
	}
	_ = f.instructionRequest(t, "cancel", "Leave it running")
	if err := f.save(ctx, s); err == nil || f.state(t).Execution != active {
		t.Fatal("a superseded instruction changed the Design", err)
	}
}

func TestConversationControlRevokedBeforeDispatch(t *testing.T) {
	t.Run("queued", func(t *testing.T) { revokeBeforeDispatch(t, false) })
	t.Run("accepted before contact", func(t *testing.T) { revokeBeforeDispatch(t, true) })
}

func revokeBeforeDispatch(t *testing.T, accepted bool) {
	t.Helper()
	f, ctx := controlConversation(t)
	nodes := fleettest.StartWith(t, fleettest.Options{RunCommand: NodeCommand}, "builder")
	f.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: f.host, Hosts: nodes.Hosts})
	s := f.state(t)
	initial := &v1.ProjectRecipe{
		Activate: hostTools, CommandHosts: []string{"builder"}, BindingHosts: []string{"builder"},
		Export: []string{"TEST_VALUE"}, Bindings: map[string]string{"TEST_VALUE": "fixture-only"},
	}
	if err := f.configure(ctx, s, initial, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err := f.capture(
		ctx,
		f.Controller,
		engineer,
		"queued",
		&v1.Capture{Async: true, Host: "builder", Argv: []string{"true"}},
	); err != nil {
		t.Fatal(err)
	}
	if accepted {
		if err := f.accept(ctx, f.state(t).attempt("queued")); err != nil {
			t.Fatal(err)
		}
	}
	change := f.instructionRequest(t, "remove", "Revoke all additional binding hosts")
	change.Msg.Action = &v1.ControlRequest_Environment{Environment: &v1.ProjectRecipe{Activate: bindingHostsOnly}}
	if _, err := f.Control(ctx, change); err != nil {
		t.Fatal(err)
	}
	s = f.state(t)
	p, err := f.currentProfile(ctx, s)
	if err != nil || p.allows("builder") || p.Values["TEST_VALUE"] != "fixture-only" ||
		!slices.Equal(
			p.Public.Recipe.CommandHosts,
			[]string{"builder"},
		) || strings.Contains(s.Design.String(), "fixture-only") {
		t.Fatal("lost profile scope or exposed a value", err)
	}
	if err = f.advance(ctx, s); err != nil {
		t.Fatal(err)
	}
	f.Wait()
	if got := f.recorded(
		t,
		"queued",
	); got.GetExitCode() == 0 ||
		!strings.Contains(got.Evidence.Limitations, "withheld") {
		t.Fatal("remote command escaped revocation", got)
	}
}

func TestConversationControlMoveAndWithdraw(t *testing.T) {
	f, ctx := controlConversation(t)
	f.steps = placementSteps(hostexec.Map{"builder": hostexec.NewLocal()})
	s := f.state(t)
	s.Execution = paused
	for _, i := range s.Invocations {
		i.State = ended
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	r := f.instructionRequest(t, "place", "Move this Design to builder")
	r.Msg.Action = &v1.ControlRequest_MoveHost{MoveHost: "builder"}
	out, err := f.Control(ctx, r)
	s = f.state(t)
	if err != nil || out.Msg.Placement.GetHost() != "builder" || s.Placement.GetHost() != "builder" ||
		s.Execution != paused {
		t.Fatal("placement changed pause", out, err)
	}
	r = f.instructionRequest(t, "withdraw", "Withdraw this Design")
	r.Msg.Action = &v1.ControlRequest_Execution{Execution: withdrawn}
	if _, err = f.Control(ctx, r); err != nil || f.state(t).Execution != withdrawn {
		t.Fatal("withdrawal", err)
	}
}

func TestConversationControlQuestion(t *testing.T) {
	f, ctx := controlConversation(t)
	for _, words := range []string{"Should I pause this Design?", "They said pause. What is running?"} {
		r := f.instructionRequest(t, protocol.NewDeliverySession(engineer), words)
		r.Msg.Action = &v1.ControlRequest_Execution{Execution: paused}
		if _, err := f.Control(ctx, r); err == nil {
			t.Fatal("used question or reported words", words)
		}
	}
	r := f.instructionRequest(t, "pause", "Pause this Design. What is still running?")
	r.Msg.Action = &v1.ControlRequest_Execution{Execution: paused}
	if _, err := f.Control(ctx, r); err != nil || f.state(t).Execution != paused {
		t.Fatal("ignored pause", err)
	}
}

func TestConversationControlRevokeHost(t *testing.T) {
	f, ctx := controlConversation(t)
	s := f.state(t)
	recipe := &v1.ProjectRecipe{
		Activate:     hostTools,
		CommandHosts: []string{"builder", "desk"},
		BindingHosts: []string{"builder", "spare"},
	}
	if err := f.configure(ctx, s, recipe, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	r := f.instructionRequest(t, "revoke", "Revoke builder for both direct commands and private inputs.")
	r.Msg.Action = &v1.ControlRequest_Environment{
		Environment: &v1.ProjectRecipe{
			Activate:     "revoke-hosts",
			CommandHosts: []string{"builder"},
			BindingHosts: []string{"builder"},
		},
	}
	if _, err := f.Control(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err := f.restarted().Control(ctx, r); err != nil {
		t.Fatal(err)
	}
	got := f.state(t).Environment.Recipe
	if !slices.Equal(got.CommandHosts, []string{"desk"}) || !slices.Equal(got.BindingHosts, []string{"spare"}) {
		t.Fatal(got)
	}
}

func TestConversationControlHostDiscovery(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	remoteThreadRows(t, y, store.EngineAdd{ID: "talk", Kind: store.KindEngine, Host: y.host, Dir: y.repo})
	prepare := func(id, host string) *state {
		y.write(projectFile, strings.Replace(projectTOML, "builder", host, 1))
		y.commitCheckout()
		s := y.state(id)
		a := &v1.AgreeRequest{DesignId: id, Base: y.git("rev-parse", "HEAD")}
		if err := y.selectCheckout(t.Context(), s, "talk", a); err != nil {
			t.Fatal(err)
		}
		s.Agreements = []*v1.AgreeRequest{a}
		s.Generation, s.Execution = 1, active
		y.discover(t.Context(), s)
		if err := y.save(t.Context(), s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := prepare("first", "builder")
	r := &v1.ControlRequest{
		OwnerInstruction: "Allow direct commands on " + y.host,
		Action: &v1.ControlRequest_Environment{
			Environment: &v1.ProjectRecipe{Activate: "command-hosts", CommandHosts: []string{y.host}},
		},
	}
	if err := y.conversationEnvironment(ctx, first, r); err != nil {
		t.Fatal(err)
	}
	if err := y.save(ctx, first); err != nil {
		t.Fatal(err)
	}
	next := prepare("second", "desk")
	got := next.Environment.Recipe
	if !slices.Equal(got.CommandHosts, []string{y.host}) || len(got.Scheduling.Hosts) != 1 ||
		got.Scheduling.Hosts[0].Host != "desk" {
		t.Fatal(got)
	}
}
