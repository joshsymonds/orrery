package planner

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// callerEpicParkedText is the reason the park tests park the runner epic with.
const callerEpicParkedText = "the reason"

// fakeCallerDeliver is the Deliver of the tests. It accepts each request and records it in delivered, unless err is set:
// then it refuses the request with err and records nothing.
type fakeCallerDeliver struct {
	err       error
	delivered []enginehost.DeliverRequest
}

func (f *fakeCallerDeliver) deliver(_ context.Context, req enginehost.DeliverRequest) error {
	if f.err != nil {
		return f.err
	}
	f.delivered = append(f.delivered, req)
	return nil
}

// wakeCall is one WakePane call a CallerSender made.
type wakeCall struct {
	server, pane, text string
}

// fakeCallerWake is the WakePane of the tests. It records each call, and takes the keys only while idle.
type fakeCallerWake struct {
	idle  bool
	calls []wakeCall
}

func (f *fakeCallerWake) wake(_ context.Context, server, pane, text string) (bool, error) {
	f.calls = append(f.calls, wakeCall{server: server, pane: pane, text: text})
	return f.idle, nil
}

// noWake returns a WakePane that fails the test when it is called, for the tests with no pane caller.
func noWake(t *testing.T) func(context.Context, string, string, string) (bool, error) {
	t.Helper()
	return func(_ context.Context, server, pane, _ string) (bool, error) {
		t.Errorf("WakePane to %q %q, want no pane caller", server, pane)
		return false, nil
	}
}

// callerSenderOver returns a CallerSender over s that delivers through deliver and wakes panes through wake.
func callerSenderOver(
	s *store.Store,
	deliver func(context.Context, enginehost.DeliverRequest) error,
	wake func(context.Context, string, string, string) (bool, error),
) *enginehost.CallerSender {
	return enginehost.NewCallerSender(enginehost.CallerSenderConfig{
		Deliver: deliver,
		WakePane: func(ctx context.Context, _, server, pane, text string) (bool, error) {
			return wake(ctx, server, pane, text)
		},
		Store: s, Now: claimedAt,
	})
}

// callerEpicEventsOver returns an EpicCallerEvents over s that sends through sender.
func callerEpicEventsOver(s *store.Store, sender *enginehost.CallerSender) *EpicCallerEvents {
	return NewEpicCallerEvents(EpicCallerEventsConfig{Store: s, Sender: sender})
}

// passEpics runs pass once over ctx, and fails the test on its error.
func passEpics(ctx context.Context, t *testing.T, pass *EpicCallerEvents) {
	t.Helper()
	if err := pass.Pass(ctx); err != nil {
		t.Fatalf("epic caller-event pass: %v", err)
	}
}

// plannedCallerEpic stores the runner epic steered by steerer, with one ended planner turn that carries plan. The
// epic's other fields are the ones createRunnerEpic gives it.
func plannedCallerEpic(t *testing.T, s *store.Store, steerer string, plan store.PlannerTurnResult) {
	t.Helper()
	plannedTitledCallerEpic(t, s, "Plan the runner", steerer, plan)
}

// addCallerEngine stores a headless session of kind with row id id.
func addCallerEngine(t *testing.T, s *store.Store, id, kind string) {
	t.Helper()
	add := store.EngineAdd{ID: id, Dir: t.TempDir(), State: "done", Kind: kind}
	if err := s.ApplyEngine(t.Context(), []store.EngineOp{add}, claimedAt()); err != nil {
		t.Fatalf("ApplyEngine add session %s: %v", id, err)
	}
}

// recordRunnerCall records call of the runner epic by caller.
func recordRunnerCall(t *testing.T, s *store.Store, caller store.EpicCaller, call string) {
	t.Helper()
	recorded, err := s.RecordEpicCall(t.Context(), runnerEpicID, caller, call, claimedAt())
	if err != nil || !recorded {
		t.Fatalf("RecordEpicCall %s = %v, %v, want recorded", call, recorded, err)
	}
}

// callerEpicQuestionPlan is a planner turn that asks the one question the question event carries.
func callerEpicQuestionPlan() store.PlannerTurnResult {
	return store.PlannerTurnResult{
		Questions: []store.EpicQuestionInput{shapedQuestion("which-store", "which store?")},
		Outcome:   "wait",
	}
}

// callerEpicQuestionEvent is the id of the event of the question callerEpicQuestionPlan asks.
const callerEpicQuestionEvent = "epic:" + runnerEpicID + ":Q1"

// callerEpicQuestionBlock is the block of the question callerEpicQuestionPlan asks, as the creator receives it.
const callerEpicQuestionBlock = `<orrery-event kind="question" id="epic:orrery-1a2b3c4/planner-runner:Q1">
Epic orrery-1a2b3c4/planner-runner (Plan the runner) asks a question.
Q1 which-store: which store?
  first: Synthetic first choice.
  second: Synthetic second choice.
  other: answer in your own words
  recommended: first (medium): Synthetic reason.
change_get with part question and question Q1 reads it whole; change_answer answers it, and change_escalate takes it to the owner.
</orrery-event>`

// callerEpicEventCase is one epic event the caller event tests reach: the plan of the runner epic's planner turn, the
// change that reaches the event, and the event's id and block as its caller receives them.
type callerEpicEventCase struct {
	name  string
	plan  store.PlannerTurnResult
	reach func(ctx context.Context, s *store.Store) error
	event string
	block string
}

// callerEpicEventCases returns a case for each kind of epic event: the park, the question, the release and the end.
func callerEpicEventCases() []callerEpicEventCase {
	return []callerEpicEventCase{
		{
			name: "park",
			plan: store.PlannerTurnResult{Outcome: "wait"},
			reach: func(ctx context.Context, s *store.Store) error {
				return s.ParkEpic(ctx, runnerEpicID, store.ParkClassHandedOver, callerEpicParkedText, claimedAt())
			},
			event: "epic:" + runnerEpicID + ":Q1",
			block: `<orrery-event kind="park" id="epic:orrery-1a2b3c4/planner-runner:Q1">
Epic orrery-1a2b3c4/planner-runner (Plan the runner) is parked.
Q1 park:
  retry: end the park and start a turn on the waiting triggers, as orrery change retry does
  recommended: retry (low): no model judges a park; retry runs the epic again on its waiting triggers
parked: the reason
change_get with part question and question Q1 reads it whole; change_answer answers it, and change_escalate takes it to the owner.
</orrery-event>`,
		},
		{
			name:  "question",
			plan:  callerEpicQuestionPlan(),
			reach: func(context.Context, *store.Store) error { return nil },
			event: callerEpicQuestionEvent,
			block: callerEpicQuestionBlock,
		},
		{
			name: "release",
			plan: store.PlannerTurnResult{Outcome: "wait"},
			reach: func(ctx context.Context, s *store.Store) error {
				return s.EndEpic(ctx, runnerEpicID, "released", "released it", nil, claimedAt())
			},
			event: "epic:" + runnerEpicID + ":released",
			block: `<orrery-event kind="release" id="epic:orrery-1a2b3c4/planner-runner:released">
Epic orrery-1a2b3c4/planner-runner (Plan the runner) is released.
change_get with part report reads its report.
</orrery-event>`,
		},
		{
			name: "end",
			plan: store.PlannerTurnResult{Outcome: "wait"},
			reach: func(ctx context.Context, s *store.Store) error {
				return s.EndEpic(ctx, runnerEpicID, "done", "done it", nil, claimedAt())
			},
			event: "epic:" + runnerEpicID + ":done",
			block: `<orrery-event kind="end" id="epic:orrery-1a2b3c4/planner-runner:done">
Epic orrery-1a2b3c4/planner-runner (Plan the runner) is done.
change_get with part report reads its report.
</orrery-event>`,
		},
	}
}

func TestCallerEventEpicKindsReachTheCreatorOnce(t *testing.T) {
	t.Parallel()
	for _, c := range callerEpicEventCases() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := openRunnerStore(t)
			plannedCallerEpic(t, s, "creator", c.plan)
			addCallerEngine(t, s, "creator", store.KindEngine)
			addCallerEngine(t, s, "reader", store.KindEngine)
			recordRunnerCall(t, s, store.EpicCaller{Session: "creator"}, "change_create")
			recordRunnerCall(t, s, store.EpicCaller{Session: "reader"}, "change_get")
			if err := c.reach(ctx, s); err != nil {
				t.Fatalf("reach %s: %v", c.name, err)
			}
			deliver := &fakeCallerDeliver{}
			passEpics(ctx, t, callerEpicEventsOver(s, callerSenderOver(s, deliver.deliver, noWake(t))))

			want := []enginehost.DeliverRequest{{ID: "creator", Text: c.block, PromptID: c.event}}
			if !reflect.DeepEqual(deliver.delivered, want) {
				t.Fatalf("delivered = %+v, want %+v: the creator only, once", deliver.delivered, want)
			}
		})
	}
}

func TestCallerEventEpicDeliveredOnceAcrossPasses(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openRunnerStore(t)
	plannedCallerEpic(t, s, "creator", callerEpicQuestionPlan())
	addCallerEngine(t, s, "creator", store.KindEngine)
	recordRunnerCall(t, s, store.EpicCaller{Session: "creator"}, "change_create")
	deliver := &fakeCallerDeliver{}
	sender := callerSenderOver(s, deliver.deliver, noWake(t))
	passEpics(ctx, t, callerEpicEventsOver(s, sender))

	passEpics(ctx, t, callerEpicEventsOver(s, sender))
	passEpics(ctx, t, callerEpicEventsOver(s, callerSenderOver(s, deliver.deliver, noWake(t))))

	want := []enginehost.DeliverRequest{
		{ID: "creator", Text: callerEpicQuestionBlock, PromptID: callerEpicQuestionEvent},
	}
	if !reflect.DeepEqual(deliver.delivered, want) {
		t.Fatalf("delivered after later passes = %+v, want %+v", deliver.delivered, want)
	}
}

func TestCallerEventEpicBusyCreatorHeldThenDelivered(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openRunnerStore(t)
	plannedCallerEpic(t, s, "creator", callerEpicQuestionPlan())
	addCallerEngine(t, s, "creator", store.KindEngine)
	recordRunnerCall(t, s, store.EpicCaller{Session: "creator"}, "change_create")
	deliver := &fakeCallerDeliver{err: enginehost.ErrSessionBusy}
	pass := callerEpicEventsOver(s, callerSenderOver(s, deliver.deliver, noWake(t)))

	passEpics(ctx, t, pass)
	if len(deliver.delivered) != 0 {
		t.Fatalf("delivered while the creator is busy = %+v, want none", deliver.delivered)
	}
	if marked, err := s.CallerEventMarked(ctx, callerEpicQuestionEvent, "creator"); err != nil || marked {
		t.Fatalf("CallerEventMarked while busy = %v, %v, want not marked", marked, err)
	}

	deliver.err = nil
	passEpics(ctx, t, pass)
	want := []enginehost.DeliverRequest{
		{ID: "creator", Text: callerEpicQuestionBlock, PromptID: callerEpicQuestionEvent},
	}
	if !reflect.DeepEqual(deliver.delivered, want) {
		t.Fatalf("delivered once the creator is idle = %+v, want %+v", deliver.delivered, want)
	}
}

func TestCallerEventEpicStoppedCreatorNotDelivered(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openRunnerStore(t)
	plannedCallerEpic(t, s, "creator", callerEpicQuestionPlan())
	addCallerEngine(t, s, "creator", store.KindEngine)
	recordRunnerCall(t, s, store.EpicCaller{Session: "creator"}, "change_create")
	deliver := &fakeCallerDeliver{err: enginehost.ErrCallerStopped}

	passEpics(ctx, t, callerEpicEventsOver(s, callerSenderOver(s, deliver.deliver, noWake(t))))

	if len(deliver.delivered) != 0 {
		t.Fatalf("delivered to a stopped creator = %+v, want none", deliver.delivered)
	}
	if marked, err := s.CallerEventMarked(ctx, callerEpicQuestionEvent, "creator"); err != nil || marked {
		t.Fatalf("CallerEventMarked for a stopped creator = %v, %v, want not marked", marked, err)
	}
}

func TestCallerEventEpicStepCreatorReceivesNothing(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openRunnerStore(t)
	plannedCallerEpic(t, s, "step-creator", callerEpicQuestionPlan())
	addCallerEngine(t, s, "step-creator", store.KindStep)
	recordRunnerCall(t, s, store.EpicCaller{Session: "step-creator"}, "change_create")
	deliver := &fakeCallerDeliver{}

	passEpics(ctx, t, callerEpicEventsOver(s, callerSenderOver(s, deliver.deliver, noWake(t))))

	if len(deliver.delivered) != 0 {
		t.Fatalf("delivered to a step creator = %+v, want none", deliver.delivered)
	}
}

func TestCallerEventEpicPaneCreatorHeldUntilKeysSentThenMarked(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openRunnerStore(t)
	const server, pane = "-S /tmp/tmux-1000/orrery", "%7"
	if err := s.SyncPane(ctx, server, store.Pane{ID: "orrery-1", Pane: pane}, claimedAt()); err != nil {
		t.Fatalf("SyncPane: %v", err)
	}
	plannedCallerEpic(t, s, "orrery-1", callerEpicQuestionPlan())
	recordRunnerCall(t, s, store.EpicCaller{Server: server, Pane: pane}, "change_create")
	wake := &fakeCallerWake{}
	pass := callerEpicEventsOver(s, callerSenderOver(s, noDeliver(t), wake.wake))
	want := wakeCall{server: server, pane: pane, text: callerEpicQuestionBlock}

	passEpics(ctx, t, pass)
	if len(wake.calls) != 1 || wake.calls[0] != want {
		t.Fatalf("wakes while the pane is not idle = %+v, want one %+v", wake.calls, want)
	}
	if marked, err := s.CallerEventMarked(ctx, callerEpicQuestionEvent, "orrery-1"); err != nil || marked {
		t.Fatalf("CallerEventMarked while the pane is not idle = %v, %v, want not marked", marked, err)
	}

	wake.idle = true
	passEpics(ctx, t, pass)
	if len(wake.calls) != 2 || wake.calls[1] != want {
		t.Fatalf("wakes once the pane is idle = %+v, want a second %+v", wake.calls, want)
	}
	if marked, err := s.CallerEventMarked(ctx, callerEpicQuestionEvent, "orrery-1"); err != nil || !marked {
		t.Fatalf("CallerEventMarked after the keys were sent = %v, %v, want marked", marked, err)
	}

	passEpics(ctx, t, pass)
	if len(wake.calls) != 2 {
		t.Fatalf("wakes after the mark = %d, want still 2", len(wake.calls))
	}
}

// noDeliver returns a Deliver that fails the test when it is called, for the tests with no headless caller.
func noDeliver(t *testing.T) func(context.Context, enginehost.DeliverRequest) error {
	t.Helper()
	return func(_ context.Context, req enginehost.DeliverRequest) error {
		t.Errorf("Deliver to %s, want no headless caller", req.ID)
		return nil
	}
}

func TestCallerEventEpicNoCreatorSendsNothing(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openRunnerStore(t)
	plannedCallerEpic(t, s, "", callerEpicQuestionPlan())
	addCallerEngine(t, s, "reader", store.KindEngine)
	recordRunnerCall(t, s, store.EpicCaller{Session: "reader"}, "change_get")

	passEpics(ctx, t, callerEpicEventsOver(s, callerSenderOver(s, noDeliver(t), noWake(t))))
}

func TestCallerEventEpicCleanSendsNothing(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openRunnerStore(t)
	plannedCallerEpic(t, s, "creator", store.PlannerTurnResult{Outcome: "wait"})
	addCallerEngine(t, s, "creator", store.KindEngine)
	recordRunnerCall(t, s, store.EpicCaller{Session: "creator"}, "change_create")
	if err := s.EndEpic(ctx, runnerEpicID, store.PhaseClean, "", nil, claimedAt()); err != nil {
		t.Fatalf("EndEpic clean: %v", err)
	}

	passEpics(ctx, t, callerEpicEventsOver(s, callerSenderOver(s, noDeliver(t), noWake(t))))
}

// hostileEpicTitle is an invented epic title that holds each character a caller event block escapes, and the closing
// tag itself.
const hostileEpicTitle = `Plan & <the> "runner" </orrery-event>`

// hostileQuestionText is an invented question text that holds each character a caller event block escapes, and the
// closing tag itself.
const hostileQuestionText = `which store & <cache> "shared" </orrery-event>?`

// plannedTitledCallerEpic stores the runner epic under title, steered by steerer, with one ended planner turn that
// carries plan. The epic's other fields are the ones createRunnerEpic gives it.
func plannedTitledCallerEpic(t *testing.T, s *store.Store, title, steerer string, plan store.PlannerTurnResult) {
	t.Helper()
	if err := s.CreateEpic(t.Context(), store.ChangeRow{
		ID: runnerEpicID, Repository: runnerRepo, Title: title, Approved: "approved text",
		Intent: "plan the next tasks", Care: "serious", Approach: "one planner turn", ReleaseThen: "release it",
		Checks: "just check", Phase: "accepted", Created: claimedAt().Add(-time.Minute),
		Changed: claimedAt().Add(-time.Minute), Steerer: steerer,
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Text: "a trigger is claimed", Evidence: "runner test", Kind: "test"},
			{ID: "R2", Text: "a pending trigger gets a turn", Evidence: "runner test", Kind: "test"},
		},
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", runnerEpicID, err)
	}
	turn := claimAttentionTurn(t, s)
	if err := s.CompleteTurn(t.Context(), runnerEpicID, turn, plan, claimedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
}

// TestStepEventBriefEscapeEpicTitle requires the block of each epic event, a question, a park, a release and an end,
// of an epic whose title holds & < > " and the closing tag, to be sent with the title escaped and one closing tag.
func TestStepEventBriefEscapeEpicTitle(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		plan  store.PlannerTurnResult
		reach func(ctx context.Context, s *store.Store) error
		event string
		block string
	}{
		{
			name:  "question",
			plan:  callerEpicQuestionPlan(),
			reach: func(context.Context, *store.Store) error { return nil },
			event: callerEpicQuestionEvent,
			block: `<orrery-event kind="question" id="epic:orrery-1a2b3c4/planner-runner:Q1">
Epic orrery-1a2b3c4/planner-runner (Plan &amp; &lt;the&gt; &quot;runner&quot; &lt;/orrery-event&gt;) asks a question.
Q1 which-store: which store?
  first: Synthetic first choice.
  second: Synthetic second choice.
  other: answer in your own words
  recommended: first (medium): Synthetic reason.
change_get with part question and question Q1 reads it whole; change_answer answers it, and change_escalate takes it to the owner.
</orrery-event>`,
		},
		{
			name: "park",
			plan: store.PlannerTurnResult{Outcome: "wait"},
			reach: func(ctx context.Context, s *store.Store) error {
				return s.ParkEpic(ctx, runnerEpicID, store.ParkClassHandedOver, callerEpicParkedText, claimedAt())
			},
			event: "epic:" + runnerEpicID + ":Q1",
			block: `<orrery-event kind="park" id="epic:orrery-1a2b3c4/planner-runner:Q1">
Epic orrery-1a2b3c4/planner-runner (Plan &amp; &lt;the&gt; &quot;runner&quot; &lt;/orrery-event&gt;) is parked.
Q1 park:
  retry: end the park and start a turn on the waiting triggers, as orrery change retry does
  recommended: retry (low): no model judges a park; retry runs the epic again on its waiting triggers
parked: the reason
change_get with part question and question Q1 reads it whole; change_answer answers it, and change_escalate takes it to the owner.
</orrery-event>`,
		},
		{
			name: "release",
			plan: store.PlannerTurnResult{Outcome: "wait"},
			reach: func(ctx context.Context, s *store.Store) error {
				return s.EndEpic(ctx, runnerEpicID, "released", "released it", nil, claimedAt())
			},
			event: "epic:" + runnerEpicID + ":released",
			block: `<orrery-event kind="release" id="epic:orrery-1a2b3c4/planner-runner:released">
Epic orrery-1a2b3c4/planner-runner (Plan &amp; &lt;the&gt; &quot;runner&quot; &lt;/orrery-event&gt;) is released.
change_get with part report reads its report.
</orrery-event>`,
		},
		{
			name: "end",
			plan: store.PlannerTurnResult{Outcome: "wait"},
			reach: func(ctx context.Context, s *store.Store) error {
				return s.EndEpic(ctx, runnerEpicID, "done", "done it", nil, claimedAt())
			},
			event: "epic:" + runnerEpicID + ":done",
			block: `<orrery-event kind="end" id="epic:orrery-1a2b3c4/planner-runner:done">
Epic orrery-1a2b3c4/planner-runner (Plan &amp; &lt;the&gt; &quot;runner&quot; &lt;/orrery-event&gt;) is done.
change_get with part report reads its report.
</orrery-event>`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := openRunnerStore(t)
			plannedTitledCallerEpic(t, s, hostileEpicTitle, "creator", c.plan)
			addCallerEngine(t, s, "creator", store.KindEngine)
			recordRunnerCall(t, s, store.EpicCaller{Session: "creator"}, "change_create")
			if err := c.reach(ctx, s); err != nil {
				t.Fatalf("reach %s: %v", c.name, err)
			}
			deliver := &fakeCallerDeliver{}
			passEpics(ctx, t, callerEpicEventsOver(s, callerSenderOver(s, deliver.deliver, noWake(t))))

			want := []enginehost.DeliverRequest{{ID: "creator", Text: c.block, PromptID: c.event}}
			if !reflect.DeepEqual(deliver.delivered, want) {
				t.Fatalf("delivered = %+v, want %+v", deliver.delivered, want)
			}
		})
	}
}

// TestStepEventBriefEscapeQuestionText requires the block of a question whose text holds & < > " and the closing tag
// to be sent with the text escaped and one closing tag.
func TestStepEventBriefEscapeQuestionText(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openRunnerStore(t)
	plannedCallerEpic(t, s, "creator", store.PlannerTurnResult{
		Questions: []store.EpicQuestionInput{shapedQuestion("which-store", hostileQuestionText)},
		Outcome:   "wait",
	})
	addCallerEngine(t, s, "creator", store.KindEngine)
	recordRunnerCall(t, s, store.EpicCaller{Session: "creator"}, "change_create")
	deliver := &fakeCallerDeliver{}

	passEpics(ctx, t, callerEpicEventsOver(s, callerSenderOver(s, deliver.deliver, noWake(t))))

	block := `<orrery-event kind="question" id="epic:orrery-1a2b3c4/planner-runner:Q1">
Epic orrery-1a2b3c4/planner-runner (Plan the runner) asks a question.
Q1 which-store: which store &amp; &lt;cache&gt; &quot;shared&quot; &lt;/orrery-event&gt;?
  first: Synthetic first choice.
  second: Synthetic second choice.
  other: answer in your own words
  recommended: first (medium): Synthetic reason.
change_get with part question and question Q1 reads it whole; change_answer answers it, and change_escalate takes it to the owner.
</orrery-event>`
	want := []enginehost.DeliverRequest{{ID: "creator", Text: block, PromptID: callerEpicQuestionEvent}}
	if !reflect.DeepEqual(deliver.delivered, want) {
		t.Fatalf("delivered = %+v, want %+v", deliver.delivered, want)
	}
}
