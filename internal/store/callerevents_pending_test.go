package store

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// pendingAt is the second the pending tests start at.
func pendingAt() time.Time {
	return time.Unix(1700004000, 0)
}

// openPendingStore opens a migrated store file and returns it with its path, so a Reader reads the same file.
func openPendingStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	seedMigrated(t, path)
	s, err := Open(context.Background(), path, noSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s, path
}

// addPendingEngines adds an idle engine session for each id.
func addPendingEngines(t *testing.T, s *Store, ids ...string) {
	t.Helper()
	ops := make([]EngineOp, 0, len(ids))
	for _, id := range ids {
		ops = append(ops, EngineAdd{ID: id, Dir: "/work/engine", State: "idle"})
	}
	if err := s.ApplyEngine(context.Background(), ops, pendingAt()); err != nil {
		t.Fatalf("ApplyEngine add %v: %v", ids, err)
	}
}

// startPendingStep starts step id under session, at pendingAt.
func startPendingStep(t *testing.T, s *Store, id, session string) {
	t.Helper()
	add := StepAdd{ID: id, Agent: "implementer", Prompt: "do it", Caller: Caller{Session: session}}
	if err := s.ApplyEngine(context.Background(), []EngineOp{add}, pendingAt()); err != nil {
		t.Fatalf("ApplyEngine add step %s: %v", id, err)
	}
}

// endPendingStep gives step id the result, then ends it at at.
func endPendingStep(t *testing.T, s *Store, id, result string, at time.Time) {
	t.Helper()
	ctx := context.Background()
	if err := s.ApplyEngine(ctx, []EngineOp{StepReturn{ID: id, Result: result}}, at); err != nil {
		t.Fatalf("ApplyEngine return step %s: %v", id, err)
	}
	end := StepEnd{ID: id, End: "done", Status: "passed", Reason: "looks good"}
	if err := s.ApplyEngine(ctx, []EngineOp{end}, at); err != nil {
		t.Fatalf("ApplyEngine end step %s: %v", id, err)
	}
}

// readPending returns the caller events still owed to session, read through a Reader of path.
func readPending(t *testing.T, path, session string) []PendingEvent {
	t.Helper()
	events, err := NewReader(path).PendingCallerEvents(context.Background(), session)
	if err != nil {
		t.Fatalf("PendingCallerEvents %s: %v", session, err)
	}
	return events
}

// pendingIDs returns the ids of events in order.
func pendingIDs(events []PendingEvent) []string {
	ids := make([]string, 0, len(events))
	for _, event := range events {
		ids = append(ids, event.ID)
	}
	return ids
}

func TestStepEventCardPendingListsOwedStepEnds(t *testing.T) {
	t.Parallel()
	s, path := openPendingStore(t)
	addPendingEngines(t, s, "engine-1", "engine-2")

	// engine-1 called step-a, which ends with two lines of result, and engine-2 called step-b.
	startPendingStep(t, s, "step-a", "engine-1")
	endPendingStep(t, s, "step-a", "First line\nSecond line", pendingAt().Add(time.Minute))
	startPendingStep(t, s, "step-b", "engine-2")
	endPendingStep(t, s, "step-b", "Other", pendingAt().Add(2*time.Minute))

	for session, want := range map[string]PendingEvent{
		"engine-1": {
			ID: "step:step-a", Kind: CallerKindStepEnd, Step: "step-a", Agent: "implementer", End: "done",
			Status: "passed",
			Brief:  "Return: First line...\nNot shown: return (22 bytes)\nReason: looks good\nMore: step_result id step-a",
			Facts:  StepFacts{Seconds: 60},
		},
		"engine-2": {
			ID: "step:step-b", Kind: CallerKindStepEnd, Step: "step-b", Agent: "implementer", End: "done",
			Status: "passed", Brief: "Return: Other\nNot shown: none\nReason: looks good\nMore: step_result id step-b",
			Facts: StepFacts{Seconds: 120},
		},
	} {
		if got := readPending(t, path, session); !reflect.DeepEqual(got, []PendingEvent{want}) {
			t.Errorf("PendingCallerEvents(%s) =\n %+v\nwant\n %+v", session, got, want)
		}
	}
}

// TestEndComesBackPendingDropsMarkedEvents: a step's end stays listed for its caller, oldest end first, until its event
// is marked under the caller's row id, and is listed no more after.
func TestEndComesBackPendingDropsMarkedEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, path := openPendingStore(t)
	addPendingEngines(t, s, "engine-1", "engine-2")
	startPendingStep(t, s, "step-a", "engine-1")
	endPendingStep(t, s, "step-a", "A", pendingAt().Add(2*time.Minute))
	startPendingStep(t, s, "step-b", "engine-1")
	endPendingStep(t, s, "step-b", "B", pendingAt().Add(time.Minute))

	// A mark of step-b under another session drops nothing of engine-1's.
	if err := s.MarkCallerEvent(ctx, "step:step-b", "engine-2", pendingAt()); err != nil {
		t.Fatalf("MarkCallerEvent step-b under engine-2: %v", err)
	}
	owed := []string{"step:step-b", "step:step-a"}
	for _, id := range owed {
		if got := pendingIDs(readPending(t, path, "engine-1")); !reflect.DeepEqual(got, owed) {
			t.Fatalf("PendingCallerEvents before the mark of %s = %v, want %v", id, got, owed)
		}
		if err := s.MarkCallerEvent(ctx, id, "engine-1", pendingAt()); err != nil {
			t.Fatalf("MarkCallerEvent %s: %v", id, err)
		}
		owed = owed[1:]
	}
	if got := readPending(t, path, "engine-1"); len(got) != 0 {
		t.Fatalf("PendingCallerEvents after every end is marked = %v, want none", pendingIDs(got))
	}
}

// TestStepEventBriefPendingCarriesBrief ends a step under engine-1 with two lines of result and a reason, and reads its
// pending step end: its Brief is the brief's lines, the last of them the More line that names step_result.
func TestStepEventBriefPendingCarriesBrief(t *testing.T) {
	t.Parallel()
	s, path := openPendingStore(t)
	addPendingEngines(t, s, "engine-1")
	startPendingStep(t, s, "step-brief", "engine-1")
	endPendingStep(t, s, "step-brief", "First line\nSecond line", pendingAt().Add(time.Minute))

	want := []string{
		"Return: First line...",
		"Not shown: return (22 bytes)",
		"Reason: looks good",
		"More: step_result id step-brief",
	}
	got := readPending(t, path, "engine-1")
	if len(got) != 1 {
		t.Fatalf("PendingCallerEvents(engine-1) = %v, want the one step end", pendingIDs(got))
	}
	if lines := strings.Split(got[0].Brief, "\n"); !reflect.DeepEqual(lines, want) {
		t.Fatalf("Brief lines = %q, want %q", lines, want)
	}
}

// TestStepEventBriefPendingIsBounded ends a step under engine-1 with a 20 KB one-line result and a 16 KB reason of many
// lines, and reads its pending step end. Its Brief is the lines StepEndParts gives the step, at most StepEndBlockCap
// bytes, and it holds none of the result's last 100 bytes.
func TestStepEventBriefPendingIsBounded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, path := openPendingStore(t)
	addPendingEngines(t, s, "engine-1")
	startPendingStep(t, s, "step-big", "engine-1")
	result := strings.Repeat("a", 20*1024-100) + strings.Repeat("z", 100)
	reason := strings.Repeat("a reason line\n", 16*1024/len("a reason line\n"))
	at := pendingAt().Add(time.Minute)
	if err := s.ApplyEngine(ctx, []EngineOp{StepReturn{ID: "step-big", Result: result}}, at); err != nil {
		t.Fatalf("ApplyEngine return step-big: %v", err)
	}
	end := StepEnd{ID: "step-big", End: "done", Status: "passed", Reason: reason}
	if err := s.ApplyEngine(ctx, []EngineOp{end}, at); err != nil {
		t.Fatalf("ApplyEngine end step-big: %v", err)
	}

	row, err := s.Step(ctx, "step-big")
	if err != nil {
		t.Fatalf("Step step-big: %v", err)
	}
	_, lines := StepEndParts(row)
	want := strings.Join(lines, "\n")

	got := readPending(t, path, "engine-1")
	if len(got) != 1 {
		t.Fatalf("PendingCallerEvents(engine-1) = %v, want the one step end", pendingIDs(got))
	}
	brief := got[0].Brief
	if brief != want {
		t.Fatalf("Brief = %q, want the StepEndParts lines %q", brief, want)
	}
	if len(brief) > StepEndBlockCap {
		t.Fatalf("Brief is %d bytes, over the %d-byte cap", len(brief), StepEndBlockCap)
	}
	if !strings.HasSuffix(brief, "\nMore: step_result id step-big") {
		t.Fatalf("Brief = %q, which does not end with its More line", brief)
	}
	if tail := result[len(result)-100:]; strings.Contains(brief, tail) {
		t.Fatalf("Brief holds the result's last 100 bytes %q", tail)
	}
}
