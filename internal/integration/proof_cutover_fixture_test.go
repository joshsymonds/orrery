//go:build proofreplay

package integration_test

import (
	"context"

	"github.com/joshsymonds/orrery/internal/proof"
)

// CutoverCase fixes the workload and expected obligations before either execution.
type CutoverCase struct {
	ID, Repository, Base, Candidate string
	Delivery                        []proof.DeliveryMember
	Input                           ReplayInput
	Obligations, ExpectedWitnesses  []string
}

type ProcessMeasurement struct {
	ProcessID, ParentID, WorkID, Command                                  string
	RunID, Candidate, Role                                                string
	Generation, ExitCode, WallNanos, UserNanos, SystemNanos, PeakRSSBytes int64
}

type CutoverObservation struct {
	CaseID, Mode, ReleasedRef      string
	Candidate                      string
	Delivery                       []proof.DeliveryMember
	Progress                       []proof.StageProgress
	Records                        []*proof.Record
	Witnesses, Findings, Uncovered []string
	Processes                      []ProcessMeasurement
}

type CutoverReduction struct {
	Missing, Unexpected, Regressions                    []string
	Launches, CPUTimeNanos, WallTimeNanos, PeakRSSBytes int64
	OverheadNanos, FailureNanos                         int64
	Failures, Overhead, RunnerNanos, DuplicateStarts    int64
	RunLinks                                            map[string][]string
	MissingMetrics                                      []string
	CaseID, Mode, Candidate                             string
	Members                                             []string
}

// CutoverOracle is shared by the combined release and comparative captures.
type CutoverOracle interface {
	Reduce(CutoverCase, CutoverObservation) (CutoverReduction, error)
	Compare(CutoverCase, CutoverReduction, CutoverReduction) error
}

type ReleaseFixture interface {
	RunRelease(context.Context, CutoverCase) (CutoverObservation, error)
	RunBaseline(context.Context, CutoverCase) (CutoverObservation, error)
}

// ReplayInput is the sanitized mutation, separate from the oracle's answers.
type ReplayInput struct {
	ID, Source, Variant string
	Scope, Changes      []string
	Pair, Repair        bool
}
