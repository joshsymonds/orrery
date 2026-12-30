package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"

	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/acceptance"
	"github.com/joshsymonds/vada/internal/delivery/brief"
	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/obligation"
	"github.com/joshsymonds/vada/internal/delivery/workspace"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/protocol"
)

const (
	controllerActor = "controller"
	// combinationChange is the one Change of a record that ships a combination.
	combinationChange = "combination"
	assemblyConflict  = "assembly conflict"
)

// Integrator prepares the exact commit that a project publishes, before anything is checked or reviewed. A project
// that signs its releases needs one, because a signature makes another commit.
type Integrator interface {
	// Suitable reports whether an accepted revision can be published unchanged. The policy is the approved commit that
	// governs the batch.
	Suitable(ctx context.Context, repository, policy, revision string) (bool, error)
	// Prepare makes the commit to publish from a proposal and returns its full ID. The commit is in the repository
	// already. It publishes nothing. Vada asks again under the same proposal ID when it did not record the answer, and
	// after an error.
	Prepare(ctx context.Context, policy string, p acceptance.Proposal) (string, error)
}

// errUnprepared means that the commit to publish could not be made yet.
var errUnprepared = errors.New("the commit to publish is not prepared")

// prepare has the project's Integrator make the commit of a plan. It returns none when the plan's own result can be
// published, or when the sources do not merge.
func (c *Controller) prepare(ctx context.Context, s *state, l *acceptance.Ledger, in acceptance.Inputs,
	plan acceptance.Plan,
) (string, error) {
	p, err := l.Propose(ctx, in, plan)
	if err != nil || p.Conflict != nil {
		return "", errors.Join(err)
	}
	policy := s.combination().PolicyRevision
	suitable, err := c.Integrator.Suitable(ctx, p.Repository, policy, p.Revision)
	if err != nil && ctx.Err() == nil {
		// The project's tool cannot examine the merged revision, so there is no commit to publish yet.
		return "", fmt.Errorf("%w: %w", errUnprepared, err)
	}
	if err != nil || suitable {
		return "", errors.Join(err)
	}
	revision, err := c.Integrator.Prepare(ctx, policy, p)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errUnprepared, err)
	}
	return revision, nil
}

func (s *state) acceptances() (*acceptance.Ledger, error) {
	l := new(acceptance.Ledger)
	if len(s.record.Acceptance) > 0 {
		if err := json.Unmarshal(s.record.Acceptance, l); err != nil {
			return nil, fmt.Errorf("decode acceptance: %w", err)
		}
	}
	return l, nil
}

// sourceReviews reads the policy pinned at submit, including when an
// upgrade falls between submission and return. It does not require a
// current pointer because a superseded Release may still need rollback.
func (s *state) sourceReviews(k *v1.Candidate) bool {
	if s.combination() == nil || k == nil || len(k.Sources) == 0 || len(s.Reviews) != 0 {
		return false
	}
	l, err := s.acceptances()
	return err == nil && slices.ContainsFunc(l.Merges, func(m acceptance.Merge) bool {
		return m.Plan.ID == k.Submission.Id && m.Subject.Revision == k.Revision &&
			m.Conflict == nil && !m.Subject.Policy.Bounded
	})
}

func (s *state) keepLedger(l *acceptance.Ledger) error {
	data, err := json.Marshal(l)
	if err != nil {
		return fmt.Errorf("encode acceptance: %w", err)
	}
	s.record.Acceptance = data
	return nil
}

// sources loads the current records of a combination's members. It takes no
// gate, so a caller can hold the combination's own.
func (c *Controller) sources(ctx context.Context, b *v1.ShippingBatch) (acceptance.Inputs, error) {
	var in acceptance.Inputs
	seen := map[string]bool{}
	for _, m := range b.Members {
		if seen[m.Design] {
			continue
		}
		seen[m.Design] = true
		s, err := c.load(ctx, m.Design)
		if err != nil {
			return in, err
		}
		record, err := s.shippingRecord(ctx)
		if err != nil {
			return in, err
		}
		in.Designs = append(in.Designs, record)
	}
	return in, nil
}

func members(b *v1.ShippingBatch) []acceptance.Ref {
	refs := make([]acceptance.Ref, 0, len(b.Members))
	for _, m := range b.Members {
		refs = append(refs, acceptance.Ref{Design: m.Design, Candidate: m.Candidate})
	}
	return refs
}

// combine creates the record that integrates, checks, reviews and ships one
// frozen combination. Its Director coordinates the combination. Each source
// keeps its own authority and fulfillment decision.
func (c *Controller) combine(ctx context.Context, b *v1.ShippingBatch, designs []*state) error {
	gate := c.gate(b.Id)
	gate.Lock()
	defer gate.Unlock()
	s, err := c.load(ctx, b.Id)
	if err != nil || s.version != 0 {
		return err
	}
	a, err := c.combinedAgreement(ctx, b, designs)
	if err != nil {
		return err
	}
	last := b.Members[len(b.Members)-1]
	lead := find(designs, last.Design)
	s.record.ChecksRetired = true
	s.record.Combination = proto.CloneOf(b)
	s.record.Combination.Detail = ""
	s.Sources = s.record.Combination.Members
	s.Environment = proto.CloneOf(lead.Environment)
	s.Checkout = proto.CloneOf(lead.Checkout)
	for _, m := range slices.Backward(b.Members) {
		if id := find(designs, m.Design).DirectorSession; id != "" && !protocol.DeliverySession(id) {
			s.DirectorSession = id
			break
		}
	}
	s.record.Conversation = s.DirectorSession
	// Carry a shared selection into new work, never a source's observed execution.
	if host := lead.Placement.GetHost(); host != "" && !slices.ContainsFunc(b.Members, func(m *v1.ShippingMember) bool {
		return find(designs, m.Design).Placement.GetHost() != host
	}) {
		s.Placement = &v1.DesignPlacement{
			Host: host, Status: placementSelected, Reason: "Selected by all source Designs",
		}
	}
	s.Generation, s.Execution, s.Agreements = 1, active, []*v1.AgreeRequest{a}
	ids := make([]string, 0, len(a.Blueprints))
	for _, blueprint := range a.Blueprints {
		ids = append(ids, blueprint.Id)
	}
	s.Changes = []*v1.Change{{
		Commission: &v1.Commission{
			Id: combinationChange, Target: "Released", Blueprints: ids, Owned: []string{"."},
			Objective: "Make the combined sources work together. Keep every source commit. " +
				"Correct only what the combination needs. Observations named after a source were made there, on their " +
				"own revision. Where one still applies, cite it and say why, instead of measuring again.",
		},
		Generation: 1, CommissionVersion: 1, Phase: reviewing,
	}}
	c.history(s, controllerActor, "", combinationChange, b.Why, subject(designKind, b.Id))
	return c.save(ctx, s)
}

// interfaces are the project's checks of sources that meet for the first time,
// from the policy under which the batch was frozen. A later policy does not
// change what a combination owes.
func (c *Controller) interfaces(
	ctx context.Context,
	repository string,
	b *v1.ShippingBatch,
) ([]acceptance.InterfaceCheck, error) {
	if len(b.Members) == 1 || b.PolicyRevision == "" {
		return nil, nil
	}
	policy, err := loadPolicy(ctx, repository, b.PolicyRevision)
	if err != nil || policy == nil {
		return nil, err
	}
	return policy.Interface, nil
}

// combinedAgreement owes every check that a source owes, once per occurrence,
// and the project's checks of sources that meet for the first time.
func (c *Controller) combinedAgreement(
	ctx context.Context,
	b *v1.ShippingBatch,
	designs []*state,
) (*v1.AgreeRequest, error) {
	a := &v1.AgreeRequest{
		OperationId: b.Id, DesignId: b.Id, AuthorizeWork: true, Base: b.Base, Destinations: b.Destinations,
		Profiles: map[string]string{},
	}
	names := make([]string, 0, len(b.Members))
	for _, m := range b.Members {
		names = append(names, m.Design+"/"+m.Candidate+" at "+m.Revision)
		owe(a, find(designs, m.Design), m)
	}
	var err error
	if a.Base, err = combinedBase(ctx, a.Repository, b, designs); err != nil {
		return nil, err
	}
	var policy *shippingPolicy
	if b.PolicyRevision != "" {
		policy, err = loadPolicy(ctx, a.Repository, b.PolicyRevision)
		if err != nil {
			return nil, err
		}
	}
	if policy != nil {
		a.Checks = slices.Clone(policy.Local)
	}
	if policy != nil && len(b.Members) > 1 {
		for _, check := range policy.Interface {
			a.Checks = append(a.Checks, check.Command)
			a.Blueprints = append(a.Blueprints, &v1.Blueprint{Id: "interface." + check.ID, Expected: check.Assertion})
		}
	}
	// The Shipper gets a writable integration checkout only for a conflict
	// or failed check. Keep that turn's Engineer permissions separate from
	// the authority to publish the resulting Release.
	a.Profiles[engineer] = profileFor(a, shipper)
	a.Intent = "Ship these accepted Candidates as one: " + strings.Join(names, ", ")
	a.Constraints = "Preserve each accepted behavior. Verify interactions on the integrated revision."
	a.DelegateDelivery = len(b.Members) > 0
	for _, m := range b.Members {
		d := find(designs, m.Design)
		grant := d.mandate()
		if grant == nil {
			a.DelegateDelivery = false
			break
		}
		a.Constraints += "\n" + m.Design + " " + brief.Mandate(grant) + " " + d.agreement().Constraints
		if artifact := d.agreement().Artifact; artifact != "" {
			a.Constraints += " Artifact " + artifact
		}
	}
	return a, nil
}

// combinedBase is what the sources are integrated on: the newest of what the
// target has and what each source was built on. Without one that contains the
// others, merge the accepted revisions onto the target and surface conflicts.
func combinedBase(ctx context.Context, repository string, b *v1.ShippingBatch, designs []*state) (string, error) {
	var bases []string
	if b.Base != "" {
		bases = append(bases, b.Base)
	}
	for _, m := range b.Members {
		s := find(designs, m.Design)
		if base := s.candidate(m.Candidate).GetSubmission().GetBase(); !slices.Contains(bases, base) {
			bases = append(bases, base)
		}
	}
	base, err := newest(ctx, repository, bases)
	if errors.Is(err, errApart) {
		return bases[0], nil
	}
	return base, err
}

// owe adds one source's obligations to a combination.
func owe(a *v1.AgreeRequest, s *state, m *v1.ShippingMember) {
	from := s.agreement()
	// Each command was agreed to run for as long as its own Design allows, and
	// zero sets no limit.
	if t := from.CheckTimeoutSeconds; a.Repository == "" ||
		a.CheckTimeoutSeconds != 0 && (t == 0 || t > a.CheckTimeoutSeconds) {
		a.CheckTimeoutSeconds = t
	}
	a.Repository = from.Repository
	if s.mandate() == nil {
		a.Artifact = from.Artifact
	}
	maps.Copy(a.Profiles, from.Profiles)
	covered := s.covered(m.Changes)
	for _, blueprint := range from.Blueprints {
		if slices.Contains(covered, blueprint.Id) && !slices.ContainsFunc(a.Blueprints, func(o *v1.Blueprint) bool {
			return o.Id == m.Design+"."+blueprint.Id
		}) {
			next := proto.CloneOf(blueprint)
			next.Id = m.Design + "." + blueprint.Id
			a.Blueprints = append(a.Blueprints, next)
		}
	}
}

func sharesMember(a, b *v1.ShippingBatch) bool {
	return slices.ContainsFunc(a.Members, func(m *v1.ShippingMember) bool {
		return slices.ContainsFunc(b.Members, func(o *v1.ShippingMember) bool {
			return o.Design == m.Design && o.Candidate == m.Candidate
		})
	})
}

func (s *state) covered(changes []string) []string {
	var ids []string
	for _, id := range changes {
		for _, blueprint := range s.change(id).GetCommission().GetBlueprints() {
			if !slices.Contains(ids, blueprint) {
				ids = append(ids, blueprint)
			}
		}
	}
	return ids
}

// assemble integrates the sources once. A conflict gives one Engineer the
// work, and other batches go on.
func (c *Controller) assemble(ctx context.Context, s *state) error {
	b := s.combination()
	if b == nil || s.closed() || len(s.Candidates) > 0 || s.Execution != active {
		return nil
	}
	ch := s.change(combinationChange)
	if ch.Engineer != "" {
		return nil
	}
	l, err := s.acceptances()
	if err != nil {
		return err
	}
	earlier, err := c.earlier(ctx, s)
	if err != nil {
		return err
	}
	plan := acceptance.Plan{ID: b.Id + "-1", Base: s.agreement().Base}
	resolution, conflict, err := c.previousResolution(ctx, s, earlier)
	if err != nil {
		return err
	}
	if conflict != nil {
		if failure := c.carryEvidence(ctx, s, earlier); failure != nil {
			return failure
		}
		return c.conflicted(ctx, s, ch, earlier, conflictText(conflict))
	}
	plan.Resolution = resolution
	made, err := c.integrate(ctx, s, l, plan)
	if err != nil {
		return c.notAssembled(ctx, s, err)
	}
	b.Detail = ""
	if failure := s.keepLedger(l); failure != nil {
		return failure
	}
	if failure := c.carryEvidence(ctx, s, earlier); failure != nil {
		return failure
	}
	if made.Conflict != nil {
		return c.conflicted(ctx, s, ch, earlier, conflictText(made.Conflict))
	}
	author := &v1.Invocation{
		Id: protocol.NewDeliverySession(engineer), Role: engineer, State: ended, Status: ready, Generation: 1,
		CommissionVersion: 1, Subject: subject(changeKind, combinationChange), Cause: "assembly",
		Base: s.agreement().Base, Revision: made.Subject.Revision, Summary: "Merged by the controller without edits.",
	}
	s.Invocations = append(s.Invocations, author)
	ch.Engineer = author.Id
	k := s.combined(made.Plan.ID, made.Subject.Revision)
	s.Candidates = append(s.Candidates, k)
	ch.Candidate, ch.Revision = k.Submission.Id, k.Revision
	c.history(s, controllerActor, "", "assembled", k.Revision, subject(candidateKind, k.Submission.Id))
	ch.Phase = accepted
	return c.save(ctx, s)
}

// notAssembled tells a problem that somebody has to remove from one that only needs another attempt.
func (c *Controller) notAssembled(ctx context.Context, s *state, problem error) error {
	switch {
	case errors.Is(problem, acceptance.ErrStale), errors.Is(problem, acceptance.ErrNotAccepted),
		errors.Is(problem, acceptance.ErrHeld), errors.Is(problem, acceptance.ErrInput):
		return c.unassembled(ctx, s, problem)
	case errors.Is(problem, errUnprepared):
		// The owner sees why, and the usual recovery asks again.
		return errors.Join(problem, c.unassembled(ctx, s, problem))
	default:
		return fmt.Errorf("assemble %s: %w", s.id, problem)
	}
}

// conflicted has an Engineer make the combination that did not merge.
func (c *Controller) conflicted(ctx context.Context, s *state, ch *v1.Change, earlier *state, text string) error {
	ch.Revision = s.agreement().Base
	ch.Commission.Objective += " " + text
	if earlier != nil {
		last := earlier.Candidates[len(earlier.Candidates)-1].Revision
		ch.Commission.Objective += " An earlier correction of these sources, on an older base, is " + last + "."
	}
	c.history(s, controllerActor, "", assemblyConflict, text, subject(changeKind, ch.Commission.Id))
	s.assign(ch, assemblyConflict)
	return c.save(ctx, s)
}

// The ordered inputs identify the software. Each batch freezes its own
// destinations, which can shrink without invalidating a fix or its retest.
func sameSources(a, b *state) bool {
	return slices.EqualFunc(a.Sources, b.Sources, func(x, y *v1.ShippingMember) bool {
		return x.Design == y.Design && x.Generation == y.Generation && x.Candidate == y.Candidate &&
			x.Revision == y.Revision && slices.Equal(x.Changes, y.Changes)
	})
}

// previousResolution preserves fixes across a fast-forward of the base.
// Sharing just one member is enough for evidence, never for code.
func (c *Controller) previousResolution(ctx context.Context, s, prior *state) (string, *acceptance.Conflict, error) {
	if prior == nil || !sameSources(prior, s) {
		return "", nil, nil
	}
	k := prior.Candidates[len(prior.Candidates)-1]
	if !prior.publishable(k) || prior.agreement().Base == s.agreement().Base {
		return "", nil, nil
	}
	ledger, err := prior.acceptances()
	if err != nil {
		return "", nil, err
	}
	if !slices.ContainsFunc(ledger.Merges, func(a acceptance.Merge) bool {
		return a.Plan.ID == k.Submission.Id && a.Plan.Resolution != "" && a.Subject.Revision == k.Revision
	}) {
		return "", nil, nil
	}
	_, _, report, err := c.report(ctx, prior, ledger, k)
	if err != nil || !report.Accepted {
		return "", nil, errors.Join(err)
	}
	revision, conflict, err := report.Reapply(ctx, s.agreement().Base)
	return revision, conflict, errors.Join(err)
}

// earlier is the last combination that shares a source with this one and got as far as a Candidate, if any. Its
// Engineer may have had to correct it before the base moved.
func (c *Controller) earlier(ctx context.Context, s *state) (*state, error) {
	l, err := c.loadLane(ctx, laneID(s.agreement().Repository))
	if err != nil {
		return nil, err
	}
	for _, old := range slices.Backward(l.Batches) {
		if old.Id == s.id || old.Host != old.Id || !sharesMember(old, s.combination()) {
			continue
		}
		before, readErr := c.load(ctx, old.Id)
		if readErr != nil {
			return nil, readErr
		}
		if len(before.Candidates) > 0 {
			return before, nil
		}
	}
	return nil, nil //nolint:nilnil // Most combinations are the first of their sources.
}

// unassembled records why the sources cannot be integrated as they are. The
// lane lets other work go first. It dissolves the batch when a member or the
// base changes, and only the owner can do more about it. A paused member needs
// no other decision than its own.
func (c *Controller) unassembled(ctx context.Context, s *state, problem error) error {
	why := capture.Summary(problem.Error())
	b := s.combination()
	if b.Detail == why {
		return nil
	}
	fresh := causeOf(b.Detail) != causeOf(why)
	b.Detail = why
	const cause = "combination not assembled"
	if fresh {
		c.history(s, controllerActor, "", cause, why, subject(designKind, s.id))
		if !errors.Is(problem, acceptance.ErrHeld) {
			s.direct(s.id, cause, s.agreement().Base)
		}
	}
	return c.save(ctx, s)
}

// These are the impediments that an Engineer removes.
const (
	needsCorrection = "its sources need a correction before they work together"
	failedCheck     = "a check of the combination failed"
)

func corrected(why string) bool { return why == needsCorrection || why == failedCheck }

// impediment says what a combination needs from somebody before it can be
// accepted, or nothing. A Review or a check that still runs is no impediment.
func (s *state) impediment() string {
	b := s.combination()
	if b == nil || b.Detail != "" {
		return b.GetDetail()
	}
	if s.Execution == paused {
		return "the combination is paused"
	}
	ch := s.change(combinationChange)
	k := s.candidate(ch.GetCandidate())
	switch {
	case k == nil && s.invocation(ch.GetEngineer()).GetCause() == "shipping check failed":
		return failedCheck
	case k == nil && ch.GetEngineer() != "":
		return needsCorrection
	case k == nil:
		return ""
	case s.lastReview(k).GetConclusion() == v1.Conclusion_CONCLUSION_INCONCLUSIVE:
		return "its Review is inconclusive"
	}
	for n, command := range s.agreement().Checks {
		if a := s.attempt(
			s.shippingID(k, n, command),
		); a != nil &&
			(a.Status.Phase == failed || a.Status.Phase == uncertain) {
			return failedCheck
		}
	}
	return ""
}

func (c *Controller) explain(ctx context.Context, s *state, cause, detail string) error {
	detail = capture.Summary(detail)
	if n := len(s.History); n > 0 && s.History[n-1].Cause == cause && s.History[n-1].Detail == detail {
		return nil
	}
	c.history(s, controllerActor, "", cause, detail, subject(designKind, s.id))
	return c.save(ctx, s)
}

func conflictText(conflict *acceptance.Conflict) string {
	if len(conflict.Paths) == 0 {
		return "The target contains the sources. Check for reverts and test the required behavior. " +
			"If it holds, submit the exact target as the resolution. Otherwise repair it before shipping."
	}
	return fmt.Sprintf("%s/%s does not merge onto %s in %s. Reproduce with git merge.", conflict.Source.Design,
		conflict.Source.Candidate, conflict.Onto, strings.Join(conflict.Paths, ", "))
}

func (s *state) combined(id, revision string) *v1.Candidate {
	return &v1.Candidate{
		Submission: &v1.Submission{
			Id: id, Changes: []string{combinationChange}, Base: s.agreement().Base,
			Destinations: s.agreement().Destinations,
		},
		Revision: revision, Generation: 1, Constituents: map[string]string{combinationChange: revision},
		Assembler: combinationChange, Sources: s.combination().Members,
	}
}

// integrate runs one plan in a checkout of its own, which holds nothing to
// keep once the result is retained.
func (c *Controller) integrate(
	ctx context.Context,
	s *state,
	l *acceptance.Ledger,
	plan acceptance.Plan,
) (acceptance.Merge, error) {
	in, err := c.sources(ctx, s.combination())
	if err != nil {
		return acceptance.Merge{}, err
	}
	if plan.Interface, err = c.interfaces(ctx, s.agreement().Repository, s.combination()); err != nil {
		return acceptance.Merge{}, err
	}
	plan.Sources = members(s.combination())
	plan.Directory = filepath.Join(c.root, "assembly-"+plan.ID)
	if plan.Prepared, err = c.prepare(ctx, s, l, in, plan); err != nil {
		return acceptance.Merge{}, err
	}
	made, err := l.Integrate(ctx, in, plan, c.now())
	if err == nil && made.Conflict == nil {
		c.cleanup(ctx, s.agreement().Repository, plan.Directory)
	}
	return made, errors.Join(err)
}

// resolve pins a correction for Shipping. Keep unresolved pre-upgrade
// Reviews on their existing closure path.
func (c *Controller) resolve(ctx context.Context, s *state, m *v1.Submission) error {
	if s.combination() == nil {
		return nil
	}
	k := s.candidate(m.Id)
	if s.unchangedCorrection(k) {
		return stale("the failing assembly is unchanged. Submit a fix or record why a fresh check can now pass")
	}
	l, err := s.acceptances()
	if err != nil {
		return err
	}
	previous := ""
	for _, a := range l.Merges {
		if a.Successor == "" {
			previous = a.Plan.ID
		}
	}
	plan := acceptance.Plan{
		ID: m.Id, Previous: previous, Base: s.agreement().Base, Resolution: k.Revision,
		ContinueReview: len(s.Reviews) != 0,
	}
	made, err := c.integrate(ctx, s, l, plan)
	if errors.Is(err, errUnprepared) {
		return stale(err.Error() + "; submit again")
	}
	if err != nil {
		return invalid(err.Error())
	}
	// The constituent stays the Engineer's own commit.
	k.Revision = made.Subject.Revision
	s.change(combinationChange).Revision = k.Revision
	k.Sources = s.combination().Members
	return s.keepLedger(l)
}

// evidence presents this record's own checks and Reviews under the identities
// that the acceptance package gave the work.
func (s *state) evidence(in acceptance.Inputs, l *acceptance.Ledger) acceptance.Evidence {
	out := acceptance.Evidence{Reviews: s.Reviews, Invocations: s.Invocations}
	for _, w := range l.Work {
		k := s.candidate(w.Subject.Candidate)
		if k == nil || w.Kind == acceptance.KindReview {
			continue
		}
		command, err := l.Command(in, w)
		if err != nil {
			continue
		}
		slot := s.checkSlot(l, w, command)
		if slot < 0 {
			continue
		}
		id := s.shippingID(k, slot, command)
		for _, o := range s.Observations {
			a := s.attempt(o.Attempt)
			if o.Id != id || a == nil {
				continue
			}
			a, o = proto.CloneOf(a), proto.CloneOf(o)
			a.Id, o.Attempt = w.ID, w.ID
			out.Attempts, out.Observations = append(out.Attempts, a), append(out.Observations, o)
		}
	}
	return out
}

// The combined agreement appends the frozen interface checks after local
// checks. An identical local command cannot stand in for an interface check.
func (s *state) checkSlot(l *acceptance.Ledger, w acceptance.Work, command string) int {
	checks := s.agreement().Checks
	if w.Kind != acceptance.KindInterface {
		return nth(checks, command, w.Obligation.Occurrence)
	}
	for _, a := range l.Merges {
		if a.Plan.ID == w.Subject.Candidate && len(a.Plan.Interface) <= len(checks) {
			start := len(checks) - len(a.Plan.Interface)
			if n := nth(checks[start:], command, w.Obligation.Occurrence); n >= 0 {
				return start + n
			}
		}
	}
	return -1
}

// nth is the index of one occurrence of a value, or -1.
func nth(all []string, one string, occurrence int) int {
	for n, s := range all {
		if s != one {
			continue
		}
		if occurrence == 0 {
			return n
		}
		occurrence--
	}
	return -1
}

// report derives the acceptance of one Candidate of this record.
func (c *Controller) report(
	ctx context.Context,
	s *state,
	l *acceptance.Ledger,
	k *v1.Candidate,
) (acceptance.Inputs, acceptance.Ref, acceptance.Report, error) {
	id := acceptance.Ref{Design: s.id, Candidate: k.Submission.Id}
	var in acceptance.Inputs
	if b := s.combination(); b != nil {
		var err error
		if in, err = c.sources(ctx, b); err != nil {
			return in, id, acceptance.Report{}, err
		}
		id.Design = ""
		in.Evidence = s.evidence(in, l)
	} else {
		record, err := s.shippingRecord(ctx)
		if err != nil {
			return in, id, acceptance.Report{}, err
		}
		in.Designs = []acceptance.Record{record}
	}
	r, err := l.Inspect(ctx, in, id)
	if err != nil {
		return in, id, r, fmt.Errorf("derive acceptance: %w", err)
	}
	return in, id, r, nil
}

// authorizeCombination derives acceptance once more before a write. The lane
// has already judged each member by its Design's own records, and a Candidate
// that ships unchanged needs no other verdict.
func (c *Controller) authorizeCombination(ctx context.Context, s *state, k *v1.Candidate) error {
	if s.combination() == nil {
		return nil
	}
	l, err := s.acceptances()
	if err != nil {
		return err
	}
	in, id, r, err := c.report(ctx, s, l, k)
	if err != nil {
		return err
	}
	if r.Subject.Revision != k.Revision || r.Subject.Base != k.Submission.Base {
		return stale("the proposed Release differs from the checked merge")
	}
	for n, source := range in.Designs {
		// A Design that closed with its own audience served takes nothing from
		// the others, whose authority the caller has checked.
		if source.Design.Delivered != nil && obligation.Owed(source.Design) {
			in.Designs[n].Design = proto.CloneOf(source.Design)
			in.Designs[n].Design.Delivered = nil
		}
	}
	if _, err = l.Authorize(ctx, in, id, r.Key, r.Subject.Base); err != nil {
		return fmt.Errorf("authorize %s: %w", id.Candidate, err)
	}
	return nil
}

// requestAcceptance asks for whatever a Candidate still lacks. The ordinary
// Review and checks answer it, so a repeated request starts nothing. The
// checks and the Review of a Design's own Candidate are always under way
// already, and only a combination keeps a record of who asked.
func (c *Controller) requestAcceptance(ctx context.Context, s *state, by, id string) error {
	k := s.candidate(id)
	if !s.current(k) {
		return stale("select a current Candidate")
	}
	if s.combination() == nil {
		return nil
	}
	l, err := s.acceptances()
	if err != nil {
		return err
	}
	in, ref, _, err := c.report(ctx, s, l, k)
	if err != nil {
		return stale(err.Error())
	}
	if _, err = l.Request(ctx, in, ref, by, c.now()); err != nil {
		return stale(err.Error())
	}
	return s.keepLedger(l)
}

// workRequested gives the acceptance package an identity for each check and
// Review that a new combination owes, and closes what the records answer.
func (c *Controller) workRequested(ctx context.Context, s *state) error {
	if s.combination() == nil || s.closed() {
		return nil
	}
	l, err := s.acceptances()
	if err != nil {
		return err
	}
	before := slices.Clone(s.record.Acceptance)
	if err = c.requestMissing(ctx, s, l); errors.Is(err, errRefusedWork) {
		// The lane sees the same stale member and dissolves the batch.
		return c.explain(ctx, s, "acceptance work refused", err.Error())
	} else if err != nil {
		return err
	}
	for _, w := range l.Work {
		if k := s.candidate(w.Subject.Candidate); w.Settled == 0 && k != nil && s.answered(k, w) {
			if failure := c.settleWork(ctx, s, l, w.ID, k); failure != nil {
				return failure
			}
		}
	}
	if err = s.keepLedger(l); err != nil || string(before) == string(s.record.Acceptance) {
		return err
	}
	return c.save(ctx, s)
}

// answered reports whether the records may hold the result of a Work. Deriving
// the whole acceptance for each one that still runs would repeat the same work.
func (s *state) answered(k *v1.Candidate, w acceptance.Work) bool {
	if !s.current(k) {
		return true
	}
	if w.Kind == acceptance.KindReview {
		return s.lastReview(k).GetConclusion() != v1.Conclusion_CONCLUSION_UNSPECIFIED
	}
	for n, command := range s.agreement().Checks {
		id := s.shippingID(k, n, command)
		if s.attempt(id).GetEnded() != 0 && capture.Sanitize(command).Text == w.Obligation.Command {
			return true
		}
	}
	return false
}

// errRefusedWork is why no acceptance work can start for a combination.
var errRefusedWork = errors.New("refused")

func (c *Controller) requestMissing(ctx context.Context, s *state, l *acceptance.Ledger) error {
	for _, k := range s.Candidates {
		if !s.current(k) || slices.ContainsFunc(l.Work, func(w acceptance.Work) bool {
			return w.Subject.Candidate == k.Submission.Id
		}) {
			continue
		}
		in, ref, r, err := c.report(ctx, s, l, k)
		if err != nil {
			return err
		}
		if r.Accepted {
			continue
		}
		if _, err = l.Request(ctx, in, ref, controllerActor, c.now()); err != nil {
			return fmt.Errorf("%w: %w", errRefusedWork, err)
		}
	}
	return nil
}

func (c *Controller) settleWork(
	ctx context.Context,
	s *state,
	l *acceptance.Ledger,
	id string,
	k *v1.Candidate,
) error {
	in, _, _, err := c.report(ctx, s, l, k)
	if err != nil {
		return err
	}
	if err = l.Settle(ctx, in, id, c.now()); err != nil && !errors.Is(err, acceptance.ErrUnfinished) {
		return fmt.Errorf("settle acceptance work: %w", err)
	}
	return nil
}

func (c *Controller) acceptanceView(ctx context.Context, s *state, id string) (*v1.AcceptanceView, error) {
	k := s.candidate(id)
	if k == nil {
		return nil, invalid("name a Candidate of this record by id")
	}
	l, err := s.acceptances()
	if err != nil {
		return nil, err
	}
	_, _, r, err := c.report(ctx, s, l, k)
	if err != nil {
		return nil, stale(err.Error())
	}
	out := &v1.AcceptanceView{
		Candidate: id, Key: r.Key, Base: r.Subject.Base, Revision: r.Subject.Revision, Accepted: r.Accepted,
	}
	for _, source := range r.Subject.Sources {
		out.Sources = append(out.Sources, &v1.ShippingMember{
			Design: source.Design, Candidate: source.Candidate, Changes: source.Changes, Revision: source.Revision,
			Generation: source.Generation,
		})
	}
	for _, i := range r.Items {
		out.Items = append(out.Items, &v1.AcceptanceItem{
			Kind: string(i.Kind), Obligation: i.Obligation.ID, Command: i.Obligation.Command,
			Standing: string(i.Standing), Applicability: string(i.Applicability), Observation: i.Proof.Observation,
			Revision: i.Proof.Revision, Environment: i.Proof.Environment, Reason: i.Reason,
		})
	}
	return out, nil
}

// contains verifies a corrected combination without waiting for its checks.
func (s *state) containsSources(ctx context.Context, k *v1.Candidate) error {
	for _, m := range s.combination().GetMembers() {
		ok, err := workspace.Contains(ctx, s.agreement().Repository, k.Revision, m.Revision)
		if err != nil || !ok {
			return stale("merge source " + m.Design + "/" + m.Candidate + " at " + m.Revision)
		}
	}
	return nil
}
