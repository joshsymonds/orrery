package store

import (
	"context"
	"slices"
	"testing"
)

// TestStoppedAttemptRoundTripsItsColumns checks that a process run a ruling stopped keeps its stop choice and reason,
// whether no output was kept, its key lines and its stdout and stderr, and reads them back as they were written. A run
// that ended on its own reads back with none of them.
func TestStoppedAttemptRoundTripsItsColumns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)

	stopped := exceptionalRun("orrery", "vermissian", 1, 2_000_000, 0, false)
	stopped.StopChoice = "rerun"
	stopped.StopReason = "past its failure point"
	stopped.KeyLines = []string{"dump after quit", "panic: boom"}
	stopped.Stdout = "dump after quit\n"
	stopped.Stderr = "a fault\n"
	stoppedID := recordExceptional(t, s, stopped)

	unrecorded := exceptionalRun("orrery", "vermissian", 2, 2_000_000, -1, true)
	unrecorded.StopChoice = "stop"
	unrecorded.StopReason = "its holder went quiet"
	unrecorded.NoOutput = true
	unrecordedID := recordExceptional(t, s, unrecorded)

	ended := exceptionalRun("orrery", "vermissian", 3, 2_000_000, 0, false)
	endedID := recordExceptional(t, s, ended)

	got, _, err := s.ProcessRun(ctx, stoppedID)
	if err != nil {
		t.Fatalf("ProcessRun %d: %v", stoppedID, err)
	}
	if got.StopChoice != "rerun" || got.StopReason != "past its failure point" || got.NoOutput ||
		!slices.Equal(got.KeyLines, stopped.KeyLines) || got.Stdout != stopped.Stdout || got.Stderr != stopped.Stderr {
		t.Errorf("stopped run reads back choice %q, reason %q, no output %t, key lines %q, stdout %q, "+
			"stderr %q; want the values written",
			got.StopChoice, got.StopReason, got.NoOutput, got.KeyLines, got.Stdout, got.Stderr)
	}

	got, _, err = s.ProcessRun(ctx, unrecordedID)
	if err != nil {
		t.Fatalf("ProcessRun %d: %v", unrecordedID, err)
	}
	if got.StopChoice != "stop" || got.StopReason != "its holder went quiet" || !got.NoOutput ||
		len(got.KeyLines) != 0 || got.Stdout != "" || got.Stderr != "" {
		t.Errorf("unrecorded stopped run reads back choice %q, reason %q, no output %t, key lines %q, "+
			"stdout %q, stderr %q; want stop, its reason, no output and nothing kept",
			got.StopChoice, got.StopReason, got.NoOutput, got.KeyLines, got.Stdout, got.Stderr)
	}

	got, _, err = s.ProcessRun(ctx, endedID)
	if err != nil {
		t.Fatalf("ProcessRun %d: %v", endedID, err)
	}
	if got.StopChoice != "" || got.StopReason != "" || got.NoOutput || len(got.KeyLines) != 0 {
		t.Errorf("run that ended on its own reads back choice %q, reason %q, no output %t, key lines %q; want none",
			got.StopChoice, got.StopReason, got.NoOutput, got.KeyLines)
	}
}
