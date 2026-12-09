package enginehost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// The captures a gatherer's judge is told the state of in TestGathererSeesCaptureStates. Each answers one brief the
// gatherer holds, and all three run at one host and repository. The granted capture runs at gathererStatesCommit, and
// the two ungranted ones at gathererStatesQueueCommit, where the first waits for a gate member and the second queues
// behind it.
const (
	gathererStatesHost        = "controller"
	gathererStatesRepo        = "/repo"
	gathererStatesCommit      = "def5678"
	gathererStatesQueueCommit = "abc1234"
	gathererStatesGrant       = "grant-granted"
)

// gathererStatesStore is a GathererNotesStore and GathererBarStore of the test: its running captures, the runs they
// name, and no unserved brief, since a running capture answers every brief the gatherer holds.
type gathererStatesStore struct {
	captures []store.Capture
	runs     map[string]store.EvidenceRun
}

// RunningCaptures returns the running captures, in the order they were created.
func (s *gathererStatesStore) RunningCaptures(context.Context) ([]store.Capture, error) {
	return s.captures, nil
}

// EvidenceRun returns the run with id, and fails for an id the fake holds no run for.
func (s *gathererStatesStore) EvidenceRun(_ context.Context, id string) (store.EvidenceRun, error) {
	run, ok := s.runs[id]
	if !ok {
		return store.EvidenceRun{}, fmt.Errorf("no evidence run %s", id)
	}
	return run, nil
}

// EpicHost fails: every capture of the test names its host, so no epic's host is read.
func (s *gathererStatesStore) EpicHost(context.Context, string) (string, error) {
	return "", errors.New("gathererStatesStore: no epic host is read")
}

// UnservedBriefsOf returns no brief: each brief the gatherer holds is answered by a running capture.
func (s *gathererStatesStore) UnservedBriefsOf(context.Context, string) ([]store.EvidenceRun, error) {
	return nil, nil
}

// gathererStatesFixtureStore returns the store of the test. The gatherer is stepLoopID and holds three briefs, one for
// each capture. The granted capture started at 2023-11-14T22:15:00Z. The ungranted ones were created after it, the
// first before the second.
func gathererStatesFixtureStore() *gathererStatesStore {
	const host = gathererStatesHost
	captures := []store.Capture{
		{
			ID: "capture-granted", Repository: gathererStatesRepo, Host: host, Commit: gathererStatesCommit,
			Argv: []string{"go", "test", "./..."}, Briefs: []string{"brief-granted"}, Grant: gathererStatesGrant,
			Created: time.Unix(1700000050, 0), Started: time.Unix(1700000100, 0),
		},
		{
			ID: "capture-first", Repository: gathererStatesRepo, Host: host, Commit: gathererStatesQueueCommit,
			Argv: []string{"go", "test", "./..."}, Briefs: []string{"brief-first"},
			Created: time.Unix(1700000060, 0),
		},
		{
			ID: "capture-second", Repository: gathererStatesRepo, Host: host, Commit: gathererStatesQueueCommit,
			Argv: []string{"go", "test", "./..."}, Briefs: []string{"brief-second"},
			Created: time.Unix(1700000070, 0),
		},
	}
	runs := map[string]store.EvidenceRun{}
	commits := []string{gathererStatesCommit, gathererStatesQueueCommit, gathererStatesQueueCommit}
	for i, id := range []string{"brief-granted", "brief-first", "brief-second"} {
		runs[id] = store.EvidenceRun{
			ID: id, Item: fmt.Sprintf("R%d", i+1), Phase: evidence.PhaseRed, Revision: commits[i],
			Gatherer: stepLoopID,
		}
	}
	return &gathererStatesStore{captures: captures, runs: runs}
}

// TestGathererSeesCaptureStates: a gatherer holding three briefs, each answered by a running capture at one host,
// repository and commit, has its judge told the state of each capture. The granted capture is running since its start,
// the first ungranted one waits for a gate member, and the next is queued behind it. The bar of a gatherer whose brief
// has no capture names that a capture may be queued.
func TestGathererSeesCaptureStates(t *testing.T) {
	t.Parallel()
	t.Run("judge input names each capture's state", func(t *testing.T) {
		t.Parallel()
		st := gathererStatesFixtureStore()
		bar := GathererJudgeBar(st)
		notes := GathererJudgeNotes(st)
		haiku := &judgeLoopHaiku{replies: []judgeLoopReply{judgeLoopVerdict("met", "every brief has a capture")}}
		f := newJudgeLoopFixture(t, haiku, func(cfg *stepRunConfig) {
			cfg.judgeBar = func(ctx context.Context) ([]string, error) {
				return bar(ctx, stepLoopID, gathererTask)
			}
			cfg.judgeNotes = func(ctx context.Context) ([]string, error) {
				return notes(ctx, stepLoopID, gathererTask)
			}
		})
		_, done := f.start(t)

		f.run.Return(judgeLoopDone("first"))
		waitRunEnd(t, done)

		calls := haiku.callInputs()
		if len(calls) != 1 {
			t.Fatalf("Haiku judge called %d times, want once", len(calls))
		}
		want := strings.Join([]string{
			"  brief-granted: item R1, phase red, commit def5678; capture capture-granted is running since 2023-11-14T22:15:00Z",
			"  brief-first: item R2, phase red, commit abc1234; capture capture-first is waiting for a gate member",
			"  brief-second: item R3, phase red, commit abc1234; capture capture-second is queued behind capture " +
				"capture-first for the commit's worktree",
		}, "\n")
		if got := stepJudgeSection(t, calls[0], "captures"); got != want {
			t.Fatalf("captures part of the judge input = %q, want %q", got, want)
		}
		if row := f.row(t); row.End != stepLoopEndDone {
			t.Fatalf("end = %q (%s), want done once the judge meets the return", row.End, row.Reason)
		}
	})
	t.Run("judge bar names queued", func(t *testing.T) {
		t.Parallel()
		bar := GathererJudgeBar(&gathererDeliversBar{answers: [][]store.EvidenceRun{{gathererDeliversBrief()}}})
		lines, err := bar(t.Context(), stepLoopID, gathererTask)
		if err != nil {
			t.Fatalf("judge bar: %v", err)
		}
		if len(lines) == 0 || !strings.Contains(lines[0], "is queued, running or waiting to be settled") {
			t.Fatalf("judge bar = %q, want its first line to name a queued capture", lines)
		}
	})
}
