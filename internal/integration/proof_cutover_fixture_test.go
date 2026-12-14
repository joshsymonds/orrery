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
	Obligations, ExpectedWitnesses  []string
}

type ProcessMeasurement struct {
	ProcessID, ParentID, WorkID, Command                                  string
	Generation, ExitCode, WallNanos, UserNanos, SystemNanos, PeakRSSBytes int64
}

type CutoverObservation struct {
	CaseID, Mode, ReleasedRef      string
	Progress                       []proof.StageProgress
	Records                        []*proof.Record
	Witnesses, Findings, Uncovered []string
	Processes                      []ProcessMeasurement
}

type CutoverReduction struct {
	Missing, Unexpected, Regressions                    []string
	Launches, CPUTimeNanos, WallTimeNanos, PeakRSSBytes int64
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
