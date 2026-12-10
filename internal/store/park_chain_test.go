package store

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// parkChainStart is the second the park chain tests store their first park at. Each later park is stored a minute after
// the one before it, so a pass between two parks is stored between their seconds.
func parkChainStart() time.Time {
	return time.Unix(1700002000, 0)
}

// parkChainAt returns the second the park chain tests store park n at, counted from 1.
func parkChainAt(n int) time.Time {
	return parkChainStart().Add(time.Duration(n-1) * time.Minute)
}

// parkChainReason is the reason the park chain tests store park n with.
func parkChainReason(n int) string {
	return "workflow node check failed: run " + string(rune('0'+n))
}

// parkChainNode parks claimEpic as a node park, whose subject is empty, with the reason of park n at its second, so each
// such park joins the chain of the one before it.
func parkChainNode(t *testing.T, s *Store, n int) {
	t.Helper()
	if err := s.ParkEpic(
		context.Background(),
		claimEpic,
		ParkClassNode,
		parkChainReason(n),
		parkChainAt(n),
	); err != nil {
		t.Fatalf("ParkEpic %d: %v", n, err)
	}
}

// retryEpicAction is the planner action that ends the park of claimEpic, for reason.
func retryEpicAction(reason string) EpicActionInput {
	return EpicActionInput{Kind: ActionRetryEpic, Reason: reason}
}

// answerPark completes the next planner turn of claimEpic with actions and carries them out.
func answerPark(t *testing.T, s *Store, actions ...EpicActionInput) {
	t.Helper()
	completePlannerTurn(t, s, EpicPlan{Actions: actions})
	carryOutPending(t, s)
}

// parkChainRetried parks claimEpic n times, each park but the last answered by a taken retry_epic, so park n comes to
// its chain with n-1 actions taken on it and n-1 parks before it with no progress since.
func parkChainRetried(t *testing.T, s *Store, n int) {
	t.Helper()
	for park := 1; park < n; park++ {
		parkChainNode(t, s, park)
		answerPark(t, s, retryEpicAction("the check runs again after run "+string(rune('0'+park))))
	}
	parkChainNode(t, s, n)
}

// parkHistoryOf returns the park history of claimEpic, failing the test on error.
func parkHistoryOf(t *testing.T, s *Store) ParkHistory {
	t.Helper()
	history, err := s.ParkHistory(context.Background(), claimEpic)
	if err != nil {
		t.Fatalf("ParkHistory: %v", err)
	}
	return history
}

// requirePlannerPark fails unless claimEpic holds the node park of park n with no question open and its park trigger
// pending, the planner's to answer, and its park history is that park's.
func requirePlannerPark(t *testing.T, s *Store, n int) {
	t.Helper()
	if epic := closeRow(t, s, claimEpic); epic.Parked != parkChainReason(n) || epic.ParkClass != ParkClassNode {
		t.Errorf("park of epic = %q %q, want %q %q", epic.ParkClass, epic.Parked, ParkClassNode, parkChainReason(n))
	}
	if got := questionsOf(t, s); len(got) != 0 {
		t.Errorf("questions = %+v, want none: the planner answers the park", got)
	}
	if want := []string{parkChainReason(n)}; !reflect.DeepEqual(pendingCauses(t, s), want) {
		t.Errorf("pending triggers = %v, want %v", pendingCauses(t, s), want)
	}
	if history := parkHistoryOf(t, s); history.Park != parkChainReason(n) {
		t.Errorf("park history = %+v, want the history of park %d", history, n)
	}
}

// TestParkHistoryHoldsTheHeldParksChain checks that the history of a planner park holds the park, the chain's earlier
// parks, each action taken on the chain, what changed since the chain's previous park, here nothing, and the two parks
// before it that came with no progress since.
func TestParkHistoryHoldsTheHeldParksChain(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	base := closeRow(t, s, claimEpic).StoredBase
	parkChainRetried(t, s, 3)

	requirePlannerPark(t, s, 3)
	want := ParkHistory{
		Seq: 3, Park: parkChainReason(3), Earlier: []string{parkChainReason(1), parkChainReason(2)},
		Actions: []string{
			"retry epic: the check runs again after run 1 (taken)",
			"retry epic: the check runs again after run 2 (taken)",
		},
		Changes: []string{
			"stored base: unchanged at " + commitOrNone(base),
			"candidate: unchanged at none",
			"node runs passed since: none",
			"release steps passed since: none",
		},
		Streak: 2,
	}
	if got := parkHistoryOf(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("park history = %+v, want %+v", got, want)
	}
}

// TestParkHistoryFirstParkOfAChain checks that the first park of a chain has a history of the park alone: no earlier
// park, no action, no changes and no streak.
func TestParkHistoryFirstParkOfAChain(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	parkChainNode(t, s, 1)

	want := ParkHistory{Seq: 1, Park: parkChainReason(1), Actions: []string{}}
	if got := parkHistoryOf(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("park history = %+v, want %+v", got, want)
	}
}

// TestParkHistoryNoPlannerParkHasNone checks that an epic that holds no planner park has the zero history: one never
// parked, one whose planner park was retried, and one held by a question park.
func TestParkHistoryNoPlannerParkHasNone(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	if got := parkHistoryOf(t, s); !reflect.DeepEqual(got, ParkHistory{}) {
		t.Errorf("park history of an epic never parked = %+v, want none", got)
	}
	parkChainNode(t, s, 1)
	answerPark(t, s, retryEpicAction("the check runs again"))
	if got := parkHistoryOf(t, s); !reflect.DeepEqual(got, ParkHistory{}) {
		t.Errorf("park history after the retry = %+v, want none", got)
	}
	if err := s.ParkEpic(
		context.Background(),
		claimEpic,
		ParkClassHandedOver,
		"the owner's question waits",
		parkChainAt(2),
	); err != nil {
		t.Fatalf("ParkEpic handed_over: %v", err)
	}
	if got := parkHistoryOf(t, s); !reflect.DeepEqual(got, ParkHistory{}) {
		t.Errorf("park history of a question park = %+v, want none", got)
	}
}

// TestParkHistoryNoProgressParksStayThePlanners checks that parks with no progress between them never go to the owner:
// each of six parks in a row, each answered by a taken retry_epic, wakes the planner with no question and no tell, and
// the sixth's history counts the five parks before it with no progress since.
func TestParkHistoryNoProgressParksStayThePlanners(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	for n := 1; n <= 6; n++ {
		parkChainNode(t, s, n)
		if epic := closeRow(t, s, claimEpic); epic.Parked != parkChainReason(n) || epic.ParkClass != ParkClassNode {
			t.Errorf("park %d of epic = %q %q, want %q %q", n, epic.ParkClass, epic.Parked, ParkClassNode,
				parkChainReason(n))
		}
		if got := questionsOf(t, s); len(got) != 0 {
			t.Fatalf("questions after park %d = %+v, want none: the planner answers the park", n, got)
		}
		if got := pendingCauses(t, s); !slices.Contains(got, parkChainReason(n)) {
			t.Errorf("pending triggers after park %d = %v, want one that wakes the planner with it", n, got)
		}
		if got := moveTellsOf(context.Background(), t, s); len(got) != 0 {
			t.Fatalf("tells after park %d = %q, want none: a planner park tells no one", n, got)
		}
		if got := parkHistoryOf(t, s).Streak; got != n-1 {
			t.Errorf("streak of park %d = %d, want the %d parks before it", n, got, n-1)
		}
		if n < 6 {
			answerPark(t, s, retryEpicAction("the check runs again"))
		}
	}
}

// TestParkHistoryProgressEndsTheStreak checks that the epic's progress after its fourth park ends the no-progress
// streak: a node run that ended passed, a release step that passed, or a stored base that moved. The fifth park's
// history then counts no park before it, and names what changed since the chain's previous park.
func TestParkHistoryProgressEndsTheStreak(t *testing.T) {
	t.Parallel()
	passedAt := parkChainAt(4).Add(30 * time.Second)
	cases := []struct {
		name     string
		progress func(t *testing.T, s *Store)
		changed  func(base string) []string
	}{
		{
			name: "node run passed",
			progress: func(t *testing.T, s *Store) {
				t.Helper()
				startCheckRun(t, s)
				if err := s.EndNodes(context.Background(), claimEpic, []NodeEnd{
					{Path: parkedCheck, Outcome: "passed"},
				}, passedAt); err != nil {
					t.Fatalf("EndNodes: %v", err)
				}
			},
			changed: func(base string) []string {
				return []string{
					"stored base: unchanged at " + commitOrNone(base), "candidate: unchanged at none",
					"node runs passed since: " + parkedCheck, "release steps passed since: none",
				}
			},
		},
		{
			name: "release step passed",
			progress: func(t *testing.T, s *Store) {
				t.Helper()
				if err := s.RecordRelease(context.Background(), claimEpic, ReleaseRun{
					Part: ReleasePartStep, Position: 2, Attempt: 3, Step: "push main", Passed: true, At: passedAt,
				}); err != nil {
					t.Fatalf("RecordRelease: %v", err)
				}
			},
			changed: func(base string) []string {
				return []string{
					"stored base: unchanged at " + commitOrNone(base), "candidate: unchanged at none",
					"node runs passed since: none", "release steps passed since: step 2 at attempt 3",
				}
			},
		},
		{
			name: "stored base moved",
			progress: func(t *testing.T, s *Store) {
				t.Helper()
				if err := s.fixtureQueries().MoveEpicStoredBase(context.Background(), sqlcgen.MoveEpicStoredBaseParams{
					StoredBase: "moved-base", ID: claimEpic,
				}); err != nil {
					t.Fatalf("MoveEpicStoredBase: %v", err)
				}
			},
			changed: func(base string) []string {
				return []string{
					"stored base: " + commitOrNone(base) + " then, moved-base now", "candidate: unchanged at none",
					"node runs passed since: none", "release steps passed since: none",
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := openEpicStore(t)
			createEpic(t, s, fullEpic(claimEpic))
			base := closeRow(t, s, claimEpic).StoredBase
			parkChainRetried(t, s, 4)
			if got := parkHistoryOf(t, s).Streak; got != 3 {
				t.Fatalf("streak of park 4 = %d, want 3", got)
			}
			answerPark(t, s, retryEpicAction("the check runs again after run 4"))
			tc.progress(t, s)
			parkChainNode(t, s, 5)

			requirePlannerPark(t, s, 5)
			history := parkHistoryOf(t, s)
			if history.Streak != 0 {
				t.Errorf("streak after progress = %d, want 0: progress ends the streak", history.Streak)
			}
			if want := tc.changed(base); !reflect.DeepEqual(history.Changes, want) {
				t.Errorf("changes since the chain's previous park = %q, want %q", history.Changes, want)
			}
		})
	}
}

// parkChainCallsDownAndUp is the walk's check of 00118_park_chain_calls.sql: a park row stored as the owner's, with its
// heads, keeps its row when the Down drops its state and heads, and its Up adds them back as a park the planner answered
// with no heads, so a row's state and heads do not survive a Down.
func parkChainCallsDownAndUp() migrationCheck {
	return migrationCheck{
		seed: func(t *testing.T, s *Store) {
			t.Helper()
			if _, err := s.db.DB.Exec(`INSERT INTO epic_parks
				(epic, seq, class, subject, chain, reason, created, state, stored_base, candidate)
				VALUES ('repo/epic', 1, 'node', 'check', 1, 'the check failed', 1700000000, 'owner', 'base', 'cand')`,
			); err != nil {
				t.Fatalf("insert park row: %v", err)
			}
		},
		down: func(t *testing.T, s *Store) {
			t.Helper()
			if hasAny(columnsOf(t, s, "epic_parks"), "state", "stored_base", "candidate") {
				t.Errorf("epic_parks columns after Down = %v, want no state or heads", columnsOf(t, s, "epic_parks"))
			}
			var reason string
			if err := s.db.DB.QueryRow(`SELECT reason FROM epic_parks WHERE seq = 1`).Scan(&reason); err != nil ||
				reason != "the check failed" {
				t.Errorf("park row after Down = %q (err %v), want its reason kept", reason, err)
			}
		},
		up: func(t *testing.T, s *Store) {
			t.Helper()
			var state, base, candidate string
			if err := s.db.DB.QueryRow(`SELECT state, stored_base, candidate FROM epic_parks WHERE seq = 1`).Scan(
				&state, &base, &candidate); err != nil {
				t.Fatalf("read park row after Up: %v", err)
			}
			if state != "planner" || base != "" || candidate != "" {
				t.Errorf("park row after Down and Up = state %q, heads %q %q, want planner with no heads", state, base,
					candidate)
			}
		},
	}
}
