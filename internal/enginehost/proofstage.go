package enginehost

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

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

const fulfillmentStage = "fulfillment"

// ProofStageDriver adds judgment and scheduling to the host's lifecycle ports.
// Runs owns the same authenticated model, application service and ledger used on resume.
type ProofStageDriver struct {
	// Set on the RunBinding copy only, never on a deferred or resumed drive.
	immediate *RecipeInventory
	proof.StageService
	Inventory func() proof.StageDiscovery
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
	priorUnavailable        string
	primaryPhase            bool
	previousRevision        int64
	watchable               bool
	producer                proof.CheckProducer
	ready                   <-chan struct{}
	Set                     proof.MemberSet
	Obligation, Expectation *proof.Record
	Prior                   []proof.RecordedObservation
	Supersedes              string
}

// StageOutcome separates pending execution from receiving verdicts.
type StageOutcome struct {
	reviewErr     error
	waiting       bool
	Choice        *v1.ProofRecord_Disposition
	applicationID string
	Review        *proof.Record
	Work          []proof.RunWork
	Gap           string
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
	return driver.judge(
		ctx,
		proof.Judgment{Request: judgment.Request, Exclusion: judgment.Exclusion, Stage: key},
		judgment.Citations...)
}

// ScheduleStage offers measured member sets to the run coordinator.
func (d ProofStageDriver) ScheduleStage(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	sets []proof.MemberSet,
) ([]proof.RunWork, error) {
	if key.Key() == "" || d.Scheduler == nil && d.Runs == nil {
		return nil, proof.ErrUnavailable
	}
	auth.Access.Stage = key
	var work []proof.RunWork
	var err error
	if d.Scheduler != nil {
		work, err = d.Scheduler.Offer(ctx, auth, sets)
	} else {
		work, err = d.Runs.offer(ctx, auth, sets, d.immediate)
	}
	if err != nil {
		return work, fmt.Errorf("stage offer: %w", err)
	}
	return work, nil
}

// Drive offers durable run decisions while outstanding selections are judged.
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
	auth.Access.Stage = key
	out := make([]StageOutcome, len(in.Members))
	o := &offers{d: d, auth: auth, key: key, in: in, out: out, errs: make([]error, len(out))}
	o.review = d.Runs.reviewGroup(ctx, auth, key, in)
	pending := o.prepareSelections(ctx)
	o.decideSelections(ctx, pending)
	o.assessPriors(ctx)
	o.flush(ctx, true)
	// Nothing launches after the final flush. Release every member that never launched before waiting.
	o.review.seal()
	o.wg.Wait()
	o.review.wait()
	return out, errors.Join(o.errs...)
}

// offers schedules the physical runs of one Drive. Each offer runs concurrently and writes only the
// outcomes and errors of the members it carries. Drive's own goroutine owns everything else.
type offers struct {
	d        ProofStageDriver
	auth     proof.RunAuthority
	key      proof.StageKey
	in       StageInventory
	out      []StageOutcome
	errs     []error
	priors   map[string][]priorChoice // proposed reuse by retained observation
	batch    []int                    // clean runs filed in this Drive, not yet offered
	siblings []int                    // pending choices which could join a shared execution
	wg       sync.WaitGroup
	// review collects the release claims of this Drive's launches into one integrated review. Nil elsewhere.
	review *releaseGroup
}

// Read the entire inventory before deciding which rows could share.
// A saved reuse decision can require a model, so leave its review for later.
func (o *offers) readSelections(ctx context.Context) ([]pendingSelection, []pendingSelection) {
	var prepared, restored []pendingSelection
	for i, member := range o.in.Members {
		p, err := o.d.prepareSelection(ctx, o.auth, o.key, o.in, member, &o.out[i])
		if err != nil {
			o.errs[i] = err
			continue
		}
		p.index = i
		if p.saved {
			o.d.immediate = nil
		}
		if o.out[i].Choice != nil {
			if o.out[i].Choice.Action == selectionReuse {
				restored = append(restored, p)
				continue
			}
			o.errs[i] = o.d.commitSelection(ctx, o.key, p, &o.out[i])
			o.queue(i)
			continue
		}
		prepared = append(prepared, p)
		o.out[i].Choice = p.onlyExecution(o.in)
		// A measured exclusion cannot run. A peer can only wait or
		// request a separate sample. Neither can join a local group.
		if o.out[i].Choice == nil && !p.excluded && member.producer.Stage == "" &&
			o.in.batchable(o.key, i) && o.in.clean(o.auth, o.key, o.out, i) {
			o.siblings = append(o.siblings, i)
		}
	}
	return prepared, restored
}

// prepareSelections files immediate choices and returns those needing judgment.
func (o *offers) prepareSelections(ctx context.Context) []pendingSelection {
	prepared, restored := o.readSelections(ctx)
	var pending []pendingSelection
	for _, p := range prepared {
		i := p.index
		if o.out[i].Choice == nil {
			pending = append(pending, p)
			continue
		}
		o.errs[i] = o.d.commitSelection(ctx, o.key, p, &o.out[i])
		o.queue(i)
	}
	// Even a restored citation may need a model to finish its review.
	o.flush(ctx, false)
	o.d.immediate = nil
	for _, p := range restored {
		choice := o.out[p.index].Choice
		if p.driver.batchJudge(ctx) != nil {
			o.addPrior(choice.Coverage.Members[0], priorChoice{pendingSelection: p})
			continue
		}
		o.errs[p.index] = o.resumeReuse(ctx, p, &o.out[p.index])
	}
	return pending
}

func (o *offers) resumeReuse(ctx context.Context, p pendingSelection, out *StageOutcome) error {
	choice := out.Choice
	out.Choice = nil
	p.driver.tryReuse(ctx, p.member, choice, out)
	if out.Choice == nil {
		return fmt.Errorf(
			"resume %s from %s: %w",
			choice.ObligationId,
			choice.Coverage.Members[0],
			proof.ErrUnavailable,
		)
	}
	return o.d.commitSelection(ctx, o.key, p, out)
}

// queue holds a run filed in this Drive until compatible siblings in this inventory have been judged.
func (o *offers) queue(i int) {
	if o.errs[i] == nil && o.out[i].Choice.GetAction() == string(kinds.ActRun) {
		m := o.in.Members[i]
		if m.producer.Stage != "" && !o.in.authority(o.auth, o.key, m, o.out[i].Choice).Independent {
			o.out[i].waiting = true
			return
		}
		o.batch = append(o.batch, i)
	}
}

// flush offers the queued runs, grouped by shared execution. Drive calls it before any slow step,
// so independent runs proceed while their siblings wait on a reuse review or a model.
func (o *offers) flush(ctx context.Context, final bool) {
	groups := groupRuns(o.auth, o.key, o.in, o.out, o.batch)
	o.batch = nil
	for _, group := range groups {
		if !final && o.awaitingSibling(group) {
			o.batch = append(o.batch, group...)
			continue
		}
		slices.Sort(group)
		o.launch(ctx, group)
	}
}

// Wait only for compatible rows already in this inventory. Other recipes can start immediately.
func (o *offers) awaitingSibling(group []int) bool {
	i := group[0]
	if !o.in.clean(o.auth, o.key, o.out, i) || !o.in.batchable(o.key, i) {
		return false
	}
	for _, j := range o.siblings {
		if o.out[j].Choice != nil || o.errs[j] != nil {
			continue
		}
		if o.in.sharesGate(group, j) && o.in.disjoint(group, j) && o.in.shares(i, j) {
			return true
		}
	}
	return false
}

// launch schedules one execution for group, keeping only the members that still run.
func (o *offers) launch(ctx context.Context, group []int) {
	var live []int
	for _, i := range group {
		if o.errs[i] == nil && o.out[i].Choice.GetAction() == string(kinds.ActRun) {
			live = append(live, i)
		}
	}
	if len(live) == 0 {
		return
	}
	authority := o.in.authority(o.auth, o.key, o.in.Members[live[0]], o.out[live[0]].Choice)
	set := sharedSet(o.key, o.in, live)
	obligations := make([]string, len(live))
	for k, i := range live {
		obligations[k] = o.in.Members[i].Set.Inputs.Receiver.GetObligation()
	}
	scoped := o.review.scope(ctx, obligations)
	driver := o.d
	o.wg.Go(func() {
		// A launch that returns without reaching judgment must never hold its siblings' review.
		defer o.review.leave(obligations)
		work, err := driver.ScheduleStage(scoped, authority, o.key, []proof.MemberSet{set})
		for _, i := range live {
			o.out[i].Work = work
		}
		// One offer failed. Keep the work on every outcome but join the error only once.
		if err != nil {
			o.errs[live[0]] = fmt.Errorf("obligations %s: %w", strings.Join(obligations, ", "), err)
		}
	})
}

// groupRuns partitions idxs, clean runs newly filed by one Drive, into groups that may share one
// physical execution. A member joins a group only when it is clean, batchable, and its requested and measured
// manifests equal the group's, its members are disjoint from the group's, and it names the same gate as the group.
// Anything else is a group of one.
func groupRuns(
	auth proof.RunAuthority,
	key proof.StageKey,
	in StageInventory,
	out []StageOutcome,
	idxs []int,
) [][]int {
	var singles, shared [][]int
	for _, i := range idxs {
		if !in.clean(auth, key, out, i) || !in.batchable(key, i) {
			singles = append(singles, []int{i})
			continue
		}
		placed := false
		for g := range shared {
			if in.shares(shared[g][0], i) && in.disjoint(shared[g], i) && in.sharesGate(shared[g], i) {
				shared[g] = append(shared[g], i)
				placed = true
				break
			}
		}
		if !placed {
			shared = append(shared, []int{i})
		}
	}
	return append(singles, shared...)
}

// clean reports whether member i may join a shared execution. Its authority must be the
// caller's own, so it may not be independent or fresh, and its inputs must be fully measured.
func (in StageInventory) clean(auth proof.RunAuthority, key proof.StageKey, out []StageOutcome, i int) bool {
	member := in.Members[i]
	authority := in.authority(auth, key, member, out[i].Choice)
	inputs := member.Set.Inputs
	return !authority.Independent && !authority.Fresh && len(inputs.Unknowns) == 0 &&
		inputs.Actual.GetDigest() != "" && member.Set.Execution.GetGeneration() == 1
}

// shares reports whether members i and j read the same requested and measured manifest.
func (in StageInventory) shares(i, j int) bool {
	a, b := in.Members[i].Set.Inputs, in.Members[j].Set.Inputs
	return proto.Equal(a.Requested, b.Requested) && proto.Equal(a.Actual, b.Actual)
}

// disjoint reports whether no witness of member j already executes in group.
func (in StageInventory) disjoint(group []int, j int) bool {
	for _, i := range group {
		for _, name := range in.Members[j].Set.Execution.GetMembers() {
			if slices.Contains(in.Members[i].Set.Execution.GetMembers(), name) {
				return false
			}
		}
	}
	return true
}

// batchable reports whether member i may share an execution at all. A candidate must name one member and one consumer,
// and its consumer's task identity must fit the stage: a task gate's consumer carries a task, and any other stage's
// consumer carries none. Anything else keeps its own singleton execution.
func (in StageInventory) batchable(key proof.StageKey, i int) bool {
	ex := in.Members[i].Set.Execution
	return len(ex.GetMembers()) == 1 && len(ex.GetConsumers()) == 1 &&
		(ex.GetConsumers()[0].GetTask() != "") == (key.Stage == TaskGate)
}

// sharesGate reports whether member j names the same gate as every member of group, with an obligation distinct from
// theirs. The gate is the task gate, or for a plain stage the stage invocation's requirement and phase. It mirrors the
// store's rule for one grouped execution, so the store accepts it.
func (in StageInventory) sharesGate(group []int, j int) bool {
	b := in.Members[j].Set.Execution.GetConsumers()[0]
	for _, i := range group {
		a := in.Members[i].Set.Execution.GetConsumers()[0]
		if !sameGateConsumer(a, b) || a.GetObligation() == b.GetObligation() {
			return false
		}
	}
	return true
}

// sameGateConsumer reports whether two consumers name one task gate: the same task, try, version, requirement and phase.
func sameGateConsumer(a, b *v1.ProofRecord_Consumer) bool {
	return a.GetTask() == b.GetTask() && a.GetTaskVersion() == b.GetTaskVersion() &&
		a.GetTaskTry() == b.GetTaskTry() && a.GetRequirement() == b.GetRequirement() &&
		a.GetPhase() == b.GetPhase()
}

// sharedSet merges the executions of idxs into one set over the first member's manifest record.
// Every member is still per-consumer in its selection record. A group of one keeps its own set.
func sharedSet(key proof.StageKey, in StageInventory, idxs []int) proof.MemberSet {
	first := in.Members[idxs[0]].Set
	if len(idxs) == 1 {
		return first
	}
	ex := &v1.ProofRecord_Execution{
		ManifestId: first.Execution.ManifestId,
		Generation: first.Execution.Generation,
	}
	ids := make([]string, 0, len(idxs))
	for _, i := range idxs {
		set := in.Members[i].Set
		ex.Members = append(ex.Members, set.Execution.Members...)
		ex.Consumers = append(ex.Consumers, set.Execution.Consumers...)
		ids = append(ids, set.RequestID)
	}
	return proof.MemberSet{
		RequestID: key.Key() + "/group/" + strings.Join(ids, "+"),
		Inputs:    first.Inputs,
		Execution: ex,
	}
}

// A run cannot satisfy an excluded reader. Give the same verifier one
// focused reassessment of the unresolved rows together, preserving each
// row's reason and doubts. Never file or offer an unsettled exclusion.
func (o *offers) decideSelections(ctx context.Context, pending []pendingSelection) {
	flush := func() { o.flush(ctx, false) }
	var reassess []pendingSelection
	o.d.decidePending(ctx, o.key, pending, flush, func(p pendingSelection, answer *proof.Record, err error) {
		if err == nil && o.collectPrior(ctx, p, answer) {
			return
		}
		i := p.index
		out := &o.out[i]
		o.d.choose(ctx, &p.driver, o.in.Floor, p.member, answer, err, out, o.in.Binding.Scope.Fresh, p.excluded)
		if p.excluded && out.Choice.GetAction() == string(kinds.ActRun) {
			reassess = append(reassess, focusExclusion(p, answer, out))
			*out = StageOutcome{}
			return
		}
		o.errs[i] = o.d.commitSelection(ctx, o.key, p, out)
		o.queue(i)
	})
	o.d.decidePending(ctx, o.key, reassess, flush, func(p pendingSelection, answer *proof.Record, err error) {
		o.errs[p.index] = o.d.applySelection(ctx, o.key, o.in, p, answer, err, &o.out[p.index])
	})
}

// applySelection settles a prior review or a focused reader reassessment.
func (d ProofStageDriver) applySelection(
	ctx context.Context,
	key proof.StageKey,
	in StageInventory,
	p pendingSelection,
	answer *proof.Record,
	err error,
	out *StageOutcome,
) error {
	d.choose(ctx, &p.driver, in.Floor, p.member, answer, err, out, in.Binding.Scope.Fresh, p.excluded)
	if p.excluded && out.Choice.GetAction() == string(kinds.ActRun) {
		out.Choice = nil
		out.Gap = unsettledExclusion(p.member, answer, err)
		return fmt.Errorf(
			"reader exclusion of %s unsettled: %s. Nothing was scheduled or credited. Resolve the named uncertainty or re-measure, then run the stage again to reassess: %w",
			p.member.Expectation.GetExpectation().GetMember(),
			out.Gap,
			proof.ErrOutstanding,
		)
	}
	return d.commitSelection(ctx, key, p, out)
}

// exclusionProposal returns the one disposition the answer makes for member, when
// that disposition chooses inapplicable.
func exclusionProposal(member StageMember, answer *proof.Record) *v1.ProofRecord_Disposition {
	choices := answer.GetDecision().GetSelection().GetDispositions()
	if len(choices) != 1 || choices[0].GetObligationId() != member.Obligation.Id ||
		choices[0].GetAction() != string(proof.Inapplicable) {
		return nil
	}
	return choices[0]
}

func focusExclusion(p pendingSelection, first *proof.Record, out *StageOutcome) pendingSelection {
	req := proto.CloneOf(p.judgment.Request)
	focus := "Focused reassessment: the first answer did not settle this exclusion"
	if reason := out.Choice.GetReason(); reason != "" {
		focus += ": " + reason
	}
	doubt := slices.Concat(
		first.GetUncertainties(),
		out.Choice.GetUncertainties(),
		out.Choice.GetCoverage().GetGaps(),
	)
	slices.Sort(doubt)
	doubt = slices.Compact(doubt)
	if len(doubt) > 0 {
		focus += ". Doubts: " + strings.Join(doubt, "; ")
	}
	focus += ". Choose inapplicable only if the measured manifest establishes this exact exclusion with no remaining uncertainty. Otherwise explain what evidence is missing."
	req.Reason += ". " + focus
	p.judgment.Request = req
	p.focused = true
	return p
}

func unsettledExclusion(member StageMember, answer *proof.Record, err error) string {
	if err != nil {
		return "reassessment failed: " + err.Error()
	}
	choice := exclusionProposal(member, answer)
	if choice == nil {
		return "reassessment did not choose inapplicable"
	}
	return "reassessment left uncertainty: " + strings.Join(
		slices.Concat(answer.GetUncertainties(), choice.GetUncertainties()), "; ",
	)
}

const selectionReuse = "reuse"

type pendingSelection struct {
	index                    int
	driver                   runDriver
	member                   StageMember
	judgment                 proof.Judgment
	excluded, saved, focused bool
}

type selectionModel interface {
	DecideSelections(context.Context, []proof.Judgment) ([]*proof.Record, error)
}

// decidePending judges all selections and applies each outcome. flush is called before any
// slow step, so runs already filed are offered while their siblings wait on a model or review.
func (d ProofStageDriver) decidePending(
	ctx context.Context,
	key proof.StageKey,
	pending []pendingSelection,
	flush func(),
	apply func(pendingSelection, *proof.Record, error),
) {
	if len(pending) == 0 {
		return
	}
	if model, ok := d.Runs.Services.Model.(selectionModel); ok && len(pending) > 1 {
		flush()
		d.decideBatch(ctx, model, pending, flush, apply)
		return
	}
	for _, p := range pending {
		flush()
		answer, err := d.DecideStage(ctx, p.driver.auth, key, p.judgment)
		apply(p, answer, err)
	}
}

// decideBatch judges the pending selections in one model call. Independent runs are applied
// and flushed before any slow step: a reuse review or an exclusion reassessment.
func (d ProofStageDriver) decideBatch(
	ctx context.Context,
	model selectionModel,
	pending []pendingSelection,
	flush func(),
	apply func(pendingSelection, *proof.Record, error),
) {
	js := make([]proof.Judgment, len(pending))
	for i, p := range pending {
		js[i] = p.judgment
		if p.focused {
			// Batched prompts use the index instead of the full request.
			// Carry this row's earlier reasoning and doubts with it.
			js[i].Request = proto.CloneOf(p.judgment.Request)
			sel := js[i].Request.GetRequest().GetSelection()
			sel.Risks = append(sel.Risks, js[i].Request.Reason)
		}
	}
	answers, err := model.DecideSelections(ctx, js)
	settle := func(i int) {
		switch {
		case err != nil:
			apply(pending[i], nil, err)
		case i >= len(answers) || !validSelection(js[i].Request, answers[i]):
			apply(pending[i], nil, proof.ErrInvalid)
		default:
			apply(pending[i], answers[i], nil)
		}
	}
	var slow []int
	for i, p := range pending {
		if p.excluded || reusing(p, err, answers, i) {
			slow = append(slow, i)
			continue
		}
		settle(i)
	}
	flush()
	for _, i := range slow {
		settle(i)
	}
}

func (p *pendingSelection) citesPrior(c *v1.ProofRecord_Disposition) bool {
	ids := c.GetCoverage().GetMembers()
	return c.GetAction() == selectionReuse && len(ids) == 1 &&
		slices.ContainsFunc(p.member.Prior, func(prior proof.RecordedObservation) bool {
			return prior.Observation.GetId() == ids[0]
		})
}

// reusing reports whether answers[i] settles its selection by reuse, which needs a review.
func reusing(p pendingSelection, err error, answers []*proof.Record, i int) bool {
	if err != nil || i >= len(answers) {
		return false
	}
	choices := answers[i].GetDecision().GetSelection().GetDispositions()
	return len(choices) == 1 && p.citesPrior(choices[0])
}

func validSelection(req, answer *proof.Record) bool {
	return answer.GetDecision().GetRequestRecordId() == req.Id && answer.RequestId == req.RequestId &&
		answer.Actor == req.Actor &&
		proto.Equal(answer.Scope, req.Scope) &&
		answer.Reason != "" &&
		len(answer.SupersedesIds) == 0
}

func (d ProofStageDriver) prepareSelection(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	in StageInventory,
	member StageMember,
	out *StageOutcome,
) (pendingSelection, error) {
	if err := member.validate(); err != nil {
		return pendingSelection{}, err
	}
	id, focus := member.selectionID()
	p := d.selection(auth, key, in, member, id, focus, out)
	return d.restoreSelection(ctx, auth, key, in, p, out)
}

// selection judges member's evidence under request id. focus is appended to its reason.
func (d ProofStageDriver) selection(
	auth proof.RunAuthority,
	key proof.StageKey,
	in StageInventory,
	member StageMember,
	id, focus string,
	out *StageOutcome,
) pendingSelection {
	receiver := member.Set.Inputs.Receiver
	ob := member.Obligation.GetObligation()
	ex := member.Set.Execution
	driver := runDriver{host: d.Runs, auth: auth, work: proof.RunWork{Source: member.Set}}
	req := driver.record(id, "Choose evidence for "+key.Key()+focus, receiver)
	sel := &v1.ProofRecord_Selection{
		ObligationIds: []string{member.Obligation.Id},
		ManifestIds:   []string{ex.ManifestId},
		Risks:         slices.Clone(member.Set.Inputs.Unknowns),
	}
	if member.priorUnavailable != "" {
		sel.Risks = append(sel.Risks, member.priorUnavailable)
	}
	if member.producer.Stage != "" {
		sel.Risks = append(sel.Risks, focus)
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
	var exclusion string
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
	} else if readerExcluded(auth, in, member) {
		exclusion = exclusionReason(key, member)
		req.Reason += ". " + exclusion
		sel.Risks = nil
	}
	// Offer only citations this receiver could actually send to review.
	// A history entry or another row's observation is never an alternative.
	if exclusion != "" || !canReuse(auth, in.Floor, member, scope.Fresh) {
		member.Prior = nil
	} else {
		member.Prior = slices.DeleteFunc(slices.Clone(member.Prior), func(prior proof.RecordedObservation) bool {
			return prior.Observation.GetId() == "" || priorConsumer(prior, receiver) == nil
		})
	}
	j := proof.Judgment{
		Stage:     key,
		Request:   req,
		Exclusion: exclusion,
		Citations: []*proof.Record{member.Obligation, member.Expectation},
	}
	for _, prior := range member.Prior {
		j.Citations = append(j.Citations, prior.Observation)
	}
	return pendingSelection{driver: driver, member: member, judgment: j, excluded: exclusion != ""}
}

const pendingClaimReason = "This take_main precedes"

func exclusionReason(key proof.StageKey, member StageMember) string {
	name := member.Expectation.GetExpectation().Member
	if key.PendingClaim(member.Set.Inputs.Actual, member.Set.Inputs.Receiver, name) {
		return pendingClaimReason + " the first composed task. The project measured the final selector, but the frozen task inventory contains no contribution. Judge whether this claim is inapplicable to this sync alone. Explain the evidence and any uncertainty. No final claim is discharged."
	}
	return "Reviewed discovery excludes " + name + ". Choose inapplicable only if the measured manifest establishes this exact exclusion. Explain why."
}

// restoreSelection reads what is already saved for p's request. A saved run for a
// reader the manifest excludes is never restored as a run. It is reassessed instead.
func (d ProofStageDriver) restoreSelection(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	in StageInventory,
	p pendingSelection,
	out *StageOutcome,
) (pendingSelection, error) {
	result, saved, err := d.savedSelection(ctx, auth, p.judgment.Request)
	// A producer may retire while the receiving review is interrupted.
	// Reassess only a saved citation that has actually disappeared. Follow
	// the durable selections again on restart, even across repeated losses.
	for err == nil && saved && (key.Stage == fulfillmentStage || key.Stage == TaskGate) && p.lostCitation(result) {
		id := p.member.Set.RequestID + "/reassess/" + signalIdentity(result.Id)
		p = d.selection(
			auth,
			key,
			in,
			p.member,
			id,
			". The observation selected earlier is no longer available for this claim. Choose from current evidence.",
			out,
		)
		result, saved, err = d.savedSelection(ctx, auth, p.judgment.Request)
	}
	if !saved || err != nil {
		return p, err
	}
	p.saved = true
	if p.excluded && savedRun(result) {
		return d.reassessRun(ctx, auth, key, in, p, result, out)
	}
	err = p.restore(in, result, out)
	return p, err
}

func (p *pendingSelection) lostCitation(result *proof.Record) bool {
	if !p.matches(result) {
		return false
	}
	c := result.GetResult().GetSelection().GetDispositions()[0]
	if c.GetAction() != selectionReuse || len(c.GetCoverage().GetMembers()) != 1 {
		return false
	}
	return !slices.ContainsFunc(p.member.Prior, func(prior proof.RecordedObservation) bool {
		return prior.Observation.GetId() == c.Coverage.Members[0]
	})
}

func (d ProofStageDriver) savedSelection(
	ctx context.Context,
	auth proof.RunAuthority,
	req *proof.Record,
) (*proof.Record, bool, error) {
	result, err := d.Runs.Ledger.ProofDelivery(ctx, auth, req.Scope.Change, req.Id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && result == nil {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read saved selection: %w", err)
	}
	return result, true, nil
}

func savedRun(result *proof.Record) bool {
	choices := result.GetResult().GetSelection().GetDispositions()
	return len(choices) == 1 && choices[0].GetAction() == string(kinds.ActRun)
}

// reassessRun issues a fresh focused selection for an excluded reader whose saved
// selection chose run. The new request ID derives from the saved one, which stays as
// it was. The saved doubts travel with it, and a decision already saved under the new
// ID is restored, so a replay does not judge again.
func (d ProofStageDriver) reassessRun(
	ctx context.Context,
	auth proof.RunAuthority,
	key proof.StageKey,
	in StageInventory,
	old pendingSelection,
	saved *proof.Record,
	out *StageOutcome,
) (pendingSelection, error) {
	if !old.matches(saved) {
		return old, proof.ErrStale
	}
	prior := saved.GetResult().GetSelection().GetDispositions()[0]
	focus := ". Focused reassessment of saved selection " + old.judgment.Request.Id +
		": it chose run for a reader the manifest excludes, with reason \"" + prior.GetReason() + "\""
	doubt := slices.Clone(saved.GetUncertainties())
	for _, u := range prior.GetUncertainties() {
		if !slices.Contains(doubt, u) {
			doubt = append(doubt, u)
		}
	}
	if len(doubt) > 0 {
		focus += ", doubts: " + strings.Join(doubt, "; ")
	}
	next := d.selection(auth, key, in, old.member, old.judgment.Request.Id+"/exclusion", focus, out)
	next.focused = true
	result, found, err := d.savedSelection(ctx, auth, next.judgment.Request)
	if !found || err != nil {
		return next, err
	}
	if savedRun(result) {
		// A run is never restored for an excluded reader, even one saved under the new ID.
		return next, proof.ErrStale
	}
	next.saved = true
	err = next.restore(in, result, out)
	return next, err
}

func (p *pendingSelection) matches(result *proof.Record) bool {
	req := p.judgment.Request
	return result.Id == req.Id+"/decision/result" && result.RequestId == req.Id && result.Actor == req.Actor &&
		proto.Equal(req.Scope, result.Scope) &&
		len(result.GetResult().GetSelection().GetDispositions()) == 1
}

func (p *pendingSelection) restore(
	in StageInventory,
	result *proof.Record,
	out *StageOutcome,
) error {
	selected := result.GetResult().GetSelection()
	if !p.matches(result) {
		return proof.ErrStale
	}
	c := selected.Dispositions[0]
	if c.GetObligationId() != p.member.Obligation.Id || c.Reason == "" {
		return proof.ErrStale
	}
	switch c.Action {
	case string(kinds.ActRun):
		if out.Choice != nil || len(selected.Batches) != 1 ||
			!proto.Equal(selected.Batches[0], p.member.Set.Execution) {
			return proof.ErrStale
		}
	case string(proof.Inapplicable):
		if !p.excluded && !proto.Equal(c, out.Choice) {
			return proof.ErrStale
		}
	case selectionReuse:
		if out.Choice != nil || !reuseAllowed(p.driver.auth, in.Floor, p.member, c, in.Binding.Scope.Fresh) {
			return proof.ErrStale
		}
	default:
		return proof.ErrStale
	}
	out.Choice = proto.CloneOf(c)
	out.Gap = strings.Join(result.Uncertainties, ", ")
	return nil
}

func (d ProofStageDriver) commitSelection(
	ctx context.Context,
	key proof.StageKey,
	p pendingSelection,
	out *StageOutcome,
) error {
	driver, member, req := p.driver, p.member, p.judgment.Request
	receiver, auth := member.Set.Inputs.Receiver, driver.auth
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("selection: %w", err)
	}
	if !p.saved {
		if err := driver.fileSelection(ctx, member, req, *out); err != nil {
			return err
		}
	}
	// A saved selection grants no credit. Recovery can finish the missing
	// review without asking for a selection or offering another command.
	if out.reviewErr != nil {
		return out.reviewErr
	}
	if out.Choice.Action == selectionReuse && out.applicationID != "" && d.StageService != nil {
		r := out.Review
		progress := proof.StageProgress{
			Key:           key,
			Obligation:    receiver.Obligation,
			Disposition:   proof.Settled,
			Revision:      member.previousRevision + 1,
			RequestID:     r.RequestId,
			DecisionID:    r.GetResult().DecisionId,
			ApplicationID: out.applicationID,
			VerdictID:     r.Id,
			Explanation:   r.Reason,
		}
		if err := d.CompleteStage(ctx, auth, progress); err != nil {
			return fmt.Errorf("file reviewed prior: %w", err)
		}
	}
	if p.excluded && out.Choice.Action == string(proof.Inapplicable) {
		if d.StageService == nil {
			return proof.ErrUnavailable
		}
		progress := proof.StageProgress{
			Key:         key,
			Obligation:  receiver.Obligation,
			Revision:    member.previousRevision + 1,
			Disposition: proof.Inapplicable,
			Explanation: out.Choice.Reason,
			RequestID:   req.Id,
			DecisionID:  req.Id + "/decision",
		}
		if err := d.CompleteStage(ctx, auth, progress); err != nil {
			return fmt.Errorf("file reader exclusion: %w", err)
		}
	}
	return nil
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
	floor kinds.SelectionFloor,
	member StageMember,
	answer *proof.Record,
	err error,
	out *StageOutcome,
	fresh, excluded bool,
) {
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
	switch choice.Action {
	case string(kinds.ActRun), selectionReuse:
		out.Choice.SeparateSample = choice.SeparateSample
	}
	out.Choice.Coverage = proto.CloneOf(choice.Coverage)
	out.Choice.Uncertainties = slices.Clone(choice.Uncertainties)
	if choice.Action == string(proof.Inapplicable) && excluded &&
		len(answer.Uncertainties) == 0 && len(choice.Uncertainties) == 0 && len(choice.Coverage.GetGaps()) == 0 {
		out.Choice.Action = choice.Action
		out.Choice.Reason = choice.Reason
		out.Choice.State = v1.ProofRecord_OUTCOME_NOT_APPLICABLE
		return
	}
	if choice.Action == string(kinds.ActRun) {
		out.Choice.Reason = choice.Reason
		return
	}
	out.Choice.Reason = "Keep due pending sufficient evidence. Proposed " + choice.Action + " because " + choice.Reason
	out.Choice.Uncertainties = append(out.Choice.Uncertainties, "Unverified "+choice.Action)
	if choice.Action != selectionReuse || !reuseAllowed(driver.auth, floor, member, choice, fresh) ||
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
		review, applyErr := driver.priorReview(ctx, member, prior, out)
		out.Review = review
		if out.reviewErr != nil {
			out.Choice = proto.CloneOf(choice)
			out.Choice.State = v1.ProofRecord_OUTCOME_PENDING
			return
		}
		if applyErr != nil {
			out.Gap = applyErr.Error()
			return
		}
		pair := review.GetResult().GetReview()
		// A completed check can disprove a different claim. Preserve that
		// verdict instead of automatically repeating the same measurement.
		assertion := pair.GetAssertion()
		decided := cleanVerdict(assertion) ||
			(assertion.GetOutcome() == v1.ProofRecord_OUTCOME_FAILED && len(assertion.Uncertainties) == 0)
		if cleanVerdict(pair.GetExecution()) && decided && len(review.Uncertainties) == 0 {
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
	return canReuse(authority, floor, member, fresh) && !choice.GetSeparateSample() && len(choice.Uncertainties) == 0 &&
		len(choice.Coverage.GetGaps()) == 0 &&
		len(choice.Coverage.GetMembers()) == 1 &&
		strings.TrimSpace(choice.Coverage.Basis) != ""
}

func canReuse(auth proof.RunAuthority, floor kinds.SelectionFloor, member StageMember, fresh bool) bool {
	return !fresh && !auth.Fresh && auth.FreshnessID == "" && !auth.Independent &&
		!member.Obligation.GetObligation().Fresh && !independentMember(floor, member)
}

func priorConsumer(prior proof.RecordedObservation, receiver *v1.ProofRecord_Consumer) *v1.ProofRecord_Consumer {
	attempt, obs := prior.Attempt.GetAttempt(), prior.Observation.GetObservation()
	if obs.GetIntegrity() != proofIntact || obs.AttemptId != attempt.GetAttemptId() {
		return nil
	}
	for _, c := range attempt.GetConsumers() {
		if c.GetObligation() == receiver.Obligation && c.GetExpectation() == receiver.Expectation {
			return c
		}
	}
	return nil
}

func (driver *runDriver) priorReview(
	ctx context.Context,
	member StageMember,
	prior proof.RecordedObservation,
	out *StageOutcome,
) (*proof.Record, error) {
	owner := proof.Ownership{
		Receiver:    member.Set.Inputs.Receiver,
		Request:     driver.execution(member.Set),
		Obligation:  member.Obligation,
		Expectation: member.Expectation,
	}
	source := priorConsumer(prior, owner.Receiver)
	if source == nil || driver.host.Services.Application == nil {
		return nil, proof.ErrInvalid
	}
	driver.work.Source.Inputs.Receiver = source
	req, err := driver.applicationRequest(owner, prior.Observation)
	if err != nil {
		return nil, err
	}
	applied, assessed, err := driver.assess(ctx, owner, req)
	if err != nil {
		return nil, err
	}
	app := applied.GetResult().GetApplicability()
	if applied.GetState() != proofIntact || !proto.Equal(app.GetReceiver(), owner.Receiver) ||
		!slices.Equal(app.ObservationIds, []string{prior.Observation.Id}) {
		return nil, proof.ErrUnavailable
	}
	if reviewErr := driver.review(ctx, owner, prior.Observation, applied, assessed); reviewErr != nil {
		if driver.auth.Access.Stage.Stage == fulfillmentStage {
			out.reviewErr = reviewErr
		}
		return nil, reviewErr
	}
	result, err := driver.host.Ledger.ProofDelivery(ctx, driver.auth, req.Scope.Change, applied.Id+"/review")
	if err != nil {
		return nil, fmt.Errorf("read receiving review: %w", err)
	}
	if !proto.Equal(result.GetResult().GetReview().GetReceiver(), owner.Receiver) {
		return nil, proof.ErrIntegrity
	}
	out.applicationID = applied.Id
	// A fresh joint judgment already checked live inputs on both sides
	// of the model call. A stored application still needs a live check.
	if assessed != nil {
		return result, nil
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
	defer driver.host.lockChange(req.Scope.Change)()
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
		choice.GetSeparateSample() || len(choice.GetUncertainties()) > 0 && choice.SeparateSample == nil ||
		len(choice.GetCoverage().GetGaps()) > 0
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

func readerExcluded(auth proof.RunAuthority, in StageInventory, member StageMember) bool {
	ob := member.Obligation.GetObligation()
	inputs := member.Set.Inputs
	id := member.Obligation.Id
	return !auth.Independent && !auth.Fresh && !in.Binding.Scope.Always && !in.Binding.Scope.Fresh &&
		!ob.Always && !ob.Fresh && !ob.AfterRelease && !slices.Contains(in.Floor.Captures, id) &&
		!slices.Contains(in.Floor.Unresolved, id) && !slices.Contains(in.Floor.Independent, id) &&
		slices.Equal(inputs.Unknowns, inputs.Actual.GetCoverage().GetGaps()) &&
		auth.Access.Stage.ExcludesReader(
			inputs.Actual,
			inputs.Receiver,
			member.Expectation.GetExpectation().Member,
		)
}

// The daemon resumes attached attempts before driving new selections. A saved
// selection without an attachment can still be grouped after a restart.
func (d ProofStageDriver) attachedObligations(ctx context.Context, auth proof.RunAuthority) ([]string, error) {
	ledger, ok := d.Runs.Ledger.(interface {
		AttachedStageObligations(context.Context, proof.StageKey, string) ([]string, error)
	})
	if !ok {
		return nil, nil
	}
	ids, err := ledger.AttachedStageObligations(ctx, auth.Access.Stage, auth.Isolation)
	if err != nil {
		return nil, fmt.Errorf("attached stage obligations: %w", err)
	}
	return ids, nil
}

// RunBinding derives the complete receiving inventory from the immutable declaration.
func (d ProofStageDriver) RunBinding(
	ctx context.Context,
	auth proof.RunAuthority,
	spec proof.ActivationSpec,
	binding proof.StageBinding,
	pin proof.Pin,
	claim string,
	due []string,
	rows []proof.StageProgress,
) error {
	// Only a direct drive can use this inventory for its immediate reservation.
	// prepareSelections drops it before waiting, restoring or asking a model.
	discovery := d.NewInventory().StageDiscovery
	d.immediate = nil
	if inv, ok := discovery.(*RecipeInventory); ok {
		d.immediate = inv
	}
	run, err := d.PrepareBinding(ctx, auth, spec, binding, pin, claim, due, rows, discovery)
	if err != nil {
		return err
	}
	return run(rows)
}

// DiscoveryPass can also remeasure a stored manifest for its authenticated stage.
type DiscoveryPass struct{ proof.StageDiscovery }

// Resolve keeps the current receiver on every shared discovery.
func (pass DiscoveryPass) Resolve(
	ctx context.Context, auth proof.RunAuthority, in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	resolved, err := pass.DiscoverStage(ctx, auth, auth.Access.Stage, in)
	if err != nil {
		return resolved, fmt.Errorf("stage discovery: %w", err)
	}
	return resolved, nil
}

// NewInventory starts a serial discovery pass. Drop it before waiting for
// execution or judgment so a later pass measures mutable inputs again.
func (d ProofStageDriver) NewInventory() DiscoveryPass {
	if d.Inventory != nil {
		return DiscoveryPass{d.Inventory()}
	}
	return DiscoveryPass{d.StageService}
}

// PrepareBinding records each receiver separately. Fulfillment can discover
// matching recipes for all claims before starting the first verifier.
// Pass the latest inspected progress to the returned function so it can
// consider observations that settled after discovery.
func (d ProofStageDriver) PrepareBinding(
	ctx context.Context,
	auth proof.RunAuthority,
	spec proof.ActivationSpec,
	binding proof.StageBinding,
	pin proof.Pin,
	claim string,
	due []string,
	rows []proof.StageProgress,
	discovery proof.StageDiscovery,
) (func([]proof.StageProgress) error, error) {
	key := auth.Access.Stage
	if !matchesBinding(key, spec, binding, pin) {
		return nil, proof.ErrStale
	}
	revision := func(r proof.AgreementRevision) *v1.ProofRecord_Agreement {
		return &v1.ProofRecord_Agreement{Contract: r.Contract, Version: r.Version, Plan: r.Plan}
	}
	scope := &v1.ProofRecord_Scope{
		Original:         revision(spec.Original),
		Effective:        revision(spec.Effective),
		Authorized:       revision(spec.Authorized),
		Change:           spec.Change,
		Repository:       spec.Repository,
		Target:           spec.TargetRef,
		Base:             spec.AgreementBase,
		Candidate:        spec.Candidate,
		Design:           spec.Design,
		DeliverySnapshot: spec.Snapshot,
	}
	driver := runDriver{host: d.Runs, auth: auth}
	declaration, err := stageDeclaration(pin)
	if err != nil {
		return nil, err
	}
	attached, err := d.attachedObligations(ctx, auth)
	if err != nil {
		return nil, err
	}
	inventory := StageInventory{Binding: binding}
	inventory.Floor.Released = releasedBinding(binding, spec)
	var pending []error
	if discovery == nil {
		discovery = d.NewInventory()
	}
	started := time.Now()
	for _, ob := range pin.Effective.Obligations {
		phase := slices.IndexFunc(
			ob.Scope.Phases,
			func(v string) bool { return slices.Contains(binding.Scope.Phases, v) },
		)
		if phase < 0 || !bindingDue(due, ob.ID) || slices.Contains(attached, ob.ID) {
			continue
		}
		if slices.ContainsFunc(
			rows,
			func(row proof.StageProgress) bool { return row.Key == key && row.Obligation == ob.ID && row.Resolved() },
		) {
			continue
		}
		m, memberErr := d.prepareMember(
			ctx,
			discovery,
			&driver,
			spec,
			scope,
			pin,
			ob,
			ob.Scope.Phases[phase],
			claim,
			declaration,
		)
		if memberErr != nil {
			pending = append(pending, fmt.Errorf("%s: %w", ob.ID, memberErr))
			continue
		}
		m.primaryPhase = phase == 0
		m.previousRevision = reopenedCheckRevision(rows, key, ob.ID)
		inventory.Members = append(inventory.Members, m)
	}
	d.Runs.LogProofTime(spec.Change, "inventory", key.Key(), started)
	return func(priors []proof.StageProgress) error {
		var runErr error
		if len(inventory.Members) > 0 {
			runErr = d.driveInventory(ctx, auth, key, spec, inventory, priors)
		}
		return inventoryResult(pending, runErr)
	}, nil
}

// Waiting for a peer must never hide an independent inventory failure.
func inventoryResult(pending []error, err error) error {
	if len(pending) != 0 && errors.Is(err, proof.ErrCheckRunning) {
		err = nil
	}
	return deliveryErrors(errors.Join(append(pending, err)...))
}

func stageInventoryID(key proof.StageKey, obligation, base, agreement string) string {
	id := key.Key() + "/" + obligation
	if base != agreement {
		// The key already binds both commits. Keep a corrected inventory
		// distinct from immutable records selected against the agreement.
		id += "/execution-base"
	}
	return id
}

func (d ProofStageDriver) prepareMember(
	ctx context.Context, discovery proof.StageDiscovery,
	driver *runDriver,
	spec proof.ActivationSpec,
	scope *v1.ProofRecord_Scope,
	pin proof.Pin,
	ob proof.Obligation,
	phase, claim string,
	decl *v1.ProofRecord_Declaration,
) (StageMember, error) {
	var member StageMember
	idx := slices.IndexFunc(pin.Effective.Recipes, func(r proof.Recipe) bool { return r.ID == ob.Recipe })
	if idx < 0 || len(ob.Witnesses) != 1 {
		return member, proof.ErrUnavailable
	}
	recipe, witness := pin.Effective.Recipes[idx], ob.Witnesses[0]
	key := driver.auth.Access.Stage
	base := key.Activation.SelectionBase(scope)
	id := stageInventoryID(key, ob.ID, base, scope.Base)
	consumer := &v1.ProofRecord_Consumer{
		Scope:       scope,
		ConsumerId:  id,
		Slot:        spec.Slot,
		Task:        spec.Task,
		TaskVersion: spec.TaskVersion,
		TaskTry:     spec.Try,
		Requirement: spec.Requirement,
		Obligation:  ob.ID,
		Expectation: witness.ID,
		Phase:       phase,
	}
	if consumer.Slot == nil {
		consumer.Slot = new(uint32)
	}
	req := proof.InputRequest{
		Receiver: consumer,
		Requested: &v1.ProofRecord_Manifest{
			RequestedOverlays: spec.Overlay,
			DeclarationSha256: pin.SHA256,
			Recipe:            recipe.ID,
			Argv:              recipe.Argv,
			Directory:         recipe.Directory,
			Coverage:          &v1.ProofRecord_Coverage{Basis: base, Kind: phase},
		},
	}
	in, err := discovery.DiscoverStage(probeFor(ctx, "inventory"), driver.auth, key, req)
	if err != nil {
		return member, fmt.Errorf("discovery: %w", err)
	}
	if in.Actual == nil || !proto.Equal(in.Receiver, consumer) {
		return member, proof.ErrIntegrity
	}
	makeRecord := func(suffix string) *proof.Record {
		return driver.record(id+suffix, "Reviewed "+key.Stage+" inventory for "+ob.ID, consumer)
	}
	declaration, manifest := makeRecord("/declaration"), makeRecord("/manifest")
	exp, obligation := makeRecord("/expectation"), makeRecord("/obligation")
	declaration.Payload = &v1.ProofRecord_Declaration_{Declaration: decl}
	manifest.Payload = &v1.ProofRecord_Manifest_{Manifest: in.Actual}
	exp.Payload = &v1.ProofRecord_Expectation_{
		Expectation: &v1.ProofRecord_Expectation{
			Consumer:  consumer,
			Witness:   witness.ID,
			Member:    witness.Member,
			Assertion: witness.Assertion,
			Artifact:  witness.Artifact,
		},
	}
	obligation.Payload = &v1.ProofRecord_Obligation_{
		Obligation: &v1.ProofRecord_Obligation{
			Consumer:       consumer,
			Claim:          claim,
			Recipe:         ob.Recipe,
			Required:       ob.Scope.Required,
			Always:         ob.Scope.Always,
			Fresh:          ob.Scope.Fresh,
			AfterRelease:   ob.Scope.AfterRelease,
			DeclarationId:  declaration.Id,
			ExpectationIds: []string{exp.Id},
		},
	}
	defer driver.host.lockChange(scope.Change)()
	e, err := driver.event(ctx, declaration, manifest, exp, obligation)
	if err != nil {
		return member, err
	}
	if _, err = driver.host.Ledger.AppendAuthorizedProofs(ctx, driver.auth.Access, e.Write); err != nil {
		return member, fmt.Errorf("stage inventory: %w", err)
	}
	member.Obligation, member.Expectation = obligation, exp
	member.Set = proof.MemberSet{
		RequestID: id + "/execute",
		Inputs:    in,
		Execution: &v1.ProofRecord_Execution{
			ManifestId: manifest.Id,
			Consumers:  []*v1.ProofRecord_Consumer{consumer},
			Members:    []string{witness.Member},
			Generation: 1,
		},
	}
	return member, nil
}

func stageDeclaration(pin proof.Pin) (*v1.ProofRecord_Declaration, error) {
	effective, err := json.Marshal(pin.Effective)
	if err != nil {
		return nil, fmt.Errorf("effective declaration: %w", err)
	}
	declaration := &v1.ProofRecord_Declaration{
		GitObject:     pin.GitObject,
		Sha256:        pin.SHA256,
		SchemaVersion: pin.Version,
		OriginalToml:  pin.Original,
		Authority:     pin.Authority,
		EffectiveJson: string(effective),
	}
	if pin.Overrides != nil {
		data, encodeErr := json.Marshal(pin.Overrides)
		if encodeErr != nil {
			return nil, fmt.Errorf("proof overrides: %w", encodeErr)
		}
		declaration.OverridesJson = string(data)
	}
	return declaration, nil
}

func bindingDue(due []string, id string) bool { return due == nil || slices.Contains(due, id) }

func releasedBinding(binding proof.StageBinding, spec proof.ActivationSpec) bool {
	return binding.Scope.AfterRelease || len(spec.Delivery) > 0
}

func matchesBinding(key proof.StageKey, spec proof.ActivationSpec, binding proof.StageBinding, pin proof.Pin) bool {
	frozen, err := proof.FreezeActivation(spec)
	return err == nil && frozen == key.Activation && key.Stage == binding.Stage && key.Gate == binding.Gate &&
		pin.SHA256 == spec.DeclarationDigest
}

func (d ProofStageDriver) populatePriors(
	ctx context.Context,
	auth proof.RunAuthority,
	in StageInventory,
	rows []proof.StageProgress,
) error {
	ledger, ok := d.Runs.Ledger.(interface {
		StagePriors(context.Context, proof.RunAuthority, map[string]proof.ResolvedInputs, []proof.StageProgress, map[string]proof.CheckProducer) (proof.PriorOffers, error)
	})
	if !ok || auth.Independent || auth.Fresh || auth.FreshnessID != "" || in.Binding.Scope.Fresh ||
		in.Binding.Scope.AfterRelease {
		return nil
	}
	inputs := in.priorInputs(auth)
	var waiting map[string]proof.CheckProducer
	if subscribes(auth) && slices.ContainsFunc(in.Members, func(m StageMember) bool { return m.watchable }) {
		waiting = make(map[string]proof.CheckProducer)
	}
	priors, err := ledger.StagePriors(ctx, auth, inputs, rows, waiting)
	if err != nil {
		return fmt.Errorf("find prior observations: %w", err)
	}
	in.attachPriors(priors.ByObligation, waiting)
	for i, member := range in.Members {
		if _, eligible := inputs[member.Set.Inputs.Receiver.Obligation]; eligible {
			in.Members[i].priorUnavailable = priors.Unavailable
		}
	}
	return nil
}

func (in StageInventory) priorInputs(auth proof.RunAuthority) map[string]proof.ResolvedInputs {
	inputs := make(map[string]proof.ResolvedInputs)
	for _, m := range in.Members {
		ob := m.Obligation.GetObligation()
		c := m.Set.Inputs.Receiver
		_, peer := in.Binding.PeerChecks(c.Phase, m.Set.Inputs.Actual)
		eligible := proof.ReusableCheck(ob, in.Binding.Checks...) ||
			peer && m.primaryPhase && proof.PeerObligation(ob)
		if auth.Access.Stage.Stage == fulfillmentStage {
			eligible = !in.Binding.Scope.Always && proof.FulfillmentCheck(ob)
		}
		if !eligible || independentMember(in.Floor, m) ||
			readerExcluded(auth, in, m) {
			continue
		}
		inputs[c.Obligation] = m.Set.Inputs
	}
	return inputs
}

func (in StageInventory) attachPriors(
	priors map[string][]proof.RecordedObservation,
	waiting map[string]proof.CheckProducer,
) {
	for i, m := range in.Members {
		id := m.Set.Inputs.Receiver.Obligation
		in.Members[i].Prior = priors[id]
		if len(priors[id]) > 0 {
			in.Members[i].producer = proof.CheckProducer{}
			continue
		}
		if peer, active := waiting[id]; active && m.watchable {
			if peer.Stage != "" {
				in.Members[i].producer = peer
			} else {
				in.Members[i].producer.Previous = peer.Previous
			}
		}
	}
}
