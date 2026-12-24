package delivery

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/acceptance"
	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

const (
	controllerActor = "controller"
	// combinationChange is the one Change of a record that ships a combination.
	combinationChange = "combination"
	assemblyConflict  = "assembly conflict"
)

func (s *state) acceptances() (*acceptance.Ledger, error) {
	l := new(acceptance.Ledger)
	if len(s.record.Acceptance) > 0 {
		if err := json.Unmarshal(s.record.Acceptance, l); err != nil {
			return nil, fmt.Errorf("decode acceptance: %w", err)
		}
	}
	return l, nil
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
		in.Designs = append(in.Designs, acceptance.Record{Design: s.Design, Version: s.version})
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
// frozen combination. It uses the same machinery as a Design, without a
// Director, because each source's Director judges only its own Design.
func (c *Controller) combine(ctx context.Context, b *v1.ShippingBatch, designs []*state) error {
	gate := c.gate(b.Id)
	gate.Lock()
	defer gate.Unlock()
	s, err := c.load(ctx, b.Id)
	if err != nil || s.version != 0 {
		return err
	}
	_, policy, err := c.laneOf(ctx, find(designs, b.Members[0].Design))
	if err != nil {
		return err
	}
	a := combinedAgreement(b, designs, policy)
	last := b.Members[len(b.Members)-1]
	lead := find(designs, last.Design)
	s.record.Combination = proto.CloneOf(b)
	s.Sources = s.record.Combination.Members
	s.Environment = proto.CloneOf(lead.Environment)
	s.Generation, s.Execution, s.Agreements = 1, active, []*v1.AgreeRequest{a}
	ids := make([]string, 0, len(a.Blueprints))
	for _, blueprint := range a.Blueprints {
		ids = append(ids, blueprint.Id)
	}
	s.Changes = []*v1.Change{{
		Commission: &v1.Commission{
			Id: combinationChange, Blueprints: ids, Owned: []string{"."},
			Objective: "Make the combined sources work together. Keep every source commit. " +
				"Correct only what the combination needs.",
		},
		Generation: 1, CommissionVersion: 1, Phase: reviewing,
	}}
	c.history(s, controllerActor, "", combinationChange, b.Why, subject(designKind, b.Id))
	return c.save(ctx, s)
}

// combinedAgreement owes every check that a source owes, once per occurrence,
// and the project's checks of sources that meet for the first time.
func combinedAgreement(b *v1.ShippingBatch, designs []*state, policy *shippingPolicy) *v1.AgreeRequest {
	a := &v1.AgreeRequest{
		OperationId: b.Id, DesignId: b.Id, AuthorizeWork: true, Base: b.Base, Destinations: b.Destinations,
		Profiles: map[string]string{}, ReviewLimits: combinedLimits(b, designs),
	}
	names := make([]string, 0, len(b.Members))
	for _, m := range b.Members {
		names = append(names, m.Design+"/"+m.Candidate+" at "+m.Revision)
		owe(a, find(designs, m.Design), m)
	}
	if policy != nil && len(b.Members) > 1 {
		for _, check := range policy.Interface {
			a.Checks = append(a.Checks, check.Command)
			a.Blueprints = append(a.Blueprints, &v1.Blueprint{Id: "interface." + check.ID, Expected: check.Assertion})
		}
	}
	a.Intent = "Ship these accepted Candidates as one: " + strings.Join(names, ", ")
	a.Constraints = "Each source keeps its own acceptance. This verdict covers only the combination."
	return a
}

// owe adds one source's obligations to a combination.
func owe(a *v1.AgreeRequest, s *state, m *v1.ShippingMember) {
	from := s.agreement()
	a.Repository, a.Artifact = from.Repository, from.Artifact
	a.Base = cmp.Or(a.Base, from.Base)
	maps.Copy(a.Profiles, from.Profiles)
	counts := map[string]int{}
	for _, check := range from.Checks {
		counts[check]++
		if repeated(a.Checks, check) < counts[check] {
			a.Checks = append(a.Checks, check)
		}
	}
	if t := from.CheckTimeoutSeconds; t != 0 && (a.CheckTimeoutSeconds == 0 || t < a.CheckTimeoutSeconds) {
		a.CheckTimeoutSeconds = t
	}
	covered := s.covered(m.Changes)
	for _, blueprint := range from.Blueprints {
		if slices.Contains(covered, blueprint.Id) {
			next := proto.CloneOf(blueprint)
			next.Id = m.Design + "." + blueprint.Id
			a.Blueprints = append(a.Blueprints, next)
		}
	}
}

// combinedLimits leaves the new Review what every source has left. Combining
// work never buys a new allowance.
func combinedLimits(b *v1.ShippingBatch, designs []*state) *v1.ReviewLimits {
	overlap := uint32(sharedPercent)
	out := &v1.ReviewLimits{
		Capacity: defaultCapacity, Starts: defaultStarts, Seconds: uint32(reviewWindow.Seconds()),
	}
	for _, m := range b.Members {
		s := find(designs, m.Design)
		limits := s.agreement().ReviewLimits
		out.Capacity = min(out.Capacity, cmp.Or(limits.GetCapacity(), defaultCapacity))
		out.Starts = min(out.Starts, cmp.Or(limits.GetStarts(), defaultStarts))
		out.Seconds = min(out.Seconds, cmp.Or(limits.GetSeconds(), uint32(reviewWindow.Seconds())))
		if limits != nil && limits.OverlapPercent != nil {
			overlap = min(overlap, limits.GetOverlapPercent())
		}
		if r := s.lastReview(s.candidate(m.Candidate)); r.GetStage() != "" {
			left := time.Duration(remainingWindow(r, r.Started)) * time.Millisecond
			out.Starts, out.Seconds = min(out.Starts, r.Remaining), min(out.Seconds, uint32(left.Seconds()))
		}
	}
	// Zero would select the default allowance.
	out.Starts, out.Seconds, out.OverlapPercent = max(out.Starts, 1), max(out.Seconds, 1), &overlap
	return out
}

func repeated(all []string, one string) int {
	n := 0
	for _, s := range all {
		if s == one {
			n++
		}
	}
	return n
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
	made, err := c.integrate(ctx, s, l, acceptance.Plan{ID: b.Id + "-1", Base: s.agreement().Base})
	if errors.Is(err, acceptance.ErrStale) || errors.Is(err, acceptance.ErrNotAccepted) ||
		errors.Is(err, acceptance.ErrHeld) || errors.Is(err, acceptance.ErrInput) {
		// The lane dissolves a batch whose member moved. Keep the reason for the rest.
		return c.explain(ctx, s, "combination not assembled", err.Error())
	}
	if err != nil {
		return fmt.Errorf("assemble %s: %w", b.Id, err)
	}
	if failure := s.keepLedger(l); failure != nil {
		return failure
	}
	if made.Conflict != nil {
		ch.Revision = s.agreement().Base
		ch.Commission.Objective += " " + conflictText(made.Conflict)
		c.history(
			s,
			controllerActor,
			"",
			assemblyConflict,
			conflictText(made.Conflict),
			subject(changeKind, ch.Commission.Id),
		)
		s.assign(ch, assemblyConflict)
		return c.save(ctx, s)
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
	s.beginReview(k, author.Id, "", c.now())
	return c.save(ctx, s)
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
) (acceptance.Assembly, error) {
	in, err := c.sources(ctx, s.combination())
	if err != nil {
		return acceptance.Assembly{}, err
	}
	_, policy, err := c.laneOf(ctx, s)
	if err != nil {
		return acceptance.Assembly{}, err
	}
	plan.Sources = members(s.combination())
	plan.Directory = filepath.Join(c.root, "assembly-"+plan.ID)
	if policy != nil && len(plan.Sources) > 1 {
		plan.Interface = policy.Interface
	}
	made, err := l.Assemble(ctx, in, plan, c.now())
	if err == nil && made.Conflict == nil {
		c.cleanup(ctx, s.agreement().Repository, plan.Directory)
	}
	return made, errors.Join(err)
}

// resolve admits an Engineer's correction of the combination as a new
// Assembly. It inherits no verdict and no check.
func (c *Controller) resolve(ctx context.Context, s *state, m *v1.Submission) error {
	if s.combination() == nil {
		return nil
	}
	k := s.candidate(m.Id)
	l, err := s.acceptances()
	if err != nil {
		return err
	}
	previous := ""
	for _, a := range l.Assemblies {
		if a.Successor == "" {
			previous = a.Plan.ID
		}
	}
	plan := acceptance.Plan{ID: m.Id, Previous: previous, Base: s.agreement().Base, Resolution: k.Revision}
	if _, err = c.integrate(ctx, s, l, plan); err != nil {
		return invalid(err.Error())
	}
	k.Sources = s.combination().Members
	return s.keepLedger(l)
}

// evidence presents this record's own checks and Reviews under the identities
// that the acceptance package gave the work.
func (s *state) evidence(in acceptance.Inputs, l *acceptance.Ledger) acceptance.Evidence {
	out := acceptance.Evidence{Reviews: s.Reviews, Invocations: s.Invocations, Findings: s.Findings}
	for _, w := range l.Work {
		k := s.candidate(w.Subject.Candidate)
		if k == nil || w.Kind == acceptance.KindReview {
			continue
		}
		command, err := l.Command(in, w)
		if err != nil {
			continue
		}
		slot := nth(s.agreement().Checks, command, w.Obligation.Occurrence)
		if slot < 0 {
			continue
		}
		id := s.requiredChecks(k)[slot]
		for _, o := range s.Observations {
			a := s.attempt(o.Attempt)
			if id == "" || o.Id != id || a == nil {
				continue
			}
			a, o = proto.CloneOf(a), proto.CloneOf(o)
			a.Id, o.Attempt = w.ID, w.ID
			out.Attempts, out.Observations = append(out.Attempts, a), append(out.Observations, o)
		}
	}
	return out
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
	in := acceptance.Inputs{Designs: []acceptance.Record{{Design: s.Design, Version: s.version}}}
	if b := s.combination(); b != nil {
		var err error
		if in, err = c.sources(ctx, b); err != nil {
			return in, id, acceptance.Report{}, err
		}
		id.Design = ""
		in.Evidence = s.evidence(in, l)
	}
	r, err := l.Inspect(ctx, in, id)
	if err != nil {
		return in, id, r, fmt.Errorf("derive acceptance: %w", err)
	}
	return in, id, r, nil
}

// authorizeMembers derives acceptance once more before a write, for the
// published Candidate and for every source it stands on.
func (c *Controller) authorizeMembers(ctx context.Context, s *state, k *v1.Candidate, b *v1.ShippingBatch) error {
	l, err := s.acceptances()
	if err != nil {
		return err
	}
	in, id, r, err := c.report(ctx, s, l, k)
	if err != nil {
		return err
	}
	if _, err = l.Authorize(ctx, in, id, r.Key, r.Subject.Base); err != nil {
		return fmt.Errorf("authorize %s: %w", id.Candidate, err)
	}
	if in, err = c.sources(ctx, b); err != nil {
		return err
	}
	for _, m := range b.Members {
		ref := acceptance.Ref{Design: m.Design, Candidate: m.Candidate}
		source, inspectErr := l.Inspect(ctx, in, ref)
		if inspectErr != nil {
			return fmt.Errorf("derive acceptance: %w", inspectErr)
		}
		if source.Subject.Revision != m.Revision {
			return fmt.Errorf("%s/%s is now %s", m.Design, m.Candidate, source.Subject.Revision)
		}
		if _, err = l.Authorize(ctx, in, ref, source.Key, source.Subject.Base); err != nil {
			return fmt.Errorf("authorize %s/%s: %w", m.Design, m.Candidate, err)
		}
	}
	return nil
}

// requestAcceptance asks for whatever a Candidate still lacks. The ordinary
// Review and checks answer it, so a repeated request starts nothing.
func (c *Controller) requestAcceptance(ctx context.Context, s *state, by, id string) error {
	k := s.candidate(id)
	if !s.current(k) {
		return stale("select a current Candidate")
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
		if k := s.candidate(w.Subject.Candidate); w.Settled == 0 && k != nil {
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
	if _, err = l.Settle(ctx, in, id, c.now()); err != nil && !errors.Is(err, acceptance.ErrUnfinished) {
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
