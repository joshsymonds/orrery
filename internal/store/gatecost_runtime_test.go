package store

import (
	"context"
	"testing"
)

// recordRunTime stores one run of argv in project, of kind, that ran for runUsec microseconds of wall-clock time, was
// killed or not, and ended at offset seconds after the base, with no cost.
func recordRunTime(
	t *testing.T,
	s *Store,
	project, kind string,
	argv []string,
	runUsec int64,
	killed bool,
	offset int64,
) {
	t.Helper()
	if _, err := s.RecordProcessRun(context.Background(), ProcessRun{
		Kind: kind, Repository: project, Argv: argv, Cost: &GateCost{}, RunUsec: runUsec, Killed: &killed,
		Ended: ledgerTime(offset),
	}); err != nil {
		t.Fatalf("RecordProcessRun %s %s %v: %v", project, kind, argv, err)
	}
}
