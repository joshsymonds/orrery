package enginehost

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// errNoModelCall is what every fake model of these tests answers: the ordinary delivery must not call one.
var errNoModelCall = errors.New("synthetic: no model call is expected")

// ordinaryFacts is the ordinary delivery's facts as a test sets them. A nil conversations map, or err, reports
// as the store does when the read fails.
type ordinaryFacts struct {
	conversations map[string]store.OrdinaryConversation
	members       map[string]bool
	err           error
}

func (f *ordinaryFacts) OrdinaryConversation(_ context.Context, id string) (store.OrdinaryConversation, bool, error) {
	if f.err != nil {
		return store.OrdinaryConversation{}, false, f.err
	}
	return f.conversations[id], true, nil
}

func (f *ordinaryFacts) OrdinaryDeliveryMember(_ context.Context, epic string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	return f.members[epic], nil
}

func TestOrdinaryTitleComesFromTheDesignOrTheOwnersFirstPrompt(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := &titleFakeStore{}
	haiku := &titleFakeHaiku{err: errNoModelCall}
	facts := &ordinaryFacts{conversations: map[string]store.OrdinaryConversation{
		"director": {Design: "design-1", Title: "Private greeting"},
	}}
	titles := NewSessionTitles(SessionTitlesConfig{Store: st, Haiku: haiku, Ordinary: facts})

	titles.title(ctx, store.UntitledSession{ID: "director", FirstPrompt: "Build the greeting"})
	if got := st.titleOf("director"); got != "Private greeting" {
		t.Fatalf("design conversation title = %q, want the design's title", got)
	}
	titles.title(
		ctx,
		store.UntitledSession{ID: "loose", FirstPrompt: "  Fix\n the   greeting " + strings.Repeat("x", 200)},
	)
	loose := st.titleOf("loose")
	if !strings.HasPrefix(loose, "Fix the greeting x") || utf8.RuneCountInString(loose) != 120 ||
		!strings.HasSuffix(loose, "…") {
		t.Fatalf("title from the first prompt = %q, want its words collapsed and cut to 120 runes", loose)
	}
	if _, err := store.CleanTitle(loose); err != nil {
		t.Fatalf("title from the first prompt is not a stored title: %v", err)
	}

	facts.err = errors.New("synthetic read failure")
	titles.title(ctx, store.UntitledSession{ID: "unread", FirstPrompt: "Anything"})
	if got := st.titleOf("unread"); got != "" || !titles.wakes.owed() {
		t.Fatalf("a failed read titled %q, owed %v; want no title and a retry", got, titles.wakes.owed())
	}
	if n := haiku.calls(); n != 0 {
		t.Fatalf("title calls = %d, want none", n)
	}
}

type headlineDesign struct{}

func (headlineDesign) DirectsOneDesign(_ context.Context, id string) (bool, error) {
	return id == "director", nil
}

func (headlineDesign) MissedDirectorHeadlines(context.Context) ([]string, error) {
	return []string{"director", "shared"}, nil
}

func TestOrdinaryHeadlineIsTheLatestReplyAtEachTurnEnd(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	start := time.Unix(1_700_000_000, 0)
	now := start
	st := newHeadlineFakeStore()
	st.addSession("director", "Build the greeting")
	st.endTurn("director", start,
		store.RecentTurn{Role: "user", Text: "Build the greeting"},
		store.RecentTurn{Role: "assistant", Text: "Reading the repository."},
		store.RecentTurn{Role: "assistant", Text: "\n  Proposed the greeting contract.  \nIt has one requirement."},
	)
	haiku := &headlineFakeHaiku{err: errNoModelCall}
	headlines := NewSessionHeadlines(SessionHeadlinesConfig{
		Store: st, Haiku: haiku, Now: func() time.Time { return now },
		Ordinary: headlineDesign{},
	})

	headlines.wokenSession(ctx, "director")
	if got := st.headlineOf("director"); got != "Proposed the greeting contract." {
		t.Fatalf("headline = %q, want the first line of the latest reply", got)
	}
	if got := st.summaryOf("director"); got != "Proposed the greeting contract.  \nIt has one requirement." {
		t.Fatalf("summary = %q, want the latest reply", got)
	}

	now = start.Add(time.Second)
	st.endTurn("director", now, store.RecentTurn{Role: "assistant", Text: "Waiting for your observation."})
	headlines.wokenSession(ctx, "director")
	if got := st.summaryOf("director"); got != "Waiting for your observation." {
		t.Fatalf("summary before owner answer = %q", got)
	}

	// The registered owner can answer within the same Unix second.
	st.endTurn("director", now, store.RecentTurn{Role: "assistant", Text: "Contract fulfilled."})
	headlines.wokenSession(ctx, "director")
	if got := st.headlineOf("director"); got != "Contract fulfilled." {
		t.Fatalf("headline after the answer = %q, want the new reply at once", got)
	}
	// The process may stop after commit but before the wake.
	st.setTitleAndSummary("director", "Greeting", "Waiting for your observation.")
	headlines.fullPass(ctx)
	if got := st.summaryOf("director"); got != "Contract fulfilled." {
		t.Fatalf("summary after restart = %q", got)
	}
	if n := haiku.calls(); n != 0 {
		t.Fatalf("headline calls = %d, want none", n)
	}
}

func TestOrdinaryClosureFollowsTheDelivery(t *testing.T) {
	t.Parallel()
	fulfilled := store.OrdinaryConversation{
		Design: "design-1", Contract: "contract-1", State: "fulfilled", Fulfilled: true,
		Judgment: "Every requirement holds.", LastSender: store.PromptSenderEvent,
	}
	verifying := fulfilled
	verifying.State, verifying.Fulfilled, verifying.Judgment = store.PhaseVerifying, false, ""
	asked := fulfilled
	asked.LastSender = store.PromptSenderOwner
	for _, tc := range []struct {
		name       string
		facts      store.OrdinaryConversation
		judged     bool
		closed     bool
		whyContain string
	}{
		{"fulfilled", fulfilled, false, true, "Every requirement holds."},
		{"verifying", verifying, false, false, "contract-1 is verifying"},
		{"owner asked after fulfillment", asked, true, true, exampleClosureWhy},
		{"no agreement", store.OrdinaryConversation{LastSender: store.PromptSenderOwner}, true, true, exampleClosureWhy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newClosureFakeStore()
			st.addSession(closureFakeSession{state: string(protocol.StateDone), changed: exampleClosureChanged})
			judge := &closureFakeJudge{}
			judge.verdict.Closed, judge.verdict.Why = true, exampleClosureWhy
			closures := NewSessionClosures(SessionClosuresConfig{
				Store: st, Judge: judge,
				Ordinary: &ordinaryFacts{conversations: map[string]store.OrdinaryConversation{
					exampleClosureSession: tc.facts,
				}},
			})
			closures.closeOut(t.Context(), exampleClosureSession)
			if got := len(judge.callsOf()) == 1; got != tc.judged {
				t.Fatalf("judged = %v, want %v", got, tc.judged)
			}
			verdicts := st.verdictsOf()
			if len(verdicts) != 1 || verdicts[0].Session != exampleClosureSession ||
				verdicts[0].Changed != exampleClosureChanged || verdicts[0].Closed != tc.closed ||
				!strings.Contains(verdicts[0].Why, tc.whyContain) {
				t.Fatalf("verdicts = %+v, want one closed=%v containing %q", verdicts, tc.closed, tc.whyContain)
			}
		})
	}
}

func TestOrdinaryClosureReadFailureStoresNothing(t *testing.T) {
	t.Parallel()
	st := newClosureFakeStore()
	st.addSession(closureFakeSession{state: string(protocol.StateDone), changed: exampleClosureChanged})
	judge := &closureFakeJudge{err: errNoModelCall}
	closures := NewSessionClosures(SessionClosuresConfig{
		Store: st, Judge: judge, Ordinary: &ordinaryFacts{err: errors.New("synthetic read failure")},
	})
	closures.closeOut(t.Context(), exampleClosureSession)
	if len(judge.callsOf()) != 0 || len(st.verdictsOf()) != 0 {
		t.Fatalf("a failed read judged %d times and stored %+v, want nothing", len(judge.callsOf()), st.verdictsOf())
	}
}

// ordinaryEpicStore is the store of the epic summary and report tests: it records what is written, and reads flow.
type ordinaryEpicStore struct {
	flow      store.EpicFlow
	summaries map[string]string
	reports   map[string]store.EpicReport
}

func newOrdinaryEpicStore(flow store.EpicFlow) *ordinaryEpicStore {
	return &ordinaryEpicStore{
		flow: flow, summaries: make(map[string]string), reports: make(map[string]store.EpicReport),
	}
}

func (*ordinaryEpicStore) AdmitModel(context.Context, string, store.ModelWork) (func(), error) {
	return nil, errNoModelCall
}

func (*ordinaryEpicStore) UnsummarizedEpics(context.Context) ([]store.ChangeRow, error) {
	return nil, nil
}

func (*ordinaryEpicStore) Epic(context.Context, string) (store.ChangeRow, error) {
	return store.ChangeRow{}, store.ErrNoEpic
}

func (s *ordinaryEpicStore) SetEpicSummary(_ context.Context, id, summary string) error {
	s.summaries[id] = summary
	return nil
}

func (*ordinaryEpicStore) UnreportedEpics(context.Context) ([]store.ChangeRow, error) {
	return nil, nil
}

func (*ordinaryEpicStore) UnreportedEpic(context.Context, string) (store.ChangeRow, bool, error) {
	return store.ChangeRow{}, false, nil
}

func (s *ordinaryEpicStore) EpicFlow(context.Context, string) (store.EpicFlow, error) {
	return s.flow, nil
}

func (s *ordinaryEpicStore) SetEpicReport(_ context.Context, id string, report store.EpicReport) error {
	s.reports[id] = report
	return nil
}

func TestOrdinaryChangeSummaryIsItsIntent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := newOrdinaryEpicStore(store.EpicFlow{})
	haiku := &titleFakeHaiku{err: errNoModelCall}
	summaries := NewEpicSummaries(EpicSummariesConfig{
		Store: st, Haiku: haiku, Ordinary: &ordinaryFacts{members: map[string]bool{"repo/greeting": true}},
		AfterFunc: func(time.Duration, func()) func() bool { return func() bool { return true } },
	})
	summaries.summarize(
		ctx,
		store.ChangeRow{ID: "repo/greeting", Title: "Greeting", Intent: "  Greet the owner by name. "},
	)
	if got := st.summaries["repo/greeting"]; got != "Greet the owner by name." {
		t.Fatalf("summary = %q, want the Change's intent", got)
	}
	if n := haiku.calls(); n != 0 {
		t.Fatalf("summary calls = %d, want none", n)
	}
	summaries.summarize(ctx, store.ChangeRow{ID: "repo/other", Title: "Other", Intent: "Something else."})
	if n := haiku.calls(); n != 1 {
		t.Fatalf("summary calls for a Change outside the delivery = %d, want the model's one", n)
	}
}

func TestOrdinaryChangeReportStatesItsOutcome(t *testing.T) {
	t.Parallel()
	flow := store.EpicFlow{
		Epic: store.ChangeRow{
			ID: "repo/greeting", Phase: "released", ProofStages: new(proof.StagePin),
			Requirements: []store.ChangeRequirement{
				{ID: "R1", Text: "Greets by name"}, {ID: "R2", Text: "Greets in French"},
			},
			Tasks:        []store.ChangeTask{{Seq: 1, Status: "done", Requirements: []string{"R1"}}},
			ReleaseSteps: []store.EpicReleaseStep{{Step: "publish"}},
		},
		Releases: []store.ReleaseRun{{Part: store.ReleasePartStep, Position: 1, Attempt: 1, Passed: true}},
		Review:   store.Review{Frozen: "head"},
		Evidence: []store.EvidenceRun{{Item: "R2", Passed: true, Phase: evidence.PhaseGreen}},
	}
	st := newOrdinaryEpicStore(flow)
	haiku := &titleFakeHaiku{err: errNoModelCall}
	reports := NewEpicReports(EpicReportsConfig{
		Store: st, Haiku: haiku, Ordinary: &ordinaryFacts{members: map[string]bool{"repo/greeting": true}},
	})
	reports.report(t.Context(), "repo/greeting", epicEnding(flow.Epic))
	got := st.reports["repo/greeting"]
	if got.Phase != "released" || len(got.Shipped) != 1 || got.Shipped[0] != "R1" ||
		len(got.NotShipped) != 1 || got.NotShipped[0] != "R2" {
		t.Fatalf("report = %+v, want R1 shipped and R2 not", got)
	}
	if got.Why != "Ended released. Shipped R1. Not shipped R2." {
		t.Fatalf("why = %q, want the outcome stated", got.Why)
	}
	if n := haiku.calls(); n != 0 {
		t.Fatalf("report calls = %d, want none", n)
	}
}

func TestOrdinaryReportUsesPublishedClaims(t *testing.T) {
	t.Parallel()
	for _, published := range []bool{true, false} {
		flow := store.EpicFlow{
			Epic: store.ChangeRow{ID: "greeting", Phase: "released", ProofStages: new(proof.StagePin),
				Requirements: []store.ChangeRequirement{{ID: "R1"}},
				Tasks:        []store.ChangeTask{{Seq: 1, Status: "done", Requirements: []string{"R1"}}},
				ReleaseSteps: []store.EpicReleaseStep{{Step: "publish"}}},
			Review:   store.Review{Frozen: "head"},
			Releases: []store.ReleaseRun{{Part: store.ReleasePartStep, Position: 1, Attempt: 1, Passed: published}},
		}
		st := newOrdinaryEpicStore(flow)
		reports := NewEpicReports(
			EpicReportsConfig{
				Store:    st,
				Haiku:    &titleFakeHaiku{err: errNoModelCall},
				Ordinary: &ordinaryFacts{members: map[string]bool{"greeting": true}},
			},
		)
		reports.report(t.Context(), "greeting", epicEnding(flow.Epic))
		report := st.reports["greeting"]
		if (len(report.Shipped) == 1) != published || (len(report.NotShipped) == 1) == published {
			t.Errorf("publication %t: %+v", published, report)
		}
	}
}
