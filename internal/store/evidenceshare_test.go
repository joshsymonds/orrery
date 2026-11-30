package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

// Invented epics, gatherers and commits the shared-capture tests use: two epics of one repository, and two commits of
// it.
const (
	shareRepo        = "/repo-share"
	shareCommit      = "abc1234"
	shareOtherCommit = "def5678"
	shareEpicA       = "orrery-2b3c4d5/epic-share-a"
	shareEpicB       = "orrery-2b3c4d5/epic-share-b"
	shareGathererA   = "share-gatherer-a"
	shareGathererB   = "share-gatherer-b"
)

// shareTime returns the fixed second n after the base the shared-capture tests store their times from.
func shareTime(n int64) time.Time {
	return time.Unix(1700000000+n, 0)
}

// shareSeedBrief stores a waiting captured run of epic at commit, created at created.
func shareSeedBrief(t *testing.T, s *Store, id, epic, commit string, created time.Time) {
	t.Helper()
	run := newRun(id, created)
	run.Epic, run.Revision = epic, commit
	if err := s.AddEvidenceRun(context.Background(), run); err != nil {
		t.Fatalf("AddEvidenceRun %s: %v", id, err)
	}
}

// shareAddCapture stores capture as a running capture of shareRepo, which runs the command every shared-capture test
// names.
func shareAddCapture(t *testing.T, s *Store, capture Capture) {
	t.Helper()
	capture.Repository = shareRepo
	capture.Role = "evidence gatherer"
	capture.Runner = "local"
	capture.Argv = []string{"go", "test", "./internal/store/"}
	capture.Limit = 600
	if err := s.AddCapture(context.Background(), capture); err != nil {
		t.Fatalf("AddCapture %s: %v", capture.ID, err)
	}
}

// shareStartGatherer starts step as the gatherer of epic at at, which takes each waiting brief of epic.
func shareStartGatherer(t *testing.T, s *Store, epic, step string, at time.Time) {
	t.Helper()
	if _, err := s.StartEvidenceGatherer(context.Background(), epic, step, at); err != nil {
		t.Fatalf("StartEvidenceGatherer %s: %v", step, err)
	}
}

// shareView is what TestCapturesAtCommitListed reads of a capture: its id, state, grant, when the grant started, and
// the briefs it answers.
type shareView struct {
	ID      string
	State   string
	Grant   string
	Started time.Time
	Briefs  []string
}

// shareJudgedArtifacts returns the artifacts of a brief that the capture of TestJoinRunningCapture attaches: its item
// names out/store.json, which the capture keeps, and out/log.txt, which it does not keep.
func shareJudgedArtifacts() []EvidenceArtifact {
	return []EvidenceArtifact{
		{Path: "out/store.json", State: "kept", Hash: "sha256-json", Blob: "blob-json", Size: 512},
		{Path: "out/log.txt", State: artifactMissing},
	}
}

// TestCapturesAtCommitListed stores captures of two epics at one commit, one ended, one running with a grant and one
// running without, and one capture at another commit. A brief of the other epic is joined to the granted capture, and
// another is attached to the ended one. CapturesAt returns the three captures at the commit oldest first, each with its
// state, grant, start and briefs, and not the capture at the other commit.
func TestCapturesAtCommitListed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	shareSeedBrief(t, s, "a-brief-1", shareEpicA, shareCommit, shareTime(10))
	shareSeedBrief(t, s, "a-brief-2", shareEpicA, shareCommit, shareTime(20))
	shareSeedBrief(t, s, "a-brief-3", shareEpicA, shareOtherCommit, shareTime(30))
	shareSeedBrief(t, s, "b-brief-1", shareEpicB, shareCommit, shareTime(40))
	shareSeedBrief(t, s, "b-brief-2", shareEpicB, shareCommit, shareTime(50))
	shareSeedBrief(t, s, "b-brief-3", shareEpicB, shareCommit, shareTime(60))

	// The captures are stored out of order, so the listing must order them by when they were created.
	shareAddCapture(t, s, Capture{
		ID: "cap-ungranted", Epic: shareEpicB, Step: shareGathererB, Commit: shareCommit,
		Briefs: []string{"b-brief-2"}, Created: shareTime(300),
	})
	shareAddCapture(t, s, Capture{
		ID: "cap-granted", Epic: shareEpicA, Step: shareGathererA, Commit: shareCommit,
		Briefs: []string{"a-brief-2"}, Created: shareTime(200),
	})
	if err := s.SetCaptureGrant(ctx, "cap-granted", "grant-7", "evidence-cap-granted", shareTime(250)); err != nil {
		t.Fatalf("SetCaptureGrant: %v", err)
	}
	if _, err := s.AttachCapture(ctx, "cap-granted", []string{"b-brief-1"}, shareTime(260)); err != nil {
		t.Fatalf("AttachCapture joins b-brief-1 to the running capture: %v", err)
	}
	shareAddCapture(t, s, Capture{
		ID: "cap-ended", Epic: shareEpicA, Step: shareGathererA, Commit: shareCommit,
		Briefs: []string{"a-brief-1"}, Created: shareTime(100),
	})
	if err := s.RecordCaptureEnd(ctx, "cap-ended", EvidenceCapture{At: shareTime(120)}); err != nil {
		t.Fatalf("RecordCaptureEnd: %v", err)
	}
	if _, err := s.AttachCapture(ctx, "cap-ended", []string{"b-brief-3"}, shareTime(130)); err != nil {
		t.Fatalf("AttachCapture attaches b-brief-3 to the ended capture: %v", err)
	}
	shareAddCapture(t, s, Capture{
		ID: "cap-elsewhere", Epic: shareEpicA, Step: shareGathererA, Commit: shareOtherCommit,
		Briefs: []string{"a-brief-3"}, Created: shareTime(150),
	})

	captures, err := s.CapturesAt(ctx, shareRepo, shareCommit)
	if err != nil {
		t.Fatalf("CapturesAt: %v", err)
	}
	got := make([]shareView, 0, len(captures))
	for _, capture := range captures {
		got = append(got, shareView{
			ID:      capture.ID,
			State:   capture.State,
			Grant:   capture.Grant,
			Started: capture.Started,
			Briefs:  capture.Briefs,
		})
	}
	want := []shareView{
		{ID: "cap-ended", State: "ended", Briefs: []string{"a-brief-1", "b-brief-3"}},
		{
			ID: "cap-granted", State: "running", Grant: "grant-7", Started: shareTime(250),
			Briefs: []string{"a-brief-2", "b-brief-1"},
		},
		{ID: "cap-ungranted", State: "running", Briefs: []string{"b-brief-2"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CapturesAt(%s, %s) = %+v, want %+v", shareRepo, shareCommit, got, want)
	}
}

// shareSetup seeds the briefs of TestJoinRunningCapture: a brief of epic A that A's gatherer takes, and two briefs of
// epic B that B's gatherer takes, all at shareCommit. It stores a running capture of epic A that answers A's brief.
func shareSetup(t *testing.T, s *Store) {
	t.Helper()
	shareSeedBrief(t, s, "a-brief-1", shareEpicA, shareCommit, shareTime(10))
	shareSeedBrief(t, s, "b-brief-1", shareEpicB, shareCommit, shareTime(20))
	shareSeedBrief(t, s, "b-brief-2", shareEpicB, shareCommit, shareTime(30))
	shareStartGatherer(t, s, shareEpicA, shareGathererA, shareTime(40))
	shareStartGatherer(t, s, shareEpicB, shareGathererB, shareTime(45))
	shareAddCapture(t, s, Capture{
		ID: "cap-a", Epic: shareEpicA, Step: shareGathererA, Commit: shareCommit,
		Briefs: []string{"a-brief-1"}, Created: shareTime(50),
	})
}

// TestJoinRunningCapture joins two briefs of epic B to a running capture of epic A at their shared commit. The briefs
// are linked to the capture and still gathering. Each case then ends the capture and settles it.
func TestJoinRunningCapture(t *testing.T) {
	t.Parallel()

	t.Run("ended with output attaches every brief", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openEpicStore(t)
		shareSetup(t, s)

		// A join that names a judging run is refused as a whole, so b-brief-1 is not linked either.
		runAt(t, s, "c-judging", runJudging)
		_, err := s.AttachCapture(ctx, "cap-a", []string{"b-brief-1", "c-judging"}, shareTime(60))
		if !errors.Is(err, ErrEvidenceState) {
			t.Fatalf("join with a judging run err = %v, want ErrEvidenceState", err)
		}
		refused, err := s.Capture(ctx, "cap-a")
		if err != nil || !reflect.DeepEqual(refused.Briefs, []string{"a-brief-1"}) {
			t.Fatalf("capture cap-a after the refused join = briefs %v, %v, want only a-brief-1", refused.Briefs, err)
		}

		joined, err := s.AttachCapture(ctx, "cap-a", []string{"b-brief-1", "b-brief-2"}, shareTime(60))
		if err != nil {
			t.Fatalf("AttachCapture joins B's briefs: %v", err)
		}
		if ids := settleIDs(joined); !reflect.DeepEqual(ids, []string{"b-brief-1", "b-brief-2"}) {
			t.Fatalf("AttachCapture returned %v, want b-brief-1 and b-brief-2", ids)
		}
		for _, run := range joined {
			stored := settleWant(t, s, run.ID, RunGathering, shareGathererB, "")
			if !reflect.DeepEqual(run, stored) {
				t.Fatalf("AttachCapture returned %+v for %s, want it as stored, %+v", run, run.ID, stored)
			}
		}
		capture, err := s.Capture(ctx, "cap-a")
		if err != nil {
			t.Fatalf("Capture: %v", err)
		}
		if capture.State != "running" ||
			!reflect.DeepEqual(capture.Briefs, []string{"a-brief-1", "b-brief-1", "b-brief-2"}) {
			t.Fatalf("capture cap-a after the join = state %q briefs %v, want running with all three briefs",
				capture.State, capture.Briefs)
		}

		if err = s.RecordCaptureEnd(ctx, "cap-a", EvidenceCapture{
			Exit: 1, LogHash: "sha256-share", LogBytes: 64,
			Artifacts: []EvidenceArtifact{
				{Path: "out/store.json", State: "kept", Hash: "sha256-json", Blob: "blob-json", Size: 512},
			},
			At: shareTime(70),
		}); err != nil {
			t.Fatalf("RecordCaptureEnd: %v", err)
		}
		moved, err := s.SettleCaptureBriefs(ctx, "cap-a", shareTime(80))
		if err != nil {
			t.Fatalf("SettleCaptureBriefs: %v", err)
		}
		if ids := settleIDs(moved); !reflect.DeepEqual(ids, []string{"a-brief-1", "b-brief-1", "b-brief-2"}) {
			t.Fatalf("SettleCaptureBriefs moved %v, want all three briefs", ids)
		}
		for _, brief := range []struct{ id, gatherer string }{
			{"a-brief-1", shareGathererA}, {"b-brief-1", shareGathererB}, {"b-brief-2", shareGathererB},
		} {
			run := settleWant(t, s, brief.id, runJudging, brief.gatherer, "cap-a")
			want := shareJudgedArtifacts()
			if run.Exit != 1 || run.LogHash != "sha256-share" || !reflect.DeepEqual(run.Artifacts, want) {
				t.Fatalf("run %s = exit %d log %q artifacts %+v, want the capture's exit and log and %+v",
					brief.id, run.Exit, run.LogHash, run.Artifacts, want)
			}
		}
		again, err := s.SettleCaptureBriefs(ctx, "cap-a", shareTime(90))
		if err != nil || len(again) != 0 {
			t.Fatalf("second SettleCaptureBriefs = %v, %v, want nothing moved", settleIDs(again), err)
		}
	})

	t.Run("ended not captured returns joined briefs of an ended gatherer to waiting", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openEpicStore(t)
		shareSetup(t, s)
		if _, err := s.AttachCapture(ctx, "cap-a", []string{"b-brief-1", "b-brief-2"}, shareTime(60)); err != nil {
			t.Fatalf("AttachCapture joins B's briefs: %v", err)
		}

		released, err := s.EndEvidenceGatherer(
			ctx, shareEpicB, shareGathererB, GathererLeft{Ending: "returned"}, shareTime(65),
		)
		if err != nil {
			t.Fatalf("EndEvidenceGatherer %s: %v", shareGathererB, err)
		}
		if ids := settleIDs(released); len(ids) != 0 {
			t.Fatalf("EndEvidenceGatherer released %v, want nothing: the running capture answers B's briefs", ids)
		}
		settleWant(t, s, "b-brief-1", RunGathering, shareGathererB, "")
		settleWant(t, s, "b-brief-2", RunGathering, shareGathererB, "")

		if err = s.RecordCaptureEnd(ctx, "cap-a", EvidenceCapture{
			NotCaptured: "the runner has no display", At: shareTime(70),
		}); err != nil {
			t.Fatalf("RecordCaptureEnd: %v", err)
		}
		moved, err := s.SettleCaptureBriefs(ctx, "cap-a", shareTime(80))
		if err != nil {
			t.Fatalf("SettleCaptureBriefs: %v", err)
		}
		if ids := settleIDs(moved); !reflect.DeepEqual(ids, []string{"b-brief-1", "b-brief-2"}) {
			t.Fatalf("SettleCaptureBriefs moved %v, want B's two joined briefs", ids)
		}
		for _, id := range []string{"b-brief-1", "b-brief-2"} {
			settleWant(t, s, id, RunWaiting, "", "")
		}
		settleWant(t, s, "a-brief-1", RunGathering, shareGathererA, "")
	})
}
