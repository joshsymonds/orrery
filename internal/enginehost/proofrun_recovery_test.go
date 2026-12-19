package enginehost

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type proofReplay struct {
	proof.UnavailableRuns
	work           proof.RunWork
	auth           proof.RunAuthority
	host           *ProofCoordinator
	filed          map[string]*proof.Record
	entered, leave chan struct{}
	recovered      proof.Append
	check          func(proof.RunAuthority, string, string, *v1.ProofRecord_Consumer) error
	calls          int
	events         []string
	cleanFail      int
	// emit makes Observe retain observation, as the physical executor does, before it returns.
	emit        bool
	observation *proof.Record
}

func newProofReplay() *proofReplay {
	p := &proofReplay{filed: map[string]*proof.Record{}}
	p.auth.Access.Principal.ID = "session"
	p.host = &ProofCoordinator{
		Ledger:   p,
		Services: ProofRunServices{Ownership: p, Executor: p, Application: p, Model: proof.RespondFunc(p.answer)},
	}
	w := &p.work
	w.Fence = proof.Fence{WorkID: "work", Generation: 1}
	w.Attempt = &v1.ProofRecord_Attempt{AttemptId: "attempt", Generation: 1}
	for _, id := range []string{"yes", "no"} {
		c := &v1.ProofRecord_Consumer{
			ConsumerId: id,
			Scope:      &v1.ProofRecord_Scope{Change: id, Repository: "repo"},
			Slot:       proto.Uint32(0),
		}
		ex := &v1.ProofRecord_Execution{
			ManifestId: id + "-manifest",
			Members:    []string{"done", "missing"},
			Consumers:  []*v1.ProofRecord_Consumer{c},
			Generation: 1,
		}
		set := proof.MemberSet{
			RequestID: id,
			Execution: ex,
			Inputs:    proof.ResolvedInputs{InputRequest: proof.InputRequest{Receiver: c}},
		}
		if id == "yes" {
			w.Source = set
			w.Attempt.Consumers = ex.Consumers
		}
		exp := &proof.Record{
			Id: id + "-expect",
			Payload: &v1.ProofRecord_Expectation_{
				Expectation: &v1.ProofRecord_Expectation{Member: "done", Assertion: id},
			},
		}
		d := runDriver{auth: p.auth}
		w.Owners = append(
			w.Owners,
			proof.Ownership{
				Receiver:    c,
				Request:     d.execution(set),
				Expectation: exp,
				Obligation:  &proof.Record{Id: id + "-claim"},
				Members:     ex.Members,
			},
		)
	}
	w.Observations = []*proof.Record{
		{
			Id: "obs",
			Payload: &v1.ProofRecord_Observation_{
				Observation: &v1.ProofRecord_Observation{
					Integrity:  proofIntact,
					AttemptId:  "attempt",
					ManifestId: "yes-manifest",
					Members:    []*v1.ProofRecord_Member{{Name: "done", State: proofIntact}},
				},
			},
		},
	}
	w.Completed = &v1.ProofRecord_Executed{Attempt: w.Attempt, ObservationIds: []string{"obs"}}
	return p
}
func (p *proofReplay) Recoverable(context.Context, proof.RunAuthority) ([]proof.RunWork, error) {
	return []proof.RunWork{p.work}, nil
}
func (*proofReplay) ProofPredecessor(context.Context, string, string) (int64, error) { return 0, nil }
func (p *proofReplay) ProofDelivery(_ context.Context, _ proof.RunAuthority, _, id string) (*proof.Record, error) {
	return p.filed[id], nil
}

func (p *proofReplay) AppendAuthorizedProofs(
	_ context.Context,
	_ proof.Access,
	in proof.Append,
) (proof.Receipt, error) {
	if p.filed[in.WriteID] != nil {
		return proof.Receipt{}, proof.ErrConflict
	}
	// Inventory writes have no result. Count the declaration once under
	// its write ID. An assessment can have a result for each request.
	if in.Records[0].GetDeclaration() != nil {
		p.filed[in.WriteID] = in.Records[0]
	}
	for _, record := range in.Records {
		if record.GetResult() != nil {
			p.filed[record.RequestId] = record
		}
	}
	return proof.Receipt{}, nil
}

func (p *proofReplay) Check(
	_ context.Context,
	auth proof.RunAuthority,
	actor, id string,
	receiver *v1.ProofRecord_Consumer,
) error {
	if p.check != nil {
		return p.check(auth, actor, id, receiver)
	}
	return nil
}

func (p *proofReplay) Apply(
	_ context.Context,
	_ proof.RunAuthority,
	app proof.Application,
) (*proof.Record, proof.Receipt, error) {
	p.calls++
	if p.entered != nil && p.calls == 1 {
		close(p.entered)
		<-p.leave
	}
	req := app.Request.GetRequest()
	r := &proof.Record{
		Id:    app.Request.Id + "/applied",
		State: proofIntact,
		Payload: &v1.ProofRecord_Result_{
			Result: &v1.ProofRecord_Result{
				Operation: &v1.ProofRecord_Result_Applicability{
					Applicability: &v1.ProofRecord_Applied{
						Receiver:       req.Receiver,
						ObservationIds: []string{req.GetApplicability().ObservationId},
					},
				},
			},
		},
	}
	p.filed[app.Write.WriteID] = r
	return r, proof.Receipt{}, nil
}
func (*proofReplay) answer(_ context.Context, j proof.Judgment) (*proof.Record, error) {
	r := proto.CloneOf(j.Request)
	req := r.GetRequest()
	choice := &v1.ProofRecord_Decision{RequestRecordId: r.Id}
	r.Payload = &v1.ProofRecord_Decision_{Decision: choice}
	if rec := req.GetRecovery(); rec != nil {
		if !strings.Contains(r.Reason, "missing") || j.Citations[0].Id != "obs" {
			return nil, proof.ErrInvalid
		}
		choice.Operation = &v1.ProofRecord_Decision_Recovery{
			Recovery: &v1.ProofRecord_RecoveryDecision{
				Action:             "replace",
				PriorAttemptId:     rec.AttemptId,
				ExpectedGeneration: rec.Generation,
			},
		}
		return r, nil
	}
	rev := req.GetReview()
	v := &v1.ProofRecord_Verdict{
		Outcome:        proofIntact,
		Reason:         "reported",
		ObservationIds: rev.ObservationIds,
		ExpectationIds: rev.ExpectationIds,
		Members:        []string{"done"},
	}
	a := proto.CloneOf(v)
	if rev.Assertion == "no" {
		a.Outcome = proofMissing
		a.Uncertainties = []string{"different assertion"}
	}
	choice.Operation = &v1.ProofRecord_Decision_Review{
		Review: &v1.ProofRecord_Verdicts{Receiver: req.Receiver, Execution: v, Assertion: a},
	}
	return r, nil
}

func (p *proofReplay) Recover(
	_ context.Context,
	e proof.RunEvent,
	_ *v1.ProofRecord_RecoveryDecision,
) (proof.RunWork, error) {
	p.recovered = e.Write
	return proof.RunWork{}, proof.ErrUnavailable
}

type adoptionRows struct {
	CaptureStore
	checked []string
}

func (*adoptionRows) RunningCaptures(context.Context) ([]store.Capture, error) {
	return []store.Capture{{ID: "bound"}}, nil
}
func (*adoptionRows) UnrecordedCaptureEnds(context.Context) ([]store.Capture, error) {
	return []store.Capture{{ID: "filed"}}, nil
}
func (s *adoptionRows) ProofOwnsCapture(ctx context.Context, id string) (bool, error) {
	s.checked = append(s.checked, id)
	return true, ctx.Err()
}

// Launch never runs in these replays. Observe runs only when a test sets emit, to retain observation.
func (p *proofReplay) Launch(context.Context, proof.RunAuthority, proof.RunWork) (*v1.ProofRecord_Attempt, error) {
	p.events = append(p.events, "launch")
	return nil, proof.ErrUnavailable
}

func (p *proofReplay) Observe(
	_ context.Context,
	_ proof.RunAuthority,
	work proof.RunWork,
	emit func(*proof.Record) error,
) (*v1.ProofRecord_Executed, error) {
	p.events = append(p.events, "observe")
	if !p.emit {
		return nil, proof.ErrUnavailable
	}
	if err := emit(proto.CloneOf(p.observation)); err != nil {
		return nil, err
	}
	return &v1.ProofRecord_Executed{Attempt: work.Attempt, ObservationIds: []string{p.observation.Id}}, nil
}

// Retain keeps the emitted observation on the run, as the ledger does.
func (p *proofReplay) Retain(_ context.Context, e proof.RunEvent, _ string, _ *v1.ProofRecord_Observation) error {
	p.work.Observations = append(p.work.Observations, e.Write.Records[0])
	return nil
}

// Clean fails cleanFail times, then succeeds. It stands for holder and worktree removal after retention.
func (p *proofReplay) Clean(context.Context, proof.RunAuthority, proof.RunWork) error {
	if p.cleanFail > 0 {
		p.cleanFail--
		p.events = append(p.events, "clean-fail")
		return errors.New("holder clear timed out")
	}
	p.events = append(p.events, "clean")
	return nil
}

func (p *proofReplay) Complete(_ context.Context, e proof.RunEvent, _ *v1.ProofRecord_Executed) error {
	p.events = append(p.events, "complete")
	p.filed[e.Write.WriteID] = e.Write.Records[0]
	return nil
}

// cancelRecovery is the planner's answer when it returns the run without resuming it.
func cancelRecovery(_ context.Context, j proof.Judgment) (*proof.Record, error) {
	r := proto.CloneOf(j.Request)
	rec := r.GetRequest().GetRecovery()
	r.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: r.Id,
			Operation: &v1.ProofRecord_Decision_Recovery{
				Recovery: &v1.ProofRecord_RecoveryDecision{
					Action:             "cancel",
					PriorAttemptId:     rec.AttemptId,
					ExpectedGeneration: rec.Generation,
					Instructions:       "retry cleanup",
				},
			},
		},
	}
	return r, nil
}

func (p *proofReplay) DetachConsumer(_ context.Context, e proof.RunEvent, c *v1.ProofRecord_Consumer) error {
	if e.Fence != p.work.Fence || !proto.Equal(e.Write.Records[0].GetLink().Receiver, c) {
		return proof.ErrStale
	}
	p.work.Owners = slices.DeleteFunc(p.work.Owners, func(o proof.Ownership) bool { return proto.Equal(o.Receiver, c) })
	return nil
}

func TestProofRunRecovery(t *testing.T) {
	t.Run("last_consumer", func(t *testing.T) {
		p := newProofReplay()
		p.work.Completed = nil
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		p.host.active = map[proof.Fence]*proofDrive{p.work.Fence: {cancel: cancel}}
		for remaining := 1; remaining >= 0; remaining-- {
			if err := p.host.Detach(t.Context(), p.auth, p.work.Fence, p.work.Owners[0].Receiver); err != nil {
				t.Fatal(err)
			}
			if len(p.work.Owners) != remaining || (ctx.Err() != nil) != (remaining == 0) {
				t.Fatal(remaining, ctx.Err())
			}
		}
	})
	t.Run("mixed_members", func(t *testing.T) {
		p := newProofReplay()
		p.work.Completed = nil
		p.work.Remaining = []string{"missing"}
		err := p.host.Resume(t.Context(), p.auth)
		if !errors.Is(err, proof.ErrUnavailable) || len(p.filed) != 4 || len(p.recovered.Records) != 4 {
			t.Fatal(err, p.filed, p.recovered)
		}
		next := p.recovered.Records[3].GetRequest().GetExecution()
		if next.Generation != 2 || !slices.Equal(next.Members, []string{"missing"}) {
			t.Fatal(next)
		}
	})
	t.Run("dissent", func(t *testing.T) {
		p := newProofReplay()
		if err := p.host.Resume(t.Context(), p.auth); err != nil {
			t.Fatal(err)
		}
		got := map[string]v1.ProofRecord_Outcome{}
		for _, r := range p.filed {
			if v := r.GetResult().GetReview(); v != nil {
				if v.Execution.Outcome != proofIntact ||
					v.Receiver.ConsumerId == "no" && len(v.Assertion.Uncertainties) != 1 {
					t.Fatal(v)
				}
				got[v.Receiver.ConsumerId] = v.Assertion.Outcome
			}
		}
		if got["yes"] != proofIntact || got["no"] != proofMissing {
			t.Fatal(got)
		}
	})
	t.Run("late_delivery", func(t *testing.T) {
		p := newProofReplay()
		d := runDriver{host: p.host, auth: p.auth, work: p.work}
		p.work.Generation++
		if !errors.Is(d.refresh(t.Context()), proof.ErrStale) {
			t.Fatal("old generation accepted")
		}
		late := proto.CloneOf(p.work.Observations[0])
		late.RequestId = d.work.Source.RequestID
		late.GetObservation().AttemptId = "superseded"
		if !errors.Is(d.retain(t.Context(), late), proof.ErrStale) {
			t.Fatal("late report accepted")
		}
	})
	t.Run("resume_once", func(t *testing.T) {
		p := newProofReplay()
		p.entered, p.leave = make(chan struct{}), make(chan struct{})
		done := make(chan error, 1)
		go func() { done <- p.host.Resume(t.Context(), p.auth) }()
		<-p.entered
		err := p.host.Resume(t.Context(), p.auth)
		close(p.leave)
		if err = errors.Join(
			err,
			<-done,
			p.host.Resume(t.Context(), p.auth),
		); err != nil || p.calls != 2 ||
			len(p.filed) != 4 {
			t.Fatal(err, p.calls, p.filed)
		}
	})
	t.Run("legacy_coexistence", func(t *testing.T) {
		ledger := new(adoptionRows)
		c := NewCaptures(CapturesConfig{Store: ledger, Now: commandTestTime})
		defer c.Close()
		if err := c.Resume(t.Context()); err != nil || !slices.Equal(ledger.checked, []string{"bound", "filed"}) {
			t.Fatal(err, ledger.checked)
		}
	})
}

// A retained observation whose cleanup fails must not settle, and no completion is filed. The planner is not asked about
// cleanup. A later pass retries only the cleanup, then completes. The command is never launched or observed again.
func TestProofRunCleanupAfterObservation(t *testing.T) {
	p := newProofReplay()
	p.work.Completed = nil
	p.cleanFail = 1
	p.host.Services.Model = proof.RespondFunc(func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
		if j.Request.GetRequest().GetRecovery() == nil {
			return p.answer(ctx, j)
		}
		return cancelRecovery(ctx, j)
	})
	if err := p.host.Resume(t.Context(), p.auth); err == nil {
		t.Fatalf("failed cleanup settled the run: events=%v", p.events)
	}
	if got := strings.Join(p.events, " "); strings.Contains(got, "complete") {
		t.Fatalf("completion filed before cleanup succeeded: %s", got)
	}
	p.host.Services.Model = proof.RespondFunc(p.answer)
	if err := p.host.Resume(t.Context(), p.auth); err != nil {
		t.Fatal(err, p.events)
	}
	if got := strings.Join(p.events, " "); p.filed["yes/run"] == nil || strings.Contains(got, "launch") ||
		strings.Contains(got, "observe") || !strings.HasSuffix(got, "clean complete") {
		t.Fatalf("retry did not clean before completing: %s", got)
	}
}

// reviewed reports whether a receiver's verdict has been filed.
func (p *proofReplay) reviewed(consumer string) bool {
	for _, rec := range p.filed {
		if v := rec.GetResult().GetReview(); v != nil && v.Receiver.ConsumerId == consumer {
			return true
		}
	}
	return false
}

// A holder clear that times out after the observation is retained is not a recovery question. The report still reaches
// its receiver and the run stays open. The next pass, after a restart, retries only the cleanup, then completes. The
// planner is never asked, and the command is never observed again.
func TestProofRunCleanupAfterEmit(t *testing.T) {
	p := newProofReplay()
	p.work.Completed = nil
	p.observation = p.work.Observations[0]
	p.observation.RequestId = p.work.Source.RequestID
	p.observation.Scope = p.work.Source.Inputs.Receiver.Scope
	p.work.Observations = nil
	p.emit = true
	p.cleanFail = 1
	recoveries := 0
	p.host.Services.Model = proof.RespondFunc(func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
		if j.Request.GetRequest().GetRecovery() != nil {
			recoveries++
			return nil, proof.ErrUnavailable
		}
		return p.answer(ctx, j)
	})
	if err := p.host.Resume(t.Context(), p.auth); err == nil || !strings.Contains(err.Error(), "clean") {
		t.Fatalf("timed out cleanup was not reported: %v events=%v", err, p.events)
	}
	if recoveries != 0 || !p.reviewed("yes") {
		t.Fatalf("cleanup timeout went to recovery or held the report: recoveries=%d events=%v", recoveries, p.events)
	}
	if got := strings.Join(p.events, " "); got != "observe clean-fail" || p.filed["yes/run"] != nil {
		t.Fatalf("run settled before cleanup succeeded: %s", got)
	}
	if err := p.host.Resume(t.Context(), p.auth); err != nil || recoveries != 0 {
		t.Fatal(err, recoveries, p.events)
	}
	if got := strings.Join(p.events, " "); got != "observe clean-fail clean complete" || p.filed["yes/run"] == nil {
		t.Fatalf("restart did not retry only the cleanup: %s", got)
	}
}

// The last receiver's detach retires the run. A retained attempt is cleaned before that commit, so a failed cleanup
// leaves the receiver attached, and a later detach retries the cleanup and then commits.
func TestProofRunDetachCleanup(t *testing.T) {
	p := newProofReplay()
	sweeps := 0
	p.host.sweepRetired = func(context.Context) error { sweeps++; return nil }
	defer func() {
		if sweeps != 1 {
			t.Errorf("retirement sweeps=%d", sweeps)
		}
	}()
	p.work.Completed = nil
	if err := p.host.Detach(t.Context(), p.auth, p.work.Fence, p.work.Owners[1].Receiver); err != nil {
		t.Fatal(err)
	}
	p.cleanFail = 1
	last := p.work.Owners[0].Receiver
	if err := p.host.Detach(t.Context(), p.auth, p.work.Fence, last); err == nil || len(p.work.Owners) != 1 {
		t.Fatalf(
			"last receiver left retained attempt uncleaned: %v owners=%d events=%v",
			err,
			len(p.work.Owners),
			p.events,
		)
	}
	if err := p.host.Detach(t.Context(), p.auth, p.work.Fence, last); err != nil || len(p.work.Owners) != 0 {
		t.Fatal(err, len(p.work.Owners))
	}
	if got := strings.Join(p.events, " "); got != "clean-fail clean" {
		t.Fatalf("detach did not clean once before retiring: %s", got)
	}
}

func TestProofRecoveryApplicability(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after error
		sibling       bool
		want          string
	}{
		{"stale_before_review", proof.ErrStale, nil, false, "check yes"},
		{"drift_during_review", nil, proof.ErrStale, false, "check yes,review yes,check yes"},
		{"check_unavailable", proof.ErrUnavailable, nil, false, "check yes"},
		{"sibling_independence", proof.ErrStale, nil, true, "check yes,check no,review no,check no"},
		{"unchanged_once", nil, nil, false, "check yes,review yes,check yes"},
		{"forbidden", proof.ErrForbidden, nil, false, "check yes"},
		{"forbidden_during_review", nil, proof.ErrForbidden, false, "check yes,review yes,check yes"},
		{"resolver_failure", nil, errors.New("resolver failed"), false, "check yes,review yes,check yes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newProofReplay()
			if !tc.sibling {
				p.work.Owners = p.work.Owners[:1]
			}
			// Interrupt at judgment, leaving only the successful applications.
			p.host.Services.Model = proof.RespondFunc(func(context.Context, proof.Judgment) (*proof.Record, error) {
				return nil, context.Canceled
			})
			if err := p.host.Resume(t.Context(), p.auth); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			saved := map[string]*proof.Record{}
			for _, r := range p.filed {
				saved[r.GetResult().GetApplicability().GetReceiver().GetConsumerId()] = proto.CloneOf(r)
			}
			p.auth.Access.Principal.ID = "current"
			p.auth.Isolation = "current isolation"
			var events []string
			failure := tc.before
			p.check = func(auth proof.RunAuthority, actor, id string, receiver *v1.ProofRecord_Consumer) error {
				key := receiver.GetConsumerId()
				events = append(events, "check "+key)
				r := saved[key]
				if auth != p.auth || actor != "current" || id != r.GetId() ||
					!proto.Equal(receiver, r.GetResult().GetApplicability().GetReceiver()) {
					t.Errorf("unexpected application check %v %q %q %v", auth, actor, id, receiver)
				}
				if key == "yes" {
					return failure
				}
				return nil
			}
			p.host.Services.Model = proof.RespondFunc(
				func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
					key := j.Request.GetRequest().Receiver.ConsumerId
					events = append(events, "review "+key)
					failure = tc.after
					return p.answer(ctx, j)
				},
			)
			wantErr := tc.before
			if wantErr == nil {
				wantErr = tc.after
			}
			err := p.host.Resume(t.Context(), p.auth)
			if !errors.Is(err, wantErr) {
				t.Fatalf("resume error %v want %v", err, wantErr)
			}
			if wantErr == nil {
				if err := p.host.Resume(t.Context(), p.auth); err != nil {
					t.Fatal(err)
				}
			}
			var verdicts []string
			for _, r := range p.filed {
				if v := r.GetResult().GetReview(); v != nil {
					verdicts = append(verdicts, v.Receiver.ConsumerId)
				} else if !proto.Equal(r, saved[r.GetResult().GetApplicability().GetReceiver().GetConsumerId()]) {
					t.Fatal("application changed", r)
				}
			}
			var wantVerdicts []string
			if tc.sibling {
				wantVerdicts = []string{"no"}
			} else if wantErr == nil {
				wantVerdicts = []string{"yes"}
			}
			if strings.Join(events, ",") != tc.want || !slices.Equal(verdicts, wantVerdicts) ||
				p.calls != len(p.work.Owners) || len(p.filed) != p.calls+len(verdicts) {
				t.Fatal(events, verdicts, p.calls, p.filed)
			}
		})
	}
}

func TestRecoveryHistory(t *testing.T) {
	t.Parallel()
	p := newProofReplay()
	p.work.Attempt.Host = "host2"
	o := p.work.Observations[0].GetObservation()
	o.Members = []*v1.ProofRecord_Member{{Name: "missing", State: proofMissing, Reason: "missing compiler"}}
	o.Outputs = []*v1.ProofRecord_Output{{Run: "run1", Kind: "stderr", Integrity: proofIntact}}
	p.work.Observations = append(p.work.Observations, proto.CloneOf(p.work.Observations[0]))
	history := recoveryHistory(p.work)
	for _, want := range []string{"host2", "run1", "missing compiler", "stderr", "2 attached"} {
		if !strings.Contains(history, want) {
			t.Fatal(history)
		}
	}
	if strings.Count(history, "missing compiler") != 1 {
		t.Fatal("repeated identical diagnostics", history)
	}
}

func TestBaselineRefusalDelivery(t *testing.T) {
	t.Parallel()
	p := newProofReplay()
	p.auth.Access.Stage.Stage = TaskBaseline
	driver := runDriver{host: p.host, work: p.work, auth: p.auth}
	owner := p.work.Owners[0]
	owner.Receiver.Obligation = "tests"
	req, err := driver.applicationRequest(owner, p.work.Observations[0])
	if err != nil {
		t.Fatal(err)
	}
	app := &v1.ProofRecord_Applied{Receiver: owner.Receiver, RemainingObligationIds: []string{owner.Obligation.Id}}
	result := &proof.Record{
		Id: req.Id + "/applied", RequestId: req.Id, State: proofMissing, Reason: "absent member",
		Payload: &v1.ProofRecord_Result_{Result: &v1.ProofRecord_Result{
			Operation: &v1.ProofRecord_Result_Applicability{Applicability: app},
		}},
	}
	p.filed[req.Id] = result
	// The first delivery still has to let the run settle and review its sibling.
	driver.work.Completed = nil
	if err = driver.deliver(t.Context()); err != nil || len(p.filed) != 3 {
		t.Fatalf("refusal interrupted delivery before completion: %v, records %d", err, len(p.filed))
	}
	driver.work.Completed = p.work.Completed
	var gap *baselineRefusalError
	if err = driver.deliver(t.Context()); !errors.As(err, &gap) || gap.result != result.Id {
		t.Fatalf("completed refusal lost: %v", err)
	}
	app.Receiver = p.work.Owners[1].Receiver
	if err = driver.deliver(t.Context()); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("accepted another receiver's refusal: %v", err)
	}
	app.Receiver = owner.Receiver
	app.RemainingObligationIds = []string{"other"}
	if err = driver.deliver(t.Context()); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("accepted a different obligation: %v", err)
	}
}

func TestBaselineRefusalAfterReplacement(t *testing.T) {
	t.Parallel()
	activation, err := proof.FreezeActivation(proof.ActivationSpec{
		Actor: "driver", Authority: "pin", Change: "change", Candidate: "base", Task: "T1", Slot: new(uint32),
	})
	if err != nil {
		t.Fatal(err)
	}
	key := proof.StageKey{Activation: activation, Stage: TaskBaseline}
	first := &baselineRefusalError{key: key, obligation: "first"}
	second := &baselineRefusalError{key: key, obligation: "second"}
	var gaps []*baselineRefusalError
	if !collectBaselineRefusals(errors.Join(first, second), key, &gaps) {
		t.Fatal("lost joined refusals")
	}
	verdict := &v1.ProofRecord_Verdict{Outcome: proofIntact}
	rows := []proof.StageProgress{{
		Key: key, Obligation: "first", Revision: 1, Disposition: proof.Settled,
		RequestID: "replacement", ApplicationID: "applies", VerdictID: "review",
		Verdicts: &v1.ProofRecord_Verdicts{Execution: verdict, Assertion: verdict},
	}}
	if unresolvedBaseline(gaps, []string{"first"}, rows) != nil ||
		unresolvedBaseline(gaps, []string{"first", "second"}, rows) != second {
		t.Fatal("the replacement should settle only its own obligation")
	}
	for _, cause := range []error{proof.ErrStale, proof.ErrUnavailable, context.Canceled} {
		if collectBaselineRefusals(errors.Join(first, cause), key, &gaps) {
			t.Fatalf("masked %v with a refusal", cause)
		}
	}
}

type receiverReplay struct {
	*proofReplay
	progress map[string]proof.StageProgress
	requests []*proof.Record
}

func (r *receiverReplay) RecordProofReceiver(ctx context.Context, _ proof.RunAuthority, p proof.StageProgress) error {
	r.progress[p.Obligation] = p
	return ctx.Err()
}

func (r *receiverReplay) Apply(
	ctx context.Context,
	auth proof.RunAuthority,
	app proof.Application,
) (*proof.Record, proof.Receipt, error) {
	r.requests = append(r.requests, app.Request)
	result, receipt, err := r.proofReplay.Apply(ctx, auth, app)
	if err == nil && app.Request.GetRequest().Receiver.ConsumerId == "no" {
		result.RequestId = app.Request.Id
		result.State = proofMissing
		applied := result.GetResult().GetApplicability()
		applied.ObservationIds = nil
		applied.RemainingObligationIds = []string{"no-claim"}
	}
	return result, receipt, err
}

func TestProofReceiverReassess(t *testing.T) {
	p := newProofReplay()
	activation, err := proof.FreezeActivation(proof.ActivationSpec{
		Actor: "session", Authority: "pin", Change: "yes", Task: "T1", Slot: proto.Uint32(0),
		Candidate: "new-tip", ExecutionBase: "new-tip", AgreementBase: "agreed", TaskStage: TaskBaseline,
	})
	if err != nil {
		t.Fatal(err)
	}
	p.auth.Access.Stage = proof.StageKey{Stage: TaskBaseline, Activation: activation}
	r := &receiverReplay{proofReplay: p, progress: map[string]proof.StageProgress{}}
	p.host.Ledger = r
	p.host.Services.Application = r
	d := runDriver{host: p.host, auth: p.auth, work: p.work}
	for _, o := range p.work.Owners {
		o.Receiver.Obligation = o.Receiver.ConsumerId
	}
	owner := p.work.Owners[0]
	req, err := d.applicationRequest(owner, p.work.Observations[0])
	if err != nil {
		t.Fatal(err)
	}
	prior, _, err := p.Apply(
		t.Context(),
		p.auth,
		proof.Application{Judgment: proof.Judgment{Request: req}, Write: proof.Append{WriteID: req.Id}},
	)
	if err != nil {
		t.Fatal(err)
	}
	prior.State = proofMissing
	a := prior.GetResult().GetApplicability()
	a.ObservationIds = nil
	a.RemainingObligationIds = []string{owner.Obligation.Id}
	before := proto.CloneOf(prior)
	for range 2 {
		if err = p.host.Resume(t.Context(), p.auth); err != nil {
			t.Fatal(err)
		}
		if len(r.requests) != 2 || !proto.Equal(p.filed[req.Id], before) ||
			r.progress["yes"].Disposition != proof.Settled ||
			r.progress["no"].Disposition != proof.Outstanding {
			t.Fatalf("replayed receipt: %d new judgments, progress %+v", len(r.requests), r.progress)
		}
	}
	for _, want := range []string{TaskBaseline, "agreed", "new-tip", prior.Id} {
		if !strings.Contains(r.requests[0].Reason, want) {
			t.Errorf("missing %q in %q", want, r.requests[0].Reason)
		}
	}
}

// The startup sweep and a restored gate can find the same unfinished
// delivery. The writer must not inspect progress before the sweep files it.
func TestProofRunRecoveryWriterJoin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newProofReplay()
		p.auth.Access.Stage.Stage = TaskGate
		p.entered, p.leave = make(chan struct{}), make(chan struct{})
		sweep, writer := make(chan error, 1), make(chan error, 1)
		go func() { sweep <- p.host.Resume(t.Context(), p.auth) }()
		<-p.entered
		go func() { writer <- p.host.Resume(t.Context(), p.auth) }()
		synctest.Wait()
		early := len(writer) > 0
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		cancelled := p.host.Resume(ctx, p.auth)
		close(p.leave)
		err := errors.Join(<-sweep, <-writer)
		if early || err != nil || !errors.Is(cancelled, context.Canceled) || p.calls != 2 || len(p.filed) != 4 {
			t.Fatalf(
				"early %v, error %v, cancellation %v, judgments %d, records %d",
				early,
				err,
				cancelled,
				p.calls,
				len(p.filed),
			)
		}
	})
}

func (p *proofReplay) RecoverableRun(
	ctx context.Context,
	auth proof.RunAuthority,
	fence proof.Fence,
) (proof.RunWork, error) {
	works, err := p.Recoverable(ctx, auth)
	if err != nil {
		return proof.RunWork{}, err
	}
	for _, w := range works {
		if w.Fence == fence {
			return w, nil
		}
	}
	return proof.RunWork{}, proof.ErrStale
}

func TestRecoveryHistoryReportsExit(t *testing.T) {
	t.Parallel()
	p := newProofReplay()
	o := p.work.Observations[0].GetObservation()
	o.ExitCode = nil
	if got := recoveryHistory(p.work); !strings.Contains(got, "exit=unreported timeout=unreported") {
		t.Errorf("unknown exit must be explicit: %s", got)
	}
	o.ExitCode = new(int32)
	o.Truncated = true
	o.TimedOut = proto.Bool(false)
	if got := recoveryHistory(
		p.work,
	); !strings.Contains(got, "exit=0 timeout=false") ||
		!strings.Contains(got, "truncated=true") {
		t.Errorf("missing physical outcome: %s", got)
	}
}
