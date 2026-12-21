package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// A subscription grants no access. It only signals when to look for a
// retained observation. Registrations and requests live in the stage ledger.
// A restarted driver repeats the authorized lookup before making an offer.
type checkSubscriptions struct {
	mu         sync.Mutex
	active     map[string]*checkFlight
	recovering map[proof.Fence]map[string]struct{}
}

type checkFlight struct {
	producer proof.CheckProducer
	ready    chan struct{}
}

// Reserve all locally uncontended recipes in one critical section. Drive
// judges the entire inventory in one batch. Never wait while holding a lock.
func (s *checkSubscriptions) enter(ids []string, in StageInventory, key proof.StageKey) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		s.active = make(map[string]*checkFlight)
	}
	owned := map[string]*checkFlight{}
	for i, id := range ids {
		if id == "" {
			continue
		}
		m := &in.Members[i]
		m.watchable = true
		m.ready, m.producer = nil, proof.CheckProducer{}
		if f := s.active[id]; f != nil {
			if f.producer.Stage != key.Key() {
				m.ready, m.producer = f.ready, f.producer
			}
			continue
		}
		f := &checkFlight{
			producer: proof.CheckProducer{
				Stage: key.Key(),
				State: "selecting or awaiting admission",
				Since: time.Now().Unix(),
			},
			ready: make(chan struct{}),
		}
		s.active[id], owned[id] = f, f
	}
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for id, f := range owned {
			delete(s.active, id)
			close(f.ready)
		}
	}
}

// Withdrawal leaves an outstanding revision without an application. A
// negative application retains its own decision and recovery path.
func reopenedCheckRevision(rows []proof.StageProgress, key proof.StageKey, obligation string) int64 {
	if key.Stage == integrateBinding || key.Stage == store.TakeMainKind || key.Stage == TaskGate {
		for _, row := range rows {
			if row.Key == key && row.Obligation == obligation && row.Disposition == proof.Outstanding &&
				row.ApplicationID == "" {
				return row.Revision
			}
		}
	}
	return 0
}

func (m StageMember) selectionID() (string, string) {
	id := m.Set.RequestID + "/select"
	if m.previousRevision > 0 {
		// Replaying the former reuse decision would restore the withdrawn citation.
		id += fmt.Sprintf("/reopened/%d", m.previousRevision)
	}
	p := m.producer
	if p.Stage == "" {
		return id, ""
	}
	since := "a time not recorded"
	if p.Since > 0 {
		since = time.Unix(p.Since, 0).UTC().Format(time.RFC3339)
	}
	focus := fmt.Sprintf(
		" Matching producer %s %s generation %d, %s since %s. Waiting costs no additional admission. For action run choose separateSample=false to wait and assess the retained evidence, or true for a separate Warden charge. Explain why.",
		p.Stage,
		p.Run.WorkID,
		p.Run.Generation,
		p.State,
		since,
	)
	id += "/peer/" + signalIdentity(p.Stage, p.Run.WorkID, fmt.Sprint(p.Run.Generation))
	if p.Previous != "" {
		focus += " " + p.Previous
		id += "/" + signalIdentity(p.Previous)
	}
	return id, focus
}

func (in StageInventory) subscription(auth proof.RunAuthority, spec proof.ActivationSpec, i int) string {
	// Only the daemon's Design session authorizer has uniform output access
	// to a Design. Output-specific policies never observe another live run.
	if !subscribes(auth) ||
		spec.Actor != auth.Access.Principal.ID || !plainActivation(spec) {
		return ""
	}
	m := in.Members[i]
	ob := m.Obligation.GetObligation()
	checks, ok := in.Binding.PeerChecks(ob.GetConsumer().GetPhase(), m.Set.Inputs.Actual)
	if !ok || !m.primaryPhase || !proof.PeerObligation(ob) || independentMember(in.Floor, m) {
		return ""
	}
	measurement := proof.Measurement(m.Set.Inputs.Actual)
	if measurement == nil {
		return ""
	}
	data, err := json.Marshal(
		[]any{
			auth.Isolation,
			auth.Access.Principal,
			spec.Design,
			spec.Original,
			spec.Effective,
			spec.Authorized,
			spec.Repository,
			spec.Host,
			spec.AgreementBase,
			spec.ExecutionBase,
			spec.Candidate,
			spec.TargetRef,
			spec.PolicyDigest,
			ob.Consumer.Phase,
			checks,
			ob.Consumer.Obligation,
			ob.Consumer.Expectation,
			m.Set.Inputs.Requested,
			measurement,
		},
	)
	if err != nil {
		return ""
	}
	return string(data)
}

func (d ProofStageDriver) driveInventory(ctx context.Context, auth proof.RunAuthority, key proof.StageKey,
	spec proof.ActivationSpec, in StageInventory, rows []proof.StageProgress) error {
	// RunBinding has excluded outstanding reservations and resolved receivers.
	// An explicit non-reader with incomplete inputs cannot execute or
	// establish its exclusion. Return through the runner's retirement path
	// before any sibling subscribes or reserves physical work.
	for _, m := range in.Members {
		if !m.Obligation.GetObligation().GetRequired() {
			continue
		}
		input := m.Set.Inputs
		member := m.Expectation.GetExpectation().GetMember()
		if gaps := key.BlockedReader(input.Actual, input.Receiver, member); len(gaps) > 0 {
			return &UnstartableMergeError{Member: member, Gaps: gaps}
		}
	}
	driver := d
	for len(in.Members) > 0 {
		ids := make([]string, len(in.Members))
		for i := range in.Members {
			ids[i] = in.subscription(auth, spec, i)
		}
		out, err := driver.driveBatch(ctx, auth, key, in, rows, ids, spec.Change)
		if err != nil {
			return err
		}
		pending, waitErr := in.awaitChecks(ctx, out)
		if waitErr != nil {
			return waitErr
		}
		driver.immediate = nil // A peer wake starts a new evaluation.
		in.Members = pending
	}
	return nil
}

func (d ProofStageDriver) driveBatch(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	in StageInventory,
	rows []proof.StageProgress,
	ids []string,
	change string,
) ([]StageOutcome, error) {
	release := d.Runs.subscriptions.enter(ids, in, key)
	defer release()
	if err := d.populatePriors(ctx, auth, in, rows); err != nil {
		return nil, fmt.Errorf("stage priors: %w", err)
	}
	out, err := d.Drive(ctx, auth, key, in)
	if err == nil && d.Runs.WakeChecks != nil {
		err = d.watchRecovery(ctx, auth, in, rows, out, change)
	}
	return out, err
}

// Release owned recipes before waiting. On wake, re-enter the election
// and reread the ledger. A failed producer cannot wake a launch stampede.
func (in StageInventory) awaitChecks(ctx context.Context, out []StageOutcome) ([]StageMember, error) {
	var pending []StageMember
	for i, result := range out {
		if !result.waiting {
			continue
		}
		m := in.Members[i]
		if m.ready == nil {
			return nil, proof.ErrCheckRunning
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for project check: %w", ctx.Err())
		case <-m.ready:
			pending = append(pending, m)
		}
	}
	return pending, nil
}

func subscribes(auth proof.RunAuthority) bool {
	_, ok := auth.Access.Authorizer.(*proofService)
	return ok && !auth.Independent && !auth.Fresh && auth.FreshnessID == ""
}

func plainActivation(spec proof.ActivationSpec) bool {
	return spec.Task == "" && spec.Requirement == "" && spec.Design != "" && spec.Snapshot == "" &&
		len(spec.Overlay)+len(spec.Delivery) == 0
}

// Register only a receiver that chose to wait on a recovered reservation.
// Recheck the authorized snapshot after subscribing. A producer that ended
// during selection cannot be missed, even when the flow is still driving
// this receiver. No coordinator mutex is held across a store read.
func (d ProofStageDriver) watchRecovery(ctx context.Context, auth proof.RunAuthority, in StageInventory,
	rows []proof.StageProgress, out []StageOutcome, change string) error {
	var waiting []StageMember
	for i, result := range out {
		m := in.Members[i]
		if result.waiting && m.ready == nil && m.producer.Run.WorkID != "" {
			waiting = append(waiting, m)
		}
	}
	if len(waiting) == 0 {
		return nil
	}
	in.Members = slices.Clone(waiting)
	s := &d.Runs.subscriptions
	for i, m := range waiting {
		s.watch(m.producer.Run, change)
		in.Members[i].producer = proof.CheckProducer{}
	}
	err := d.populatePriors(ctx, auth, in, rows)
	for i, m := range waiting {
		old := m.producer.Run
		if err != nil || in.Members[i].producer.Run != old {
			if s.remove(old, change) && err == nil {
				d.Runs.WakeChecks([]string{change})
			}
		}
	}
	return err
}

func (s *checkSubscriptions) watch(f proof.Fence, change string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recovering == nil {
		s.recovering = make(map[proof.Fence]map[string]struct{})
	}
	if s.recovering[f] == nil {
		s.recovering[f] = make(map[string]struct{})
	}
	s.recovering[f][change] = struct{}{}
}

func (s *checkSubscriptions) remove(f proof.Fence, change string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	receivers := s.recovering[f]
	_, present := receivers[change]
	delete(receivers, change)
	if len(receivers) == 0 {
		delete(s.recovering, f)
	}
	return present
}

func (h *ProofCoordinator) finishCheck(f proof.Fence) {
	s := &h.subscriptions
	s.mu.Lock()
	receivers := s.recovering[f]
	delete(s.recovering, f)
	s.mu.Unlock()
	if len(receivers) > 0 {
		ids := make([]string, 0, len(receivers))
		for id := range receivers {
			ids = append(ids, id)
		}
		h.WakeChecks(ids)
	}
}
