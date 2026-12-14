package fleetproof_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest"
	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest/mixedtest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

func fourthManifest(t *testing.T, mix *mixedtest.Mixed) {
	t.Helper()
	const manifest = `version=1
[profiles.command]
argv=["existing-tool", "command"]
tree="."
base="commit"
edits=[]
locality="portable"
routes=[{class="lab",name="build"}]
toolchain={entry="tool-a",lock="tool.lock",cache="attempt"}
inputs={portable=[],site_bound=[]}
outputs={paths=[],max_bytes=0,return="deny",dump="deny"}
capabilities={platform="linux",tools=["tool-a"]}
exclusive={host=false,device=false,resources=[]}
`
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := hostexec.NewLocal().Git(t.Context(), hostexec.GitCall{Dir: repo, Args: args, Env: []string{
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=test", "GIT_COMMITTER_NAME=test",
			"GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_EMAIL=test@example.invalid",
			"GIT_AUTHOR_DATE=2001-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2001-01-01T00:00:00Z"}})
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "tool.lock"), []byte("invented"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "tool.lock")
	git("commit", "-qm", "existing source")
	if err := os.Mkdir(filepath.Join(repo, ".orrery"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, fleet.DeclarationPath), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", fleet.DeclarationPath)
	git("commit", "-qm", "one declaration")
	binding := mix.Scenario.Bindings[mix.Program.Command]
	binding.Selection.Repository = repo
	binding.Selection.CommonDir = filepath.Join(repo, ".git")
	binding.Selection.CodeCommit = git("rev-parse", "HEAD")
	binding.Keys[0].Repository = repo
	mix.Scenario.Bindings[mix.Program.Command] = binding
	request, err := (fleet.LocalBinder{}).Bind(t.Context(), binding)
	if err != nil {
		t.Fatal(err)
	}
	mix.Requests[request.RequestId] = request
	for _, profile := range mix.Scenario.Tuple.Profiles {
		if profile.WorkloadId == mix.Program.Command {
			profile.Pins = request.Pins
		}
	}
}

type exerciseQueue struct {
	mu         sync.Mutex
	prepared   map[string]bool
	submitted  map[string]*fv.FleetRequest
	all        []string
	barrier    chan struct{}
	reconciled []string
	records    map[string][]*fv.FleetRecord
	facts      []*v1.ProofObservation
	measured   bool
	t          *testing.T
}

func newQueue(t *testing.T, mix *mixedtest.Mixed) *exerciseQueue {
	t.Helper()
	queue := &exerciseQueue{t: t, prepared: make(map[string]bool), submitted: make(map[string]*fv.FleetRequest),
		barrier: make(chan struct{}), records: make(map[string][]*fv.FleetRecord)}
	for _, profile := range mix.Scenario.Tuple.Profiles {
		if profile.WorkloadId != mix.Program.Repeat {
			queue.all = append(queue.all, mix.Scenario.Bindings[profile.WorkloadId].RequestID)
		}
	}
	return queue
}

func (q *exerciseQueue) Preflight(
	_ context.Context,
	key fleetproof.Occurrence,
	_ fleet.Binding,
	_ *fv.FleetRequest,
) error {
	q.prepared[key.RequestID] = true
	return nil
}

func (q *exerciseQueue) Submit(
	_ context.Context,
	key fleetproof.Occurrence,
	_ fleet.Binding,
	request *fv.FleetRequest,
) error {
	q.mu.Lock()
	if len(q.prepared) != len(q.all)+1 || q.submitted[key.RequestID] != nil {
		q.t.Error("partial preflight or replay")
	}
	if key.WorkloadID == "again" {
		if !q.measured {
			q.t.Error("submission before measurements")
		}
		request.Estimate = &fv.FleetDimensions{CpuCores: proto.Float64(0.5)}
	}
	q.submitted[key.RequestID] = request
	if len(q.submitted) == len(q.all) {
		close(q.barrier)
	}
	q.mu.Unlock()
	<-q.barrier // no enqueue can return until every first-wave competitor has arrived
	if key.WorkloadID == "command" {
		return errors.New("reply lost")
	}
	return nil
}

func (q *exerciseQueue) Reconcile(_ context.Context, key fleetproof.Occurrence) (*fv.FleetRequest, error) {
	q.reconciled = append(q.reconciled, key.RequestID)
	return q.submitted[key.RequestID], nil
}

func (q *exerciseQueue) ReadFleetHistory(_ context.Context, id string) (fleet.History, error) {
	records := q.records[id]
	if records == nil {
		ids := q.all
		if id == "req-again" {
			ids = []string{id}
		}
		records = []*fv.FleetRecord{
			{
				RequestId: id,
				RecordId:  "board",
				Body:      &fv.FleetRecord_Board{Board: &fv.FleetBoard{Generation: 1, RequestIds: ids}},
			},
		}
	}
	if id == "req-cpu" && len(records) > 1 {
		q.measured = true
	}
	return fleet.History{Request: q.submitted[id], Records: records}, nil
}

func (q *exerciseQueue) Observe(context.Context, string) ([]*v1.ProofObservation, error) {
	return q.facts, nil
}

func (q *exerciseQueue) measurement(t *testing.T) {
	t.Helper()
	seed := prooftest.FourSlots(t)
	records := seed.Histories[2].Records
	records[0].GetBoard().RequestIds = q.all
	records = append(
		records,
		&fv.FleetRecord{RecordId: "measured", Body: &fv.FleetRecord_Feedback{Feedback: &fv.FleetFeedback{
			AttemptId:  "attempt",
			ReadingsId: "sample",
			ResultId:   "result",
			Estimate:   &fv.FleetDimensions{CpuCores: proto.Float64(0.5)},
		}}},
	)
	for _, record := range records {
		record.RequestId = "req-cpu"
	}
	q.records["req-cpu"] = records
	for _, fact := range seed.Observations {
		if fact.RequestId == "request-coral" {
			fact.RequestId = "req-cpu"
			q.facts = append(q.facts, fact)
		}
	}
}

func TestFleetR12_ScenarioSubmission(t *testing.T) {
	mix := mixedtest.NewMixed(t)
	fourthManifest(t, mix)
	runner := mix.Runner(t)
	queue := newQueue(t, mix)
	queue.measurement(t)
	runner.Admission, runner.Observer, runner.Disposable = queue, queue, &enginehost.ProofController{}
	synctest.Test(t, func(t *testing.T) {
		response, err := runner.Exercise(t.Context(), mix.Request)
		if err != nil || response.GetReceipt().GetReceiptId() != mix.Request.ExerciseId {
			t.Fatalf("exercise: %v", err)
		}
	})
	if !slices.Equal(queue.reconciled, []string{"req-command"}) || len(queue.submitted) != len(mix.Requests) ||
		len(mix.Sealed.Histories) != len(mix.Requests) {
		t.Fatalf("missing work or reconciliation: %v", queue.reconciled)
	}
	projects := make(map[string]bool)
	for _, history := range mix.Sealed.Histories {
		projects[history.Keys[0].Repository] = true
		if history.QueueId != "common" || strings.Contains(history.Keys[0].Repository, "/") {
			t.Fatal("wrong queue or private key leaked")
		}
		if history.WorkloadId == mix.Program.Repeat {
			if history.PreviousRequestId != "req-cpu" || history.FeedbackId != "measured" ||
				history.Estimate.GetCpuCores() != 0.5 {
				t.Fatal("missing measured resubmission")
			}
		} else if !slices.Equal(history.Records[0].GetBoard().RequestIds, queue.all) {
			t.Fatal("separate board")
		}
	}
	fourth := queue.submitted["req-command"]
	if len(projects) != 4 || fourth.Pins.Declaration.GetBlob() == "" || fourth.Pins.Profile != "command" ||
		!slices.Equal(
			fourth.Argv,
			[]string{"existing-tool", "command"},
		) || len(mix.Sealed.Observations) != len(queue.facts) {
		t.Fatal("fourth project or independent sources missing")
	}
	if _, err := runner.Exercise(t.Context(), mix.Request); !errors.Is(err, fleetproof.ErrConflict) {
		t.Fatalf("duplicate: %v", err)
	}
	t.Logf(
		"common board: %d simultaneous enqueues, four projects; req-command one manifest, lost reply reconciled; req-cpu/measured -> req-again",
		len(queue.all),
	)
}

func proofFact(id string, source v1.ProofSource) *v1.ProofObservation {
	return &v1.ProofObservation{
		ObservationId: id,
		Source:        source,
		Provenance:    v1.ProofProvenance_PROOF_PROVENANCE_SYNTHETIC,
		Observed:      &timestamppb.Timestamp{Seconds: 7},
		ValidUntil:    &timestamppb.Timestamp{Seconds: 19},
	}
}

func spotList(id string, machine *fv.FleetMachine) *v1.ProofObservation {
	fact := proofFact(id, v1.ProofSource_PROOF_SOURCE_PROVIDER)
	list := &v1.ProofProvider{
		ClassId:       "lab",
		Action:        "list",
		ListSucceeded: proto.Bool(true),
		Uncertain:     proto.Bool(false),
	}
	if machine != nil {
		list.Instances = []*v1.ProofInstance{
			{
				Machine:    machine,
				InstanceId: machine.MachineId,
				Spot:       proto.Bool(true),
				Pending:    proto.Bool(false),
				Uncertain:  proto.Bool(false),
			},
		}
	}
	fact.Fact = &v1.ProofObservation_Provider{Provider: list}
	return fact
}

type lossOperator struct {
	mutate                func(*enginehost.ProofOwnership)
	calls, effects, reads int
	observed              *v1.ProofObservation
	ambiguous             bool
}

func (operator *lossOperator) InterruptIf(
	_ context.Context,
	target fleetproof.Intervention,
	guard func(enginehost.ProofOwnership) error,
) (*v1.ProofObservation, error) {
	operator.calls++
	fresh := fleet.Freshness{ObservedAt: time.Unix(7, 0), ValidUntil: time.Unix(19, 0), Authenticated: true}
	current := enginehost.ProofOwnership{
		Owner:           target,
		Authorized:      true,
		Disposable:      true,
		Isolated:        true,
		CollectionClear: true,
		Freshness:       fresh,
		Provider: fleet.Provider{
			Freshness: fresh,
			Instances: []fleet.Instance{
				{
					ID:        target.InstanceID,
					Machine:   proto.CloneOf(target.Machine),
					Spot:      true,
					HourlyUSD: proto.Float64(1),
				},
			},
		},
	}
	if operator.mutate != nil {
		operator.mutate(&current)
	}
	if err := guard(current); err != nil {
		return nil, err
	}
	operator.effects++
	fact := proofFact("interrupted", v1.ProofSource_PROOF_SOURCE_OPERATOR)
	fact.RequestId, fact.AttemptId, fact.Machine, fact.InstanceId = target.RequestID, target.AttemptID, target.Machine, target.InstanceID
	fact.GrantId, fact.LeaseId, fact.HolderId = target.GrantID, target.LeaseID, target.HolderID
	fact.Fact = &v1.ProofObservation_Intervention{
		Intervention: &v1.ProofIntervention{
			InterventionId: target.InterventionID,
			FenceId:        target.FenceID,
			Interrupted: proto.Bool(
				true,
			),
			Authorized: proto.Bool(true),
			Owned:      proto.Bool(true),
			Disposable: proto.Bool(true),
			OtherWork:  proto.Bool(false),
			CollectionPending: proto.Bool(
				false,
			),
			OccupancyUncertain: proto.Bool(false),
			EffectUncertain:    proto.Bool(false),
		},
	}
	operator.observed = fact
	return nil, errors.New("reply lost")
}

func (operator *lossOperator) LookupIntervention(
	_ context.Context,
	key fleetproof.Intervention,
) (*v1.ProofObservation, error) {
	operator.reads++
	if operator.ambiguous || key.InterventionID != operator.observed.GetIntervention().GetInterventionId() ||
		key.FenceID != "before" {
		return nil, errors.New("unconfirmed")
	}
	return operator.observed, nil
}

func TestFleetR12_DisposableRecovery(t *testing.T) {
	for name, mutate := range map[string]func(*enginehost.ProofOwnership){
		"safe": nil, "ambiguous": nil,
		"other work":          func(o *enginehost.ProofOwnership) { o.Isolated = false },
		"collection":          func(o *enginehost.ProofOwnership) { o.CollectionClear = false },
		"stale":               func(o *enginehost.ProofOwnership) { o.Freshness.ValidUntil = time.Unix(8, 0) },
		"pending":             func(o *enginehost.ProofOwnership) { o.Provider.Instances[0].Pending = true },
		"changed lease":       func(o *enginehost.ProofOwnership) { o.Owner.LeaseID = "changed" },
		"new boot":            func(o *enginehost.ProofOwnership) { o.Provider.Instances[0].Machine.Incarnation = "changed" },
		"not disposable":      func(o *enginehost.ProofOwnership) { o.Disposable = false },
		"not authorized":      func(o *enginehost.ProofOwnership) { o.Authorized = false },
		"uncertain occupancy": func(o *enginehost.ProofOwnership) { o.Provider.Uncertain = true },
	} {
		t.Run(name, func(t *testing.T) {
			operator := &lossOperator{mutate: mutate, ambiguous: name == "ambiguous"}
			mix := mixedtest.NewMixed(t)
			runner := mix.Runner(t)
			queue := newQueue(t, mix)
			queue.measurement(t)
			runner.Admission, runner.Observer = queue, queue
			runner.Disposable = &enginehost.ProofController{
				Program: mix.Program,
				Loss:    operator,
				Now:     runner.Now,
				Caller: func(context.Context) (enginehost.ProofCaller, error) {
					return enginehost.ProofCaller{LocalOperator: true, OutsideWork: true}, nil
				},
			}
			seed := prooftest.FourSlots(t).Histories[1].Records
			for _, record := range seed {
				record.RequestId = "req-loss"
			}
			seed[0].GetBoard().RequestIds = queue.all
			queue.records["req-loss"] = seed[:4]
			queue.facts = append(queue.facts, spotList("before", seed[3].GetAttempt().Machine))
			step := 0
			runner.Next = func(context.Context, string) (bool, error) {
				step++
				return step == 1, nil
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if name == "safe" {
				// A controller restart after the intervention, before any lookup or seal.
				runner.Next = func(context.Context, string) (bool, error) {
					replacement(queue, seed)
					cancel()
					return false, context.Canceled
				}
			}
			_, runErr := runner.Exercise(ctx, mix.Request)
			if name == "safe" {
				if !errors.Is(runErr, fleetproof.ErrUnpublished) || mix.Sealed != nil || operator.effects != 1 {
					t.Fatalf("wrong interruption point: %v", runErr)
				}
				runner.Next = func(context.Context, string) (bool, error) { return false, nil }
				if _, err := runner.Recover(t.Context(), mix.Request); err != nil {
					t.Fatal(err)
				}
			} else if runErr != nil {
				t.Fatal(runErr)
			}
			if operator.calls != 1 || operator.reads == 0 || (operator.effects == 1) != (mutate == nil) ||
				len(queue.submitted) != len(mix.Requests) {
				t.Fatalf("unsafe intervention or replay: %+v", operator)
			}
			if name == "safe" {
				checkReplacement(t, mix.Sealed)
			} else if !slices.Contains(mix.Sealed.GapCodes, "loss-unconfirmed") {
				t.Fatal("uncertainty silently dropped")
			}
			t.Logf(
				"req-loss/attempt, lease, before: %d effects; lost reply reconciled by %d reads",
				operator.effects,
				operator.reads,
			)
		})
	}
}

func replacement(queue *exerciseQueue, seed []*fv.FleetRecord) {
	seed[5].GetResult().Outcome = fv.FleetOutcome_FLEET_OUTCOME_LOST
	machine := &fv.FleetMachine{MachineId: "new", Incarnation: "new-boot"}
	grant := proto.CloneOf(seed[1])
	grant.RecordId = "recovery"
	lease := proto.CloneOf(seed[2])
	lease.RecordId = "new-lease"
	lease.SupersedesRecordId = "release"
	lease.GetLease().RulingId = "recovery"
	lease.GetLease().Machine = machine
	lease.GetLease().GrantId = "new-grant"
	attempt := proto.CloneOf(seed[3])
	attempt.RecordId = "new-attempt"
	attempt.GetAttempt().LeaseId = "new-lease"
	attempt.GetAttempt().Machine = machine
	attempt.GetAttempt().GrantId = "new-grant"
	result := proto.CloneOf(seed[5])
	result.RecordId = "replacement"
	result.GetResult().Machine = machine
	result.GetResult().AttemptId = "new-attempt"
	result.GetResult().LeaseId = "new-lease"
	result.GetResult().Outcome = fv.FleetOutcome_FLEET_OUTCOME_SUCCEEDED
	queue.records["req-loss"] = append(seed, grant, lease, attempt, result)
	late := proofFact("late", v1.ProofSource_PROOF_SOURCE_ORIGIN)
	late.RequestId = "req-loss"
	late.AttemptId = "attempt"
	late.LeaseId = "lease"
	late.Machine = seed[3].GetAttempt().Machine
	late.Fact = &v1.ProofObservation_Acceptance{
		Acceptance: &v1.ProofAcceptance{Late: proto.Bool(true), Accepted: proto.Bool(false)},
	}
	queue.facts = append(
		queue.facts,
		spotList("gone", nil),
		late,
		spotList("replaced", machine),
		spotList("retired", nil),
	)
}

func checkReplacement(t *testing.T, exercise *v1.FleetExercise) {
	t.Helper()
	if len(exercise.GapCodes) != 0 {
		t.Fatalf("incomplete %v", exercise.GapCodes)
	}
	var ids []string
	for _, fact := range exercise.Observations {
		if fact.GetProvider() != nil || fact.GetIntervention() != nil || fact.GetAcceptance().GetLate() {
			ids = append(ids, fact.ObservationId)
		}
		if fact.ObservationId == "late" &&
			(fact.GetAcceptance().GetAccepted() || fact.LeaseId != "lease" || fact.AttemptId != "attempt") {
			t.Fatal("late result not fenced")
		}
	}
	if !slices.Equal(ids, []string{"before", "interrupted", "gone", "late", "replaced", "retired"}) {
		t.Fatalf("provider order: %v", ids)
	}
	for _, history := range exercise.Histories {
		if history.RequestId != "req-loss" {
			continue
		}
		last := history.Records[len(history.Records)-1].GetResult()
		if last.GetAttemptId() != "new-attempt" || last.GetOutcome() != fv.FleetOutcome_FLEET_OUTCOME_SUCCEEDED ||
			last.Machine.Incarnation != "new-boot" {
			t.Fatal("missing Warden replacement")
		}
		t.Log("gone -> late attempt rejected -> recovery ruling -> new-attempt/new-boot succeeded -> retired to zero")
		return
	}
	t.Fatal("missing loss history")
}
