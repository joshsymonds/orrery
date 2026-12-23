package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// releaseFacts are the live reads a release review is briefed from and judged against: the agreement, the release
// node's authority, the Change's integration and pinned reviewer roster, and the retained before and after evidence.
type releaseFacts interface {
	Delivery(ctx context.Context, req *v1.DeliveryGetRequest) (*v1.DeliveryRecord, error)
	ReleaseAuthority(ctx context.Context, id, path string, launch bool) (store.ReleaseAuthority, error)
	EpicFlow(ctx context.Context, id string) (store.EpicFlow, error)
}

// releaseReview is the controller's integrated release review. It reads the live agreement, release
// selection, destination, the Change's pinned reviewers and retained before and after evidence for the release under
// judgment, then asks one read-only verifier to review the candidate and judge every claim it was given.
type releaseReview struct {
	stages *productionStages
	facts  releaseFacts
}

var _ enginehost.ReleaseJudge = (*releaseReview)(nil)

// installReleaseReview binds every release judgment to this controller's live evidence.
func (h *sessionHost) installReleaseReview(service *productionStages, st *store.Store) {
	h.proofRuns.Release = &releaseReview{stages: service, facts: st}
}

// JudgeRelease checks the activation's authority, reads the brief and runs one review of every claim.
func (r *releaseReview) JudgeRelease(
	ctx context.Context,
	auth proof.RunAuthority,
	claims []enginehost.ReleaseClaim,
) ([]enginehost.ReleaseVerdict, error) {
	var spec proof.ActivationSpec
	key := auth.Access.Stage
	if key.Stage != reviewers.StageRelease || len(claims) == 0 ||
		json.Unmarshal([]byte(key.Activation.Identity()), &spec) != nil ||
		spec.Actor == "" || spec.Actor != auth.Access.Principal.ID {
		return nil, proof.ErrForbidden
	}
	brief, err := r.brief(ctx, spec)
	if err != nil {
		return nil, err
	}
	m, err := r.stages.model(claims[0].Judgment.Request.GetScope(), spec.Actor)
	if err != nil {
		return nil, err
	}
	m.Start = reviewerStart(m.Start, spec)
	if auth.Fresh || auth.Independent || auth.FreshnessID != "" {
		// The stage asks for a sample of its own, so no stored review can answer it.
		m.Reviewer = ""
	}
	defer r.stages.driver.Runs.LogProofTime(spec.Change, "release review", key.Key(), time.Now())
	return r.judge(ctx, spec, brief, claims, m.ReviewRelease)
}

const releaseReviewerRole = "release-reviewer"
const proofStepDone = "done"

// reviewerStart labels the review with its release node, as every other step of a release is, so the flow a later
// review reads holds what this one found.
func reviewerStart(start enginehost.StepStart, spec proof.ActivationSpec) enginehost.StepStart {
	start.Role, start.Task = releaseReviewerRole, spec.Node
	start.Purpose = "Review the integrated release candidate and judge every release claim."
	return start
}

// priorReviews returns the unresolved findings of the Change's completed release reviews, in the order they started.
// The next reviewer judges whether each still stands on its candidate.
func priorReviews(flow store.EpicFlow) []enginehost.ReleasePriorReview {
	var prior []enginehost.ReleasePriorReview
	for _, step := range flow.Steps {
		if step.Role != releaseReviewerRole || !step.ReadOnly || step.End != proofStepDone {
			continue
		}
		if review, open := enginehost.PriorReleaseReview(step, flow.Checks...); open {
			review.Pending = pendingReview(flow, step)
			if review.Pending || len(review.Findings) > 0 {
				prior = append(prior, review)
			}
		}
	}
	return prior
}

// pendingReview reports whether step is the Change's newest release review and no recorded return cites it. A later
// review of any kind, or one started in the same instant, supersedes it.
func pendingReview(flow store.EpicFlow, step store.StepRow) bool {
	return !slices.ContainsFunc(flow.Steps, func(other store.StepRow) bool {
		return other.ID != step.ID && other.Role == releaseReviewerRole && !other.Started.Before(step.Started)
	}) && !slices.ContainsFunc(flow.Releases, func(run store.ReleaseRun) bool {
		return run.Part == store.ReleasePartReplan && run.Evidence == step.ID
	})
}

// releaseReviewer runs one integrated review of a brief and its claims: enginehost.ProofModel.ReviewRelease.
type releaseReviewer func(
	context.Context, enginehost.ReleaseBrief, []enginehost.ReleaseClaim,
) ([]enginehost.ReleaseVerdict, error)

// judge runs one review of brief, then reads the release again. A release whose agreement, selection or integrated
// candidate moved while the reviewer worked is stale, so none of that review's verdicts commits against it.
func (r *releaseReview) judge(
	ctx context.Context,
	spec proof.ActivationSpec,
	brief enginehost.ReleaseBrief,
	claims []enginehost.ReleaseClaim,
	review releaseReviewer,
) ([]enginehost.ReleaseVerdict, error) {
	verdicts, err := review(ctx, brief, claims)
	if err != nil {
		return nil, fmt.Errorf("release review: %w", err)
	}
	now, err := r.live(ctx, spec)
	if err != nil {
		return nil, fmt.Errorf("release after its review: %w", err)
	}
	if !slices.Equal(now.epicReviews, brief.EpicReviews) || now.gateOutput != brief.GateOutput {
		return nil, fmt.Errorf("specialist coverage changed during release review: %w", proof.ErrStale)
	}
	if brief.BeforeAfter != "" {
		witness, readErr := now.observations(spec.Candidate)
		if readErr != nil || witness.Output != brief.BeforeAfter || !slices.Equal(witness.Skips, brief.Skips) {
			return nil, fmt.Errorf("observations changed during release review: %w", proof.ErrStale)
		}
	}
	for _, verdict := range verdicts {
		if verdict.Correction != nil {
			return nil, verdict.Correction
		}
	}
	return verdicts, nil
}

// releaseLive is the release as it stands now: its agreement, its node's authority and selection, the Change's
// integration and, when the candidate is not the integrated head, the release integrator's round that made it.
type releaseLive struct {
	delivery    *v1.DeliveryRecord
	flow        store.ReleaseAuthority
	selected    store.ReleaseSelection
	attempt     store.EpicFlow
	merge       *releaseMerge
	epicReviews []enginehost.ReleaseEpicReview
	gateOutput  string
}

// releaseMerge is the passed round of the release integrator that made a release candidate other than the integrated
// head, the prepare result it settled and the candidate generation it belongs to.
type releaseMerge struct {
	checks     []store.NodeCheck
	round      store.ReleaseRun
	result     kinds.ReleaseResult
	generation int64
}

// live reads the release the activation names. A moved agreement, selection or integrated candidate is stale: the
// review never judges a release other than the one its activation names. A candidate other than the integrated head
// is judged only as the release integrator's own commit (integratorCandidate).
func (r *releaseReview) live(ctx context.Context, spec proof.ActivationSpec) (releaseLive, error) {
	var now releaseLive
	var err error
	if now.delivery, err = r.facts.Delivery(ctx, &v1.DeliveryGetRequest{Change: spec.Change}); err != nil {
		return now, fmt.Errorf("release agreement: %w", err)
	}
	if now.delivery.GetVersion() != spec.Effective.Version ||
		now.delivery.GetPlan().GetRevision() != spec.Effective.Plan {
		return now, proof.ErrStale
	}
	if now.flow, err = r.facts.ReleaseAuthority(ctx, spec.Change, spec.Node, false); err != nil {
		return now, fmt.Errorf("release authority: %w", err)
	}
	now.selected, err = now.flow.ReleaseSelection(spec.Node, spec.Attempt, spec.Round, spec.Generation)
	if err != nil {
		return now, fmt.Errorf("release selection: %w", err)
	}
	if now.selected.Head != spec.Candidate || !releaseHeadsRecorded(now.flow.Releases) {
		return now, proof.ErrStale
	}
	if now.attempt, err = r.facts.EpicFlow(ctx, spec.Change); err != nil {
		return now, fmt.Errorf("read integration witness: %w", err)
	}
	if !now.currentPublication(spec) {
		return now, proof.ErrStale
	}
	if now.attempt.Epic.StoredBase != now.selected.Candidate {
		merge, mergeErr := integratorCandidate(spec, now)
		if mergeErr != nil {
			return now, mergeErr
		}
		merge.checks, err = interpret.MergeGateEvidence(ctx, r.stages.hosts, now.attempt, now.flow.Run, spec)
		if err != nil {
			return now, fmt.Errorf("release merge evidence: %w", err)
		}
		now.merge = &merge
	}
	if err := now.specialistEvidence(); err != nil {
		return now, err
	}
	return now, nil
}

// A writing step changes the review head without moving the integration.
func (now *releaseLive) currentPublication(spec proof.ActivationSpec) bool {
	return now.selected.Head == now.selected.Candidate ||
		(now.selected.Digest == spec.InputDigest && now.selected.Tip == spec.ExecutionBase &&
			now.attempt.Epic.StoredBase == spec.ExecutionBase)
}

// ReleaseSelection follows each successful step's observed HEAD. A step
// that advanced it must also have reported that commit in its return.
// Otherwise no earlier gate or review can authorize the unexplained head.
func releaseHeadsRecorded(runs []store.ReleaseRun) bool {
	since := store.LastReplan(runs)
	for _, r := range runs {
		if r.Attempt > since && r.Part == store.ReleasePartStep && r.Passed && r.Head != r.Start &&
			!slices.Contains(r.Commits, r.Head) {
			return false
		}
	}
	return true
}

// specialistEvidence shares one section among all duties that read gate output.
// A release-stage obligation always stays due, even for a reviewer also enabled
// at the epic stage. A merge has its own admitted checks and no prior verdict.
func (now *releaseLive) specialistEvidence() error {
	var output string
	for _, rev := range now.attempt.Epic.Reviewers {
		release := slices.Contains(rev.Stage, reviewers.StageRelease)
		if !rev.Enabled || !rev.GateOutput || (!release && !slices.Contains(rev.Stage, reviewers.StageEpic)) {
			continue
		}
		if output == "" {
			checks, err := now.candidateChecks()
			if err != nil {
				return err
			}
			output = interpret.ReviewGateOutput(checks, interpret.ReviewBaseChecks(now.attempt))
		}
		if !release && now.merge == nil {
			if held, ok := now.specialistReview(rev, output); ok {
				now.epicReviews = append(now.epicReviews, held)
				continue
			}
		}
		now.gateOutput = output
	}
	return nil
}

func (now *releaseLive) candidateChecks() ([]store.NodeCheck, error) {
	if now.merge != nil {
		return now.merge.checks, nil
	}
	checks, err := kinds.OrdinaryGateChecks(now.attempt)
	if err != nil {
		return nil, fmt.Errorf("specialist evidence: %w: %w", proof.ErrUnavailable, err)
	}
	return checks, nil
}

// A correction can move the clean revision, and a rerun can replace a verdict
// without moving the frozen revision. Check the actual read-only step as well.
// Its stored input must include the complete section rendered from current checks.
func (now *releaseLive) specialistReview(rev reviewers.Reviewer, output string) (enginehost.ReleaseEpicReview, bool) {
	review, head := now.attempt.Review, now.selected.Head
	var none enginehost.ReleaseEpicReview
	if review.Frozen != head || review.Clean != head {
		return none, false
	}
	i := slices.IndexFunc(review.Verdicts, func(v store.ReviewVerdict) bool { return v.Reviewer == rev.Name })
	if i < 0 || review.Verdicts[i].Verdict != "holds" || review.Verdicts[i].Step == "" {
		return none, false
	}
	v := review.Verdicts[i]
	found := slices.ContainsFunc(now.attempt.Steps, func(step store.StepRow) bool {
		return step.ID == v.Step && step.Epic == now.attempt.Epic.ID && step.Revision == head &&
			step.Role == "epic-reviewer" && step.ReadOnly && step.End == proofStepDone &&
			sameSpecialistInput(step, rev, output)
	})
	return enginehost.ReleaseEpicReview{Name: rev.Name, Step: v.Step, Revision: head, Verdict: v.Verdict}, found
}

// Compare the stored host inputs, never the model's prose. The inline definition
// carries a model reviewer's role. A named agent's role precedes the review brief.
// Owner guidance can follow the gate output.
func sameSpecialistInput(step store.StepRow, rev reviewers.Reviewer, output string) bool {
	agents, err := rev.Agents()
	if err != nil || step.GateName != rev.Name || step.Agent != rev.AgentName() || step.Agents != agents {
		return false
	}
	var role string
	if rev.Agent != "" {
		role = rev.Prompt
	}
	header := gates.Prompt(rev.Gate(), role) + "\n\n"
	return strings.HasPrefix(step.Prompt, header) && strings.Contains(step.Prompt, "\n"+output)
}

// integratorCandidate accepts a candidate other than the integrated head only as the exact passed round of the
// release integrator for the selected candidate's attempt and generation. The activation's execution base is
// still the integrated head, and the release selection is still the one the activation was resolved on. The selected
// tip is the integrated head, and the prepare recorded the integrator's merge of the selected origin into that tip.
// The selected candidate record is the integrator's commit, and the round was made from that tip, committed that
// candidate alone and retains its account. Anything else is a candidate no integration and no merge round vouches
// for, which this review never judges.
func integratorCandidate(spec proof.ActivationSpec, now releaseLive) (releaseMerge, error) {
	integrated, selected := now.attempt.Epic.StoredBase, now.selected
	refuse := func(cause error, why string) (releaseMerge, error) {
		return releaseMerge{}, fmt.Errorf("release candidate %s is not integrated head %s, and %s: %w",
			selected.Candidate, integrated, why, cause)
	}
	switch {
	case integrated == "" || spec.ExecutionBase != integrated:
		return refuse(proof.ErrStale, "the integration moved from execution base "+spec.ExecutionBase)
	case selected.Digest != spec.InputDigest:
		return refuse(proof.ErrStale, "the release selection moved since the release was activated")
	case selected.Tip != integrated:
		return refuse(proof.ErrStale, "its selected tip "+selected.Tip+" is not the integrated head")
	}
	original, result, ok := kinds.IntegratorPrepare(now.flow.Run, selected)
	if !ok {
		return refuse(proof.ErrStale, fmt.Sprintf(
			"the release's prepare records no integrator merge of origin %s into tip %s",
			selected.Origin,
			selected.Tip,
		))
	}
	runs := now.flow.Releases
	if !selected.IntegratorCommit {
		return refuse(proof.ErrStale, fmt.Sprintf("the selected candidate is not attempt %d's integrator commit",
			original.Attempt))
	}
	generation := store.ReleaseGeneration(runs, original.Attempt)
	position := store.ReleaseIntegratorPosition(generation)
	round, ok := integratorRound(runs, original.Attempt, position, selected.Tip, selected.Candidate)
	if !ok {
		return refuse(proof.ErrStale, fmt.Sprintf(
			"no single passed release integrator round %d of attempt %d, generation %d, made it from tip %s",
			position, original.Attempt, generation, selected.Tip))
	}
	if strings.TrimSpace(round.Evidence) == "" {
		return refuse(proof.ErrUnavailable, "its release integrator round retains no account of the merge")
	}
	return releaseMerge{round: round, result: result, generation: generation}, nil
}

// integratorRound returns the one release integrator round of attempt at position, when it passed, was made from tip
// and committed candidate alone.
func integratorRound(
	runs []store.ReleaseRun, attempt, position int64, tip, candidate string,
) (store.ReleaseRun, bool) {
	var round store.ReleaseRun
	matched := 0
	for _, run := range runs {
		if run.Part == store.ReleasePartIntegrator && run.Attempt == attempt && run.Position == position {
			round = run
			matched++
		}
	}
	if matched != 1 {
		return store.ReleaseRun{}, false
	}
	return round, round.Passed && round.Start == tip && round.Head == candidate &&
		slices.Equal(round.Commits, []string{candidate})
}

// brief reads the release's live agreement, selection, evidence, the checks the integration's selection skipped and
// the duties of the Change's pinned roster.
func (r *releaseReview) brief(ctx context.Context, spec proof.ActivationSpec) (enginehost.ReleaseBrief, error) {
	var brief enginehost.ReleaseBrief
	now, err := r.live(ctx, spec)
	if err != nil {
		return brief, err
	}
	attempt := now.attempt
	witness, err := now.observations(spec.Candidate)
	if err != nil {
		return brief, err
	}
	revision := func(a proof.AgreementRevision) string {
		return fmt.Sprintf("%s v%d plan %d", a.Contract, a.Version, a.Plan)
	}
	solo, err := store.CanReturnSubmission(spec.Change, now.flow.Releases)
	if err != nil {
		return brief, fmt.Errorf("check submission: %w", err)
	}
	brief = enginehost.ReleaseBrief{
		Commissioned: solo && attempt.Epic.DirectAssignment() && len(attempt.Epic.Tasks) == 1 &&
			attempt.Epic.Tasks[0].Build.Base == attempt.Epic.Base &&
			(spec.Candidate == attempt.Epic.StoredBase || now.merge != nil) &&
			now.selected.Next == 1,
		Design:        spec.Design,
		Contract:      now.delivery.GetContract(),
		Original:      revision(spec.Original),
		Effective:     revision(spec.Effective),
		Authorized:    revision(spec.Authorized),
		Change:        spec.Change,
		Repository:    spec.Repository,
		Candidate:     spec.Candidate,
		Origin:        now.selected.Origin,
		Tip:           now.selected.Tip,
		AgreementBase: spec.AgreementBase,
		ExecutionBase: spec.ExecutionBase,
		Target:        spec.TargetRef,
		Authority:     spec.Authority,
		Director:      spec.Actor,
		BeforeAfter:   witness.Output,
		Skips:         witness.Skips,
		Duties:        releaseDuties(attempt.Epic.Reviewers, attempt.Epic.Exclusions, now.epicReviews),
		PriorReviews:  priorReviews(attempt),
		EpicReviews:   now.epicReviews,
		GateOutput:    now.gateOutput,
		Intent:        attempt.Epic.Intent,
		Approach:      attempt.Epic.Approach,
		Exclusions:    attempt.Epic.Exclusions,
	}
	for _, req := range now.delivery.GetRequirements() {
		brief.Requirements = append(brief.Requirements, enginehost.ReleaseRequirement{
			ID: req.GetId(), Claim: req.GetClaim(),
		})
	}
	for _, step := range now.flow.Epic.ReleaseSteps {
		brief.Steps = append(brief.Steps, enginehost.ReleaseStep{Step: step.Step, Target: step.Target, Undo: step.Undo})
	}
	if err := r.comparisons(ctx, spec, witness, attempt.Checks, &brief); err != nil {
		return brief, err
	}
	return brief, nil
}

func (now *releaseLive) observations(candidate string) (kinds.IntegrationWitness, error) {
	flow := now.attempt
	evidence, err := flow.OrdinaryEvidence()
	if err != nil {
		return kinds.IntegrationWitness{}, fmt.Errorf("release before and after: %w", err)
	}
	witness, err := kinds.OrdinaryWitness(kinds.Rows{Epic: flow.Epic, Runs: flow.Runs, Checks: flow.Checks})
	if err != nil {
		return kinds.IntegrationWitness{}, fmt.Errorf("incomplete integration witness: %w", err)
	}
	witness.Output = releaseBeforeAfter(candidate, *now, evidence, witness.Output)
	return witness, nil
}

// releaseBeforeAfter is the retained evidence the review reads, with what each part was observed on. A candidate that
// is the integrated head carries the integration's evidence and witness as they are. A candidate the release
// integrator made attributes them to the integration they ran on, then gives the choices, observed checks and
// integrator account for the merge separately.
func releaseBeforeAfter(candidate string, now releaseLive, evidence, witness string) string {
	var publication string
	if now.selected.Head != now.selected.Candidate {
		publication = fmt.Sprintf("Release steps advanced %s to %s. Review the published head %s. "+
			"The earlier evidence and gate output below apply only to their original revisions.\n",
			now.selected.Candidate, now.selected.Head, candidate)
		candidate = now.selected.Candidate
	}
	original := evidence + "\n" + witness
	m := now.merge
	if m == nil {
		return publication + original
	}
	var b strings.Builder
	b.WriteString(publication)
	fmt.Fprintf(&b, "Original integration at %s. This evidence, its reproductions and the skips field were "+
		"observed or chosen on that commit before origin moved, and none of them ran on release candidate %s:\n%s\n",
		now.attempt.Epic.StoredBase, candidate, original)
	made := fmt.Sprintf("merged origin's commit %s into tip %s as %s", m.result.Origin, m.result.Tip, m.round.Head)
	if !m.result.Behind {
		made = fmt.Sprintf("renumbered the migrations of tip %s, which already held origin's commit %s, as %s",
			m.result.Tip, m.result.Origin, m.round.Head)
	}
	if len(m.result.Conflicts) > 0 {
		made += ", resolving conflicts in " + strings.Join(m.result.Conflicts, ", ")
	}
	fmt.Fprintf(&b, "Release integrator round %d of attempt %d, generation %d, %s. The release integrator reports "+
		"these selections and skips for %s. Treat this as the integrator's account "+
		"and verify each mandatory result independently. Remember that a gate the original integration ran is no proof of this commit. "+
		"Separate the original contribution from changes already on origin. Inspect the merge for interactions.\n",
		m.round.Position, m.round.Attempt, m.generation, made, candidate)
	if strings.TrimSpace(m.round.Reason) == "" {
		b.WriteString("The round records no Done gate run or skipped on this commit.\n")
	} else {
		b.WriteString(m.round.Reason + "\n")
	}
	for _, c := range m.checks {
		fmt.Fprintf(
			&b,
			"Admitted Done gate %s passed on %s (check %s, argv %q, limit %ds, exit %d).\n",
			c.Gate,
			c.Revision,
			c.ID,
			c.Argv,
			c.Limit,
			c.Exit,
		)
	}
	b.WriteString("Integrator account: " + m.round.Evidence)
	return b.String()
}

// integratedDuties are the four dimensions of independent acceptance and publication safety, which one review always
// carries whatever the roster enables. The assurance duty covers reliability and engineering quality. Any additional
// pinned obligations are joined by releaseDuties.
func integratedDuties() []enginehost.ReleaseDuty {
	return []enginehost.ReleaseDuty{
		{
			Name: "conformance",
			Must: []string{"The candidate delivers every agreed Requirement as the effective agreement states it."},
			MustNot: []string{
				"The candidate does something the agreement did not ask for, or anything its exclusions rule out.",
				"The cumulative effect departs materially from the owner's agreement, or threatens an accepted " +
					"guarantee, without the owner's authorization.",
			},
		},
		{
			Name: "performance",
			MustNot: []string{
				"The candidate adds operationally expensive behavior under realistic load: an unbounded query, scan, " +
					"loop, allocation or fan-out, or work repeated where it was done once.",
			},
		},
		{
			Name: "security",
			MustNot: []string{
				"The candidate opens a security, data-loss or resource failure that a reachable precondition triggers.",
			},
		},
		{
			Name: "assurance",
			Must: []string{
				"The retained evidence shows each named test failing before the change for the intended reason and " +
					"passing on the candidate, and those tests would fail if the behavior they cover were removed.",
			},
			MustNot: []string{
				"The candidate loses work, repeats an effect or leaves inconsistent state when it is interrupted, " +
					"retried, reordered or run concurrently.",
				"The candidate breaks an existing consumer of the behavior it changes, weakens a check that judges " +
					"it, or leaves it brittle or hard to maintain.",
			},
		},
		{
			Name: reviewers.StageRelease,
			MustNot: []string{
				"Publishing the candidate to its destination carries a danger the agreement did not anticipate, or a " +
					"release step lacks a target or an undo.",
			},
		},
	}
}

// releaseDuties are the integrated review's own duties joined by name with every reviewer the Change's pinned roster
// enables at the epic or release stage, the stages this one review of the integrated candidate stands in for. The
// roster's conformance reviewer carries the contract's exclusions (reviewers.Generate). A roster reviewer that shares a
// duty's name adds its must, must_not and role text to that duty, and any other becomes a duty of its own, so none is
// dropped. An epic specialist already covered on this candidate contributes no duplicate role or assertions.
// A disabled reviewer adds nothing, and a task-stage reviewer keeps its own task review.
func releaseDuties(
	roster []reviewers.Reviewer,
	exclusions []string,
	covered []enginehost.ReleaseEpicReview,
) []enginehost.ReleaseDuty {
	duties := integratedDuties()
	generated := reviewers.Generate(roster, exclusions)
	joined := map[string]bool{}
	for _, review := range covered {
		joined[review.Name] = true
	}
	for _, rev := range slices.Concat(
		reviewers.ForStage(generated, reviewers.StageEpic),
		reviewers.ForStage(generated, reviewers.StageRelease),
	) {
		if joined[rev.Name] {
			continue
		}
		joined[rev.Name] = true
		i := slices.IndexFunc(duties, func(d enginehost.ReleaseDuty) bool { return d.Name == rev.Name })
		if i < 0 {
			duties = append(duties, enginehost.ReleaseDuty{Name: rev.Name})
			i = len(duties) - 1
		}
		d := &duties[i]
		d.Must = slices.Concat(d.Must, rev.Must)
		d.MustNot = slices.Concat(d.MustNot, rev.MustNot)
		d.Prompt = rev.Prompt
	}
	return duties
}
