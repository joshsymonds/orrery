package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// attentionEpics returns the epic ids of attention in order.
func attentionEpics(attention []EpicAttention) []string {
	epics := make([]string, 0, len(attention))
	for _, entry := range attention {
		epics = append(epics, entry.Epic)
	}
	return epics
}

// resetsAt is the reset time the free-turn test stores on a usage limit.
func resetsAt() time.Time {
	return time.Unix(1700003600, 0)
}

func TestAttentionOmitsAnEpicWithNoTurn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const withTurn = "orrery-1a2b3c4/epic-other"
	createEpic(t, s, fullEpic(claimEpic))
	createEpic(t, s, fullEpic(withTurn))
	if _, err := s.ClaimTurn(ctx, withTurn, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}

	got, err := s.Attention(ctx)
	if err != nil {
		t.Fatalf("Attention: %v", err)
	}
	if epics := attentionEpics(got); !reflect.DeepEqual(epics, []string{withTurn}) {
		t.Errorf("Attention epics = %v, want only %s, the epic with a turn", epics, withTurn)
	}
}

func TestAttentionReportsParkPauseOpenQuestionsAndTheLatestEndedTurn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	addPendingTrigger(t, s)
	if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err := s.CompleteTurn(ctx, id, 1, plannedTurn(), completedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	insertPendingTrigger(t, s, id, "t3", "later trigger")
	if _, err := s.ClaimTurn(ctx, id, claimedAt().Add(time.Minute)); err != nil {
		t.Fatalf("second ClaimTurn: %v", err)
	}
	secondTurn := shapedQuestion("is-second-turn-right", "Is the second turn right?")
	which := shapedQuestion("which-module", "Which module?")
	later := PlannerTurnResult{Questions: []EpicQuestionInput{secondTurn, which}, Outcome: "wait"}
	if err := s.CompleteTurn(ctx, id, 2, later, completedAt().Add(time.Minute)); err != nil {
		t.Fatalf("second CompleteTurn: %v", err)
	}
	insertPendingTrigger(t, s, id, "t4", "third trigger")
	if _, err := s.ClaimTurn(ctx, id, claimedAt().Add(2*time.Minute)); err != nil {
		t.Fatalf("third ClaimTurn: %v", err)
	}
	if err := s.fixtureQueries().SetEpicQuestionAnswered(ctx, sqlcgen.SetEpicQuestionAnsweredParams{
		Choice: ChoiceOther, Epic: id, Seq: 1,
	}); err != nil {
		t.Fatalf("answer question 1: %v", err)
	}
	if err := s.PauseEpic(ctx, id, Maker{By: MakerOwner}, time.Unix(1700000000, 0)); err != nil {
		t.Fatalf("PauseEpic: %v", err)
	}
	parkedAt := completedAt().Add(2 * time.Minute)
	if err := s.ParkEpic(ctx, id, ParkClassHandedOver, "credit ran out", parkedAt); err != nil {
		t.Fatalf("ParkEpic: %v", err)
	}

	got, err := s.Attention(ctx)
	if err != nil {
		t.Fatalf("Attention: %v", err)
	}
	parkTellQuestion := parkQuestionOf(4, "credit ran out")
	want := []EpicAttention{{
		Epic: id, Title: "Synthetic epic", Phase: "accepted", Parked: "credit ran out", Paused: true,
		Open: []EpicQuestion{
			openStored(secondTurn, 2, 2), openStored(which, 3, 2), parkQuestionOf(4, "credit ran out"),
		},
		Tells: []EpicTell{{
			Seq: 1, Text: "credit ran out", At: parkedAt, Audience: TellOwner, Question: &parkTellQuestion,
		}}, LatestTell: parkedAt,
		Latest: EpicTurn{
			Epic: id, Seq: 2, State: "succeeded", Seen: int64(len(seededDecisions())), Outcome: "wait",
			Started: claimedAt().Add(time.Minute), Ended: completedAt().Add(time.Minute),
		},
		LatestAsked: 2,
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Attention = %+v, want %+v", got, want)
	}
}

func TestMarkToldSetsToldAndRefusesAMissingTurn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	addPendingTrigger(t, s)
	if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err := s.CompleteTurn(ctx, id, 1, plannedTurn(), completedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}

	if err := s.MarkTold(ctx, id, 1); err != nil {
		t.Fatalf("MarkTold: %v", err)
	}
	got, err := s.Attention(ctx)
	if err != nil {
		t.Fatalf("Attention: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("Attention = %+v, want one entry for %s", got, id)
	}
	if !got[0].Latest.Told {
		t.Errorf("Latest.Told after MarkTold = false, want true")
	}

	if err := s.MarkTold(ctx, id, 9); !errors.Is(err, ErrNoTurn) {
		t.Errorf("MarkTold of a turn that does not exist err = %v, want ErrNoTurn", err)
	}
}

func TestFreeTurnStoresItsResetsAndLatestReadsThem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const other = "orrery-1a2b3c4/epic-other"
	createEpic(t, s, fullEpic(claimEpic))
	createEpic(t, s, fullEpic(other))
	if _, err := s.ClaimTurn(ctx, claimEpic, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn of %s: %v", claimEpic, err)
	}
	if err := s.FreeTurn(ctx, claimEpic, 1, TurnFree{Reason: "usage limit", Pause: true, Resets: resetsAt()},
		completedAt()); err != nil {
		t.Fatalf("FreeTurn with Resets: %v", err)
	}
	if _, err := s.ClaimTurn(ctx, other, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn of %s: %v", other, err)
	}
	if err := s.FreeTurn(ctx, other, 1, TurnFree{Reason: "stopped"}, completedAt()); err != nil {
		t.Fatalf("FreeTurn without Resets: %v", err)
	}

	got, err := s.Attention(ctx)
	if err != nil {
		t.Fatalf("Attention: %v", err)
	}
	if epics := attentionEpics(got); !reflect.DeepEqual(epics, []string{other, claimEpic}) {
		t.Fatalf("Attention epics = %v, want %v", epics, []string{other, claimEpic})
	}
	if !got[1].Latest.Resets.Equal(resetsAt()) {
		t.Errorf("Latest.Resets of %s = %v, want %v", claimEpic, got[1].Latest.Resets, resetsAt())
	}
	if !got[0].Latest.Resets.IsZero() {
		t.Errorf("Latest.Resets of %s without Resets = %v, want zero", other, got[0].Latest.Resets)
	}
}

// attentionRun is a release run of part at position and attempt that passed or did not, recorded for the failed step
// test.
func attentionRun(part string, position, attempt int64, passed bool) ReleaseRun {
	return ReleaseRun{
		Part: part, Position: position, Attempt: attempt, Step: "step", Evidence: "run",
		Passed: passed, Reason: "not passed", At: completedAt(),
	}
}

func TestAttentionFailedStepIsTheLowestFailedReleaseStep(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		runs []ReleaseRun
		want int64
	}{
		{name: "no release runs", want: 0},
		{
			name: "step 2 failed after step 1 passed",
			runs: []ReleaseRun{
				attentionRun(ReleasePartStep, 1, 1, true),
				attentionRun(ReleasePartStep, 2, 1, false),
			},
			want: 2,
		},
		{
			name: "step failed at attempt 1 and passed at attempt 2",
			runs: []ReleaseRun{
				attentionRun(ReleasePartStep, 2, 1, false),
				attentionRun(ReleasePartStep, 2, 2, true),
			},
			want: 0,
		},
		{
			name: "step passed at attempt 1 and failed at attempt 2",
			runs: []ReleaseRun{
				attentionRun(ReleasePartStep, 2, 1, true),
				attentionRun(ReleasePartStep, 2, 2, false),
			},
			want: 0,
		},
		{
			name: "lowest failed step is not the first failure read",
			runs: []ReleaseRun{
				attentionRun(ReleasePartStep, 2, 1, false),
				attentionRun(ReleasePartStep, 1, 2, false),
			},
			want: 1,
		},
		{
			name: "judge and candidate failures name no step",
			runs: []ReleaseRun{
				attentionRun(ReleasePartJudge, 1, 1, false),
				attentionRun(ReleasePartCandidate, 1, 1, false),
			},
			want: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openEpicStore(t)
			const id = claimEpic
			createEpic(t, s, fullEpic(id))
			if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
				t.Fatalf("ClaimTurn: %v", err)
			}
			for _, run := range tc.runs {
				if err := s.RecordRelease(ctx, id, run); err != nil {
					t.Fatalf("RecordRelease %s %d at attempt %d: %v", run.Part, run.Position, run.Attempt, err)
				}
			}

			got, err := s.Attention(ctx)
			if err != nil {
				t.Fatalf("Attention: %v", err)
			}
			if len(got) != 1 {
				t.Fatalf("Attention = %+v, want one entry for %s", got, id)
			}
			if got[0].FailedStep != tc.want {
				t.Errorf("FailedStep = %d, want %d", got[0].FailedStep, tc.want)
			}
		})
	}
}

func TestReleaseStopTellPendingForSteerer(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	startRelease(t, s, releaseSteps())
	releaseStepStop(t, s, "the candidate failed the package gate")
	attention := func() EpicAttention {
		t.Helper()
		rows, err := s.Attention(t.Context())
		if err != nil || len(rows) != 1 || rows[0].Epic != claimEpic {
			t.Fatalf("attention: %v %v", rows, err)
		}
		return rows[0]
	}
	pending, err := s.UndeliveredTells(t.Context())
	if err != nil || len(pending) == 0 {
		t.Fatalf("pending stop: %v %v", pending, err)
	}
	stop := pending[len(pending)-1]
	if got := attention().ReleaseStop; stop.Audience != TellSteerer || got == nil || !got.Pending || got.Tell != stop {
		t.Fatal("missing pending release stop")
	}
	if err := s.MarkTellDelivered(t.Context(), claimEpic, stop.Seq); err != nil {
		t.Fatal(err)
	}
	if got := attention().ReleaseStop; got == nil || got.Pending || got.Tell != stop {
		t.Fatal("retain the dispatched notice and its identity for discarded prompt recovery")
	}
}
