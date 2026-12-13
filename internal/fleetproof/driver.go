package fleetproof

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"sync"
	"syscall"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Runner is controller-only. State is an already opened private controller
// directory, separate from publications. Next waits for a buffered change or
// an explicit end of collection (false); it must not wait for a grant. Redact
// is the publication projector, shared with the sealer.
type Runner struct {
	Operator   Operator
	Deployment Deployment
	Binder     fleet.Binder
	Admission  Admission
	Observer   Observer
	Disposable Disposable
	Sealer     Sealer
	State      *os.Root
	Program    Program
	QueueID    string
	Provenance v1.ProofProvenance
	Now        func() time.Time
	Next       func(context.Context, string) (bool, error)
	Redact     func(*v1.FleetExercise) (*v1.FleetExercise, error)
}

// ErrUnavailable means required controller capabilities were not installed.
var ErrUnavailable = errors.New("fleet exercise capabilities unavailable")

// ErrUnpublished leaves the key claimed for collection-only recovery.
var ErrUnpublished = errors.New("fleet exercise not published; reconcile by exercise ID")

type exerciseRun struct {
	*Runner
	jobs                map[string]*job
	order               []*job
	evidence            *v1.FleetExercise
	target              *Intervention
	seen                map[string]*v1.ProofObservation
	interventionSettled bool
	feedback            string
	recovery            bool
}

// Exercise starts a new run. A repeated request never starts or resumes work.
func (d *Runner) Exercise(ctx context.Context, req *v1.ExerciseFleetRequest) (*v1.ExerciseFleetResponse, error) {
	return d.drive(ctx, req, false)
}

// Recover reconciles a previously claimed exercise, even if execution is no
// longer active. It cannot submit, intervene or decide whether to retry.
func (d *Runner) Recover(ctx context.Context, req *v1.ExerciseFleetRequest) (*v1.ExerciseFleetResponse, error) {
	return d.drive(ctx, req, true)
}

func (d *Runner) drive(
	ctx context.Context,
	req *v1.ExerciseFleetRequest,
	recovery bool,
) (*v1.ExerciseFleetResponse, error) {
	if !ValidExercise(req) {
		return nil, ErrScenario
	}
	if d.Operator == nil {
		return nil, ErrUnavailable
	}
	scenario, err := d.Operator.Resolve(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("resolve exercise: %w", err)
	}
	if !d.ready() {
		return nil, ErrUnavailable
	}
	run, err := d.prepare(ctx, req, scenario)
	if err != nil {
		return nil, err
	}
	run.recovery = recovery
	if !recovery {
		if preflightErr := run.preflight(ctx); preflightErr != nil {
			return nil, preflightErr
		}
	}
	lock, err := run.claim()
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if !recovery {
		run.submit(ctx)
	}
	if collectErr := run.collect(ctx); collectErr != nil {
		return nil, collectErr
	}
	return run.publish(ctx)
}

func (run *exerciseRun) publish(ctx context.Context) (*v1.ExerciseFleetResponse, error) {
	id := run.evidence.ExerciseId
	run.evidence.Ended = timestamppb.New(run.Now())
	projected, err := run.Redact(run.evidence)
	if err != nil || projected.GetExerciseId() != id || projected.Provenance != run.Provenance {
		return nil, ErrUnpublished
	}
	receipt, err := run.Sealer.Seal(ctx, projected)
	if err != nil || receipt.Ref.GetVersion() != Version || receipt.Ref.GetReceiptId() != projected.ReceiptId ||
		!digestOK(receipt.Ref.GetSha256()) {
		return nil, ErrUnpublished
	}
	return &v1.ExerciseFleetResponse{ExerciseId: id, Receipt: receipt.Ref}, nil
}

func (d *Runner) ready() bool {
	return d.Deployment != nil && d.Binder != nil && d.Admission != nil && d.Observer != nil && d.Disposable != nil &&
		d.Sealer != nil && d.State != nil && d.Now != nil && d.Next != nil && d.Redact != nil && opaque(d.QueueID) &&
		(d.Provenance == v1.ProofProvenance_PROOF_PROVENANCE_LIVE || d.Provenance == v1.ProofProvenance_PROOF_PROVENANCE_SYNTHETIC)
}

func (run *exerciseRun) preflight(ctx context.Context) error {
	for _, work := range run.order {
		if err := run.Admission.Preflight(ctx, work.Occurrence, work.binding, proto.CloneOf(work.request)); err != nil {
			return fmt.Errorf("preflight: %w", err)
		}
	}
	for _, work := range run.order {
		if run.Binder.Revalidate(ctx, work.binding, work.request) != nil {
			return ErrScenario
		}
	}
	if !run.current(ctx) {
		return ErrScenario
	}
	return nil
}

func (run *exerciseRun) current(ctx context.Context) bool {
	current, err := run.Deployment.Current(ctx, run.evidence.Scenario)
	return err == nil && proto.Equal(current, run.evidence.Exercised) && ctx.Err() == nil
}

// Every first-wave occurrence is claimed before any writer enters admission.
// The barrier is enqueue acknowledgements, never completion of the work.
func (run *exerciseRun) submit(ctx context.Context) {
	var group sync.WaitGroup
	for _, work := range run.order {
		if work.WorkloadID != run.Program.Repeat {
			group.Go(func() { work.enqueue(ctx, run.Admission) })
		}
	}
	group.Wait()
}

func (work *job) enqueue(ctx context.Context, admission Admission) {
	binding := work.binding
	binding.Arrived = work.arrival
	request := proto.CloneOf(work.request)
	request.Arrived = timestamppb.New(work.arrival)
	work.uncertain = admission.Submit(ctx, work.Occurrence, binding, request) != nil
}

type claimRecord struct {
	Fingerprint  string            `json:"fingerprint"`
	Occurrences  map[string]string `json:"occurrences"`
	Started      time.Time         `json:"started"`
	StampArrival bool              `json:"stampArrival,omitempty"`
}

// Only the digest of private bindings is written, not paths, argv or pins.
func (run *exerciseRun) identity() (claimRecord, error) {
	record := claimRecord{Started: run.Now(), StampArrival: true, Occurrences: make(map[string]string)}
	bindings := make([]fleet.Binding, 0, len(run.order))
	for _, work := range run.order {
		record.Occurrences[work.WorkloadID] = work.RequestID
		bindings = append(bindings, work.binding)
	}
	data, err := json.Marshal([]any{run.evidence, run.Program, run.QueueID, bindings})
	if err != nil {
		return claimRecord{}, ErrScenario
	}
	record.Fingerprint = fingerprint(data)
	return record, nil
}

const intentMode = 0o600

func (run *exerciseRun) claim() (*os.File, error) {
	if !privateState(run.State) {
		return nil, ErrUnavailable
	}
	record, err := run.identity()
	if err != nil {
		return nil, err
	}
	name := run.evidence.ExerciseId + ".claim"
	flags := os.O_RDONLY
	if !run.recovery {
		flags = os.O_WRONLY | os.O_CREATE | os.O_EXCL
	}
	file, err := run.State.OpenFile(name, flags|syscall.O_NOFOLLOW, intentMode)
	if errors.Is(err, fs.ErrExist) {
		return nil, ErrConflict
	}
	if err != nil {
		return nil, ErrUnavailable
	}
	if syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return nil, errors.Join(ErrConflict, file.Close())
	}
	if run.recovery {
		err = run.restore(file, &record)
	} else {
		err = run.persist(file, record)
	}
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	// Installation bindings are preflight templates. Their timestamps cannot
	// describe the arrival of a later wave. Pin arrival at the durable claim
	// for this wave and restore that same instant after a lost reply.
	if record.StampArrival {
		for _, work := range run.order {
			if work.WorkloadID != run.Program.Repeat {
				work.arrival = record.Started
			}
		}
	}
	run.evidence.Started = timestamppb.New(record.Started)
	return file, nil
}

func (run *exerciseRun) restore(file *os.File, record *claimRecord) error {
	var saved claimRecord
	if json.NewDecoder(file).Decode(&saved) != nil || saved.Fingerprint != record.Fingerprint ||
		!maps.Equal(saved.Occurrences, record.Occurrences) || saved.Started.IsZero() {
		return ErrConflict
	}
	record.Started, record.StampArrival = saved.Started, saved.StampArrival
	if err := run.readIntent(".arrival", &run.jobs[run.Program.Repeat].arrival); err != nil {
		return err
	}
	for _, work := range run.order {
		work.uncertain = true
	}
	if err := run.readIntent(".loss", &run.target); err != nil {
		return err
	}
	return run.readIntent(".feedback", &run.feedback)
}

func (run *exerciseRun) readIntent(suffix string, value any) error {
	file, err := run.State.OpenFile(run.evidence.ExerciseId+suffix, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return ErrUnpublished
	}
	defer file.Close()
	if json.NewDecoder(file).Decode(value) != nil {
		return ErrUnpublished
	}
	return nil
}

func (run *exerciseRun) intent(suffix string, value any) error {
	file, err := run.State.OpenFile(run.evidence.ExerciseId+suffix, os.O_WRONLY|os.O_CREATE|os.O_EXCL, intentMode)
	if err != nil {
		return ErrUnpublished
	}
	defer file.Close()
	return run.persist(file, value)
}

func (run *exerciseRun) persist(file *os.File, value any) error {
	dir, err := run.State.Open(".")
	if err != nil {
		return ErrUnpublished
	}
	defer dir.Close()
	if json.NewEncoder(file).Encode(value) != nil || file.Sync() != nil || dir.Sync() != nil {
		return ErrUnpublished
	}
	return nil
}

// A measurement is a dependency of a different, predeclared occurrence.
// Only the ordinary requester can adjust the estimate. Never turn loss or
// an ambiguous result into permission to run again.
func (run *exerciseRun) measured(ctx context.Context) error {
	if run.recovery || run.feedback != "" {
		return nil
	}
	first := run.jobs[run.Program.Compatible]
	feedback := measuredFeedback(first.history)
	if feedback == "" || first.uncertain || !run.accepted(first.history, feedback) {
		return nil
	}
	work := run.jobs[run.Program.Repeat]
	if !run.rechecked(ctx, work) {
		run.gap("resubmission-blocked")
		return nil
	}
	work.arrival = run.Now()
	if err := run.intent(".arrival", work.arrival); err != nil {
		return err
	}
	if err := run.intent(".feedback", feedback); err != nil {
		return err
	}
	run.feedback = feedback
	work.enqueue(ctx, run.Admission)
	return nil
}

func measuredFeedback(history *v1.ProofHistory) string {
	var sample, result *fv.FleetRecord
	var feedback string
	for _, record := range history.GetRecords() {
		switch {
		case record.GetAttempt() != nil:
			sample, result, feedback = nil, nil, ""
		case record.GetReadings().GetActual() != nil:
			sample = record
		case record.GetResult() != nil:
			result = record
		case record.GetFeedback() != nil:
			fact := record.GetFeedback()
			if sample != nil && result != nil &&
				fact.ReadingsId == sample.RecordId && fact.ResultId == result.RecordId &&
				!result.GetResult().EffectUncertain &&
				result.GetResult().Outcome == fv.FleetOutcome_FLEET_OUTCOME_SUCCEEDED {
				feedback = record.RecordId
			}
		}
	}
	return feedback
}

func (run *exerciseRun) rechecked(ctx context.Context, work *job) bool {
	return run.current(ctx) && run.Binder.Revalidate(ctx, work.binding, work.request) == nil &&
		run.Admission.Preflight(ctx, work.Occurrence, work.binding, proto.CloneOf(work.request)) == nil
}

func privateState(root *os.Root) bool {
	const shared = 0o077
	info, err := root.Stat(".")
	if err != nil || info.Mode().Perm()&shared != 0 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid()
}
