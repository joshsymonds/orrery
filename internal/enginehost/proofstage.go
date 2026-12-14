package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
)

// ProofStages keeps a missing lifecycle service explicitly unavailable.
type ProofStages struct{ proof.StageService }

// NewProofStages supplies the inactive default for either lifecycle runner.
func NewProofStages(service proof.StageService) ProofStages {
	if service == nil {
		service = proof.UnavailableStages{}
	}
	return ProofStages{StageService: service}
}

// ProofStageDriver adds judgment and scheduling to the host's lifecycle ports.
// Runs owns the same authenticated model, application service and ledger used on resume.
type ProofStageDriver struct {
	proof.StageService
	Runs      *ProofCoordinator
	Scheduler proof.Coordinator
	Reviewer  proof.WitnessReviewer
}

// StageInventory is assembled by trusted preparation from the effective declaration,
// plan slots and reviewed stage policy. Alternatives never come from the step.
type StageInventory struct {
	Binding proof.StageBinding
	Floor   kinds.SelectionFloor
	Members []StageMember
}

// StageMember describes one authorized receiver and measured execution.
type StageMember struct {
	Set                     proof.MemberSet
	Obligation, Expectation *proof.Record
	Prior                   []proof.RecordedObservation
	Supersedes              string
}

// StageOutcome separates pending execution from receiving verdicts.
type StageOutcome struct {
	Choice *v1.ProofRecord_Disposition
	Review *proof.Record
	Work   []proof.RunWork
	Gap    string
}

// DecideStage binds a model proposal to the host request and actor.
func (d ProofStageDriver) DecideStage(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	judgment proof.Judgment,
) (*proof.Record, error) {
	if key.Key() == "" || judgment.Request.GetActor() != auth.Access.Principal.ID || d.Runs == nil ||
		d.Runs.Services.Model == nil {
		return nil, proof.ErrForbidden
	}
	driver := runDriver{host: d.Runs, auth: auth}
	return driver.decide(ctx, judgment.Request, judgment.Citations...)
}

// ScheduleStage offers measured member sets to the run coordinator.
func (d ProofStageDriver) ScheduleStage(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	sets []proof.MemberSet,
) ([]proof.RunWork, error) {
	if d.Scheduler == nil && d.Runs != nil {
		d.Scheduler = d.Runs
	}
	if key.Key() == "" || d.Scheduler == nil {
		return nil, proof.ErrUnavailable
	}
	work, err := d.Scheduler.Offer(ctx, auth, sets)
	if err != nil {
		return work, fmt.Errorf("stage offer: %w", err)
	}
	return work, nil
}

// Drive selects across the full inventory before offering independent sets concurrently.
// A failed member cannot discard its siblings' records or force them to run again.
func (d ProofStageDriver) Drive(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	in StageInventory,
) ([]StageOutcome, error) {
	if key.Key() == "" || in.Binding.Stage != key.Stage || in.Binding.Gate != key.Gate ||
		len(in.Binding.Scope.Phases) == 0 ||
		len(in.Members) == 0 ||
		d.Runs == nil ||
		d.Runs.Ledger == nil ||
		auth.Access.Principal.ID == "" {
		return nil, proof.ErrInvalid
	}
	out := make([]StageOutcome, len(in.Members))
	errs := make([]error, len(out))
	var wg sync.WaitGroup
	for i, member := range in.Members {
		out[i], errs[i] = d.selectMember(ctx, auth, key, in, member)
	}
	for i, member := range in.Members {
		if errs[i] != nil || out[i].Choice.Action != string(kinds.ActRun) {
			continue
		}
		wg.Go(func() {
			authority := in.authority(auth, key, member, out[i].Choice)
			out[i].Work, errs[i] = d.ScheduleStage(ctx, authority, key, []proof.MemberSet{member.Set})
		})
	}
	wg.Wait()
	return out, errors.Join(errs...)
}

func (d ProofStageDriver) selectMember(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	in StageInventory,
	member StageMember,
) (StageOutcome, error) {
	var out StageOutcome
	receiver := member.Set.Inputs.Receiver
	ob := member.Obligation.GetObligation()
	ex := member.Set.Execution
	if err := member.validate(); err != nil {
		return out, err
	}
	driver := runDriver{host: d.Runs, auth: auth, work: proof.RunWork{Source: member.Set}}
	req := driver.record(member.Set.RequestID+"/select", "Choose evidence for "+key.Key(), receiver)
	sel := &v1.ProofRecord_Selection{
		ObligationIds: []string{member.Obligation.Id},
		ManifestIds:   []string{ex.ManifestId},
		Risks:         slices.Clone(member.Set.Inputs.Unknowns),
	}
	for _, other := range in.Members {
		sel.Requested = appendCoverage(sel.Requested, other.Obligation.GetId())
	}
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver:  receiver,
			Operation: &v1.ProofRecord_Request_Selection{Selection: sel},
		},
	}
	scope := in.Binding.Scope
	if !slices.Contains(scope.Phases, receiver.Phase) || (scope.AfterRelease || ob.AfterRelease) && !in.Floor.Released {
		out.Choice = &v1.ProofRecord_Disposition{
			ObligationId: member.Obligation.Id,
			Action:       string(proof.Inapplicable),
			State:        v1.ProofRecord_OUTCOME_NOT_APPLICABLE,
			Reason: fmt.Sprintf(
				"Approved stage %s gate %s phases %q after release=%t exclude phase %s released=%t",
				key.Stage,
				key.Gate,
				scope.Phases,
				scope.AfterRelease || ob.AfterRelease,
				receiver.Phase,
				in.Floor.Released,
			),
		}
	} else {
		d.choose(ctx, &driver, key, in.Floor, member, req, &out, scope.Fresh)
	}
	if err := ctx.Err(); err != nil {
		return out, fmt.Errorf("selection: %w", err)
	}
	return out, driver.fileSelection(ctx, member, req, out)
}

func appendCoverage(coverage *v1.ProofRecord_Coverage, id string) *v1.ProofRecord_Coverage {
	if coverage == nil {
		coverage = &v1.ProofRecord_Coverage{Kind: "obligations", Basis: "authorized stage inventory"}
	}
	coverage.Members = append(coverage.Members, id)
	return coverage
}

func (d ProofStageDriver) choose(
	ctx context.Context,
	driver *runDriver,
	key proof.StageKey,
	floor kinds.SelectionFloor,
	member StageMember,
	req *proof.Record,
	out *StageOutcome,
	fresh bool,
) {
	judgment := proof.Judgment{Request: req, Citations: []*proof.Record{member.Obligation, member.Expectation}}
	for _, prior := range member.Prior {
		judgment.Citations = append(judgment.Citations, prior.Observation)
	}
	answer, err := d.DecideStage(ctx, driver.auth, key, judgment)
	proposal := &proof.SelectionReturn{
		Decision: answer.GetDecision().GetSelection(),
		Batches:  []*v1.ProofRecord_Execution{member.Set.Execution},
	}
	settled := kinds.SettleProofSelection([]*proof.Record{member.Obligation}, floor, proposal)
	out.Choice = settled.Dispositions[0]
	out.Choice.Action = string(kinds.ActRun)
	out.Choice.State = v1.ProofRecord_OUTCOME_PENDING
	if err != nil {
		out.Gap = err.Error()
		out.Choice.Uncertainties = append(out.Choice.Uncertainties, out.Gap)
		return
	}
	choices := proposal.Decision.GetDispositions()
	if len(choices) != 1 || choices[0].GetObligationId() != member.Obligation.Id ||
		strings.TrimSpace(choices[0].Reason) == "" {
		out.Choice.Uncertainties = append(out.Choice.Uncertainties, "No unique explained choice")
		return
	}
	choice := choices[0]
	out.Choice.Coverage = proto.CloneOf(choice.Coverage)
	out.Choice.Uncertainties = slices.Clone(choice.Uncertainties)
	if choice.Action == string(kinds.ActRun) {
		out.Choice.Reason = choice.Reason
		return
	}
	out.Choice.Reason = "Keep due pending sufficient evidence. Proposed " + choice.Action + " because " + choice.Reason
	out.Choice.Uncertainties = append(out.Choice.Uncertainties, "Unverified "+choice.Action)
	if choice.Action != "reuse" || !reuseAllowed(driver.auth, floor, member, choice, fresh) ||
		len(answer.Uncertainties) > 0 {
		return
	}
	driver.tryReuse(ctx, member, choice, out)
}

func (driver *runDriver) tryReuse(
	ctx context.Context,
	member StageMember,
	choice *v1.ProofRecord_Disposition,
	out *StageOutcome,
) {
	for _, prior := range member.Prior {
		if prior.Observation.GetId() != choice.Coverage.Members[0] {
			continue
		}
		review, applyErr := driver.priorReview(ctx, member, prior)
		out.Review = review
		if applyErr != nil {
			out.Gap = applyErr.Error()
			return
		}
		pair := review.GetResult().GetReview()
		if cleanVerdict(pair.GetExecution()) && cleanVerdict(pair.GetAssertion()) && len(review.Uncertainties) == 0 {
			out.Choice = proto.CloneOf(choice)
			out.Choice.State = v1.ProofRecord_OUTCOME_PENDING
		}
		return
	}
}

func cleanVerdict(v *v1.ProofRecord_Verdict) bool {
	return v.GetOutcome() == proofIntact && len(v.Uncertainties) == 0
}

func reuseAllowed(
	authority proof.RunAuthority,
	floor kinds.SelectionFloor,
	member StageMember,
	choice *v1.ProofRecord_Disposition,
	fresh bool,
) bool {
	return !fresh && !authority.Fresh && !authority.Independent && !member.Obligation.GetObligation().Fresh &&
		!independentMember(
			floor,
			member,
		) && len(choice.Uncertainties) == 0 && len(choice.Coverage.GetGaps()) == 0 &&
		len(choice.Coverage.GetMembers()) == 1 && strings.TrimSpace(choice.Coverage.Basis) != ""
}

func (driver *runDriver) priorReview(
	ctx context.Context,
	member StageMember,
	prior proof.RecordedObservation,
) (*proof.Record, error) {
	attempt := prior.Attempt.GetAttempt()
	if len(attempt.GetConsumers()) == 0 || prior.Observation.GetObservation().GetIntegrity() != proofIntact ||
		prior.Observation.GetObservation().AttemptId != attempt.AttemptId || driver.host.Services.Application == nil {
		return nil, proof.ErrInvalid
	}
	owner := proof.Ownership{
		Receiver:    member.Set.Inputs.Receiver,
		Request:     driver.execution(member.Set),
		Obligation:  member.Obligation,
		Expectation: member.Expectation,
	}
	driver.work.Source.Inputs.Receiver = attempt.Consumers[0]
	req, err := driver.applicationRequest(owner, prior.Observation)
	if err != nil {
		return nil, err
	}
	applied, err := driver.apply(ctx, req)
	if err != nil {
		return nil, err
	}
	app := applied.GetResult().GetApplicability()
	if applied.GetState() != proofIntact || !proto.Equal(app.GetReceiver(), owner.Receiver) ||
		!slices.Equal(app.ObservationIds, []string{prior.Observation.Id}) {
		return nil, proof.ErrUnavailable
	}
	if reviewErr := driver.review(ctx, owner, prior.Observation, applied); reviewErr != nil {
		return nil, reviewErr
	}
	result, err := driver.host.Ledger.ProofDelivery(ctx, driver.auth, req.Scope.Change, applied.Id+"/review")
	if err != nil {
		return nil, fmt.Errorf("read receiving review: %w", err)
	}
	if !proto.Equal(result.GetResult().GetReview().GetReceiver(), owner.Receiver) {
		return nil, proof.ErrIntegrity
	}
	return result, driver.checkApplication(ctx, owner, applied.Id)
}

func (driver *runDriver) fileSelection(
	ctx context.Context,
	member StageMember,
	req *proof.Record,
	out StageOutcome,
) error {
	decision := proto.CloneOf(req)
	decision.Id += "/decision"
	decision.Reason = out.Choice.Reason
	if out.Gap != "" {
		decision.Uncertainties = []string{out.Gap}
	}
	selected := &v1.ProofRecord_Selected{Dispositions: []*v1.ProofRecord_Disposition{out.Choice}}
	if out.Choice.Action == string(kinds.ActRun) {
		selected.Batches = []*v1.ProofRecord_Execution{member.Set.Execution}
	}
	decision.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: req.Id,
			Operation: &v1.ProofRecord_Decision_Selection{
				Selection: &v1.ProofRecord_SelectionDecision{Dispositions: selected.Dispositions},
			},
		},
	}
	result := driver.result(decision)
	result.GetResult().Operation = &v1.ProofRecord_Result_Selection{Selection: selected}
	if member.Supersedes != "" {
		result.SupersedesIds = []string{member.Supersedes}
	}
	driver.host.writes.Lock()
	defer driver.host.writes.Unlock()
	event, err := driver.event(ctx, req, decision, result)
	if err != nil {
		return err
	}
	if _, err = driver.host.Ledger.AppendAuthorizedProofs(ctx, driver.auth.Access, event.Write); err != nil {
		return fmt.Errorf("file stage selection: %w", err)
	}
	return nil
}

func (member StageMember) validate() error {
	receiver, ex := member.Set.Inputs.Receiver, member.Set.Execution
	ob, exp := member.Obligation.GetObligation(), member.Expectation.GetExpectation()
	if _, err := proof.RunConsumerKey(
		receiver,
	); err != nil || ob == nil || exp == nil || !proto.Equal(receiver, ob.Consumer) ||
		!proto.Equal(receiver, exp.Consumer) {
		return proof.ErrForbidden
	}
	if !slices.Equal(ob.ExpectationIds, []string{member.Expectation.Id}) || member.Set.RequestID == "" ||
		ex.GetManifestId() == "" ||
		!slices.Contains(ex.Members, exp.Member) ||
		len(ex.Consumers) != 1 ||
		!proto.Equal(ex.Consumers[0], receiver) {
		return proof.ErrInvalid
	}
	return nil
}

func (in StageInventory) authority(
	authority proof.RunAuthority,
	key proof.StageKey,
	member StageMember,
	choice *v1.ProofRecord_Disposition,
) proof.RunAuthority {
	authority.Independent = authority.Independent || independentMember(in.Floor, member) ||
		len(choice.Uncertainties) > 0 ||
		len(choice.Coverage.GetGaps()) > 0
	authority.Fresh = authority.Fresh || authority.Independent || member.Obligation.GetObligation().Fresh ||
		in.Binding.Scope.Fresh
	if authority.Fresh {
		authority.FreshnessID = signalIdentity(authority.FreshnessID, key.Key(), member.Set.RequestID)
	}
	return authority
}

func independentMember(floor kinds.SelectionFloor, member StageMember) bool {
	id := member.Obligation.Id
	return slices.Contains(floor.Captures, id) || slices.Contains(floor.Independent, id) ||
		slices.Contains(floor.Unresolved, id) ||
		len(member.Set.Inputs.Unknowns) > 0
}

type stageWitnessStore struct {
	ledger ProofRunLedger
	access proof.Access
}

func (s stageWitnessStore) AppendProofs(ctx context.Context, write proof.Append) (proof.Receipt, error) {
	receipt, err := s.ledger.AppendAuthorizedProofs(ctx, s.access, write)
	if err != nil {
		return proof.Receipt{}, fmt.Errorf("authorized witness write: %w", err)
	}
	return receipt, nil
}

// ReviewWitnesses uses the collector's authenticated output and a separately
// configured reviewer. Both phases commit under the same receiving principal.
func (d ProofStageDriver) ReviewWitnesses(
	ctx context.Context,
	auth proof.RunAuthority,
	path string,
	write proof.Append,
	slots []proof.WitnessSlot,
) (proof.Assessment, error) {
	if d.Runs == nil || d.Runs.Ledger == nil || d.Reviewer == nil {
		return proof.Assessment{}, proof.ErrUnavailable
	}
	batch := proof.WitnessBatch{
		Write: write,
		Slots: slots,
		Judge: d.Reviewer,
		Store: stageWitnessStore{ledger: d.Runs.Ledger, access: auth.Access},
	}
	assessment, err := batch.ReviewStage(ctx, auth, path)
	if err != nil {
		return assessment, fmt.Errorf("review stage witnesses: %w", err)
	}
	return assessment, nil
}
