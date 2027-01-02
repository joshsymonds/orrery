package delivery

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/assurance"
	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/obligation"
	"github.com/joshsymonds/vada/internal/delivery/publication"
	"github.com/joshsymonds/vada/internal/delivery/records"
	"github.com/joshsymonds/vada/internal/delivery/workspace"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func (s *state) current(k *v1.Candidate) bool {
	return s.applicable(k) && s.stillSubmitted(k)
}

func (s *state) applicable(k *v1.Candidate) bool {
	return records.Applicable(s.Design, k)
}

func (s *state) stillSubmitted(k *v1.Candidate) bool {
	if k == nil {
		return false
	}
	_, _, superseded := records.Superseded(s.Design, k)
	return !superseded
}

func (s *state) submit(ctx context.Context, i *v1.Invocation, m *v1.Submission) error {
	if len(m.Changes) == 0 && len(s.change(i.Subject.Id).Commission.Integrates) == 0 {
		m.Changes = []string{i.Subject.Id}
	}
	if !validID(m.Id) || s.candidate(m.Id) != nil || !slices.Contains(m.Changes, i.Subject.Id) {
		return invalid("name a new Candidate including your Change")
	}
	a := s.agreement()
	if err := validateDestinations(a, m); err != nil {
		return err
	}
	m.Base = cmp.Or(m.Base, a.Base)
	if m.Base != a.Base {
		return stale("base changed; seek agreement on the new base")
	}
	k := &v1.Candidate{
		Assembler:    i.Subject.Id,
		Submission:   m,
		Generation:   s.Generation,
		Constituents: map[string]string{},
	}
	paths, err := s.submissionPaths(k)
	if err != nil {
		return err
	}
	rev, err := s.committed(ctx, i, a.Repository, m.Base, paths)
	if errors.Is(err, workspace.ErrScope) {
		return invalid(err.Error() + ". Ask the Director to revise the owned paths or submit only work within scope")
	}
	if err != nil {
		return invalid(err.Error())
	}
	k.Revision = rev.Commit
	k.Constituents[i.Subject.Id] = rev.Commit
	return s.attach(ctx, i, k)
}

// A combined correction must wait for the contributor returns, even
// when the assembler received a correction in the same batch.
func (s *state) pendingCorrections(assembler string, changes []string) bool {
	last, _ := s.priorReview(assembler)
	if last.GetStage() == "" || last.Conclusion != v1.Conclusion_CONCLUSION_CHANGES_REQUESTED ||
		last.Generation != s.Generation ||
		s.candidate(last.Candidate).Assembler != assembler {
		return false
	}
	fixed := s.settledBlockers(last)
	for _, id := range last.Blockers {
		f := s.finding(id)
		change := f.CorrectionChange
		if change != assembler &&
			(!slices.Contains(changes, change) || fixed[id] == "" && !s.correctionInputReady(last, f)) {
			return true
		}
	}
	return false
}

// A contributor whose earlier correction is awaiting Closure may already
// be in the frozen assembly. Only newly routed work needs a fresh return.
func (s *state) correctionInputReady(r *v1.Review, f *v1.Finding) bool {
	ch := s.change(f.CorrectionChange)
	if ch.GetPhase() == availablePhase {
		return true
	}
	if r.Stage != scopeStage && r.Stage != arbitrationStage {
		return false
	}
	return f.CorrectionActor != "" && f.CorrectionActor != r.Execution &&
		ch.GetCandidate() == r.Candidate && ch.Revision != "" &&
		s.candidate(r.Candidate).Constituents[f.CorrectionChange] == ch.Revision
}

func (s *state) submissionPaths(k *v1.Candidate) ([]string, error) {
	if s.pendingCorrections(k.Assembler, k.Submission.Changes) {
		return nil, stale("wait for and include all corrected inputs")
	}
	var paths []string
	for _, id := range k.Submission.Changes {
		if id != k.Assembler && !slices.Contains(s.change(k.Assembler).Commission.Integrates, id) {
			return nil, denied("ask the Director to include this Change for integration")
		}
		ch := s.change(id)
		last, _ := s.priorReview(id)
		if last.GetStage() != "" && last.Stage != waitingChecks && s.reviewCurrent(last) {
			return nil, stale("frozen Candidate under Review, Director must explicitly supersede the commission")
		}
		if ch == nil || ch.Generation != s.Generation {
			return nil, stale("select current Changes")
		}
		if _, ok := k.Constituents[id]; ok {
			return nil, invalid("duplicate Change")
		}
		k.Constituents[id] = ch.Revision
		paths = append(paths, ch.Commission.Owned...)
	}
	return paths, nil
}

func (s *state) attach(ctx context.Context, i *v1.Invocation, k *v1.Candidate) error {
	m := k.Submission
	if err := s.verifyInputs(ctx, i, k); err != nil {
		return err
	}
	for id, commit := range k.Constituents {
		ok, e := workspace.Contains(ctx, s.agreement().Repository, k.Revision, commit)
		if e != nil || !ok {
			return stale("assemble retained work from " + id)
		}
		ch := s.change(id)
		if id == i.Subject.Id {
			for _, previous := range s.Candidates {
				if slices.Contains(previous.Submission.Changes, id) {
					k.Previous = previous.Submission.Id
				}
			}
			ch.Revision = k.Revision
		}
		ch.PendingReturn = ""
		ch.Candidate = m.Id
		ch.Phase = "submitted"
	}
	s.Candidates = append(s.Candidates, k)
	return s.containsSources(ctx, k)
}

func (s *state) correct(i *v1.Invocation, m *v1.Correction) error {
	ch := s.change(m.Change)
	f := s.finding(m.Finding)
	if ch == nil || f == nil || ch.Generation != s.Generation {
		return invalid("select a Change and Finding")
	}
	if k := s.candidate(ch.Candidate); i.Role == director && k != nil {
		if r := s.lastReview(k); len(r.GetBlockers()) > 0 && s.failedClosure(r) {
			return s.resumeCorrection(ch, k, r, f)
		}
	}
	if f.Claim != nil {
		return denied("Review routes verified blockers in one batch")
	}
	if f.CorrectionChange != "" && int64(len(f.Dispositions)) == f.DispositionsBeforeCorrection {
		return stale("select an open, unrouted Finding")
	}
	if err := s.prepareCorrection(i, ch, f); err != nil {
		return err
	}
	f.CorrectionChange = m.Change
	f.CorrectionActor = i.Id
	f.DispositionsBeforeCorrection = int64(len(f.Dispositions))
	if i.Role != reviewer {
		s.returnForCorrection(ch, f.Id, "correction")
	}
	return nil
}

func (s *state) prepareCorrection(i *v1.Invocation, ch *v1.Change, f *v1.Finding) error {
	if i.Role == reviewer && (ch.Candidate != i.Subject.Id || !s.reviewFinding(i, f)) {
		return denied("route a Finding on the reviewed Candidate")
	}
	if i.Role == director && s.combination() != nil && s.agreement().DelegateDelivery {
		return s.returnCombination(i, ch, f)
	}
	return nil
}

func (s *state) returnForCorrection(ch *v1.Change, source, cause string) {
	if k := s.candidate(ch.Candidate); k != nil {
		s.correctionBase(ch, k)
	}
	ch.Candidate = ""
	s.inform(ch, source, cause)
}

// A current Candidate can have an accepting Review while local release checks are still pending.
func (s *state) reviewAccepted(k *v1.Candidate) bool {
	return s.current(k) && s.lastReview(k).GetConclusion() == v1.Conclusion_CONCLUSION_ACCEPTED
}

// acceptanceOnly reports that nothing is owed for a Change after acceptance.
func (s *state) acceptanceOnly(ch *v1.Change) bool {
	return !obligation.Publishes(s.agreement(), ch.Commission)
}

// judgedAtAcceptance reports that acceptance returns a Change to the Director,
// also when the Design still owes its publication.
func (s *state) judgedAtAcceptance(ch *v1.Change) bool {
	return ch.Commission.Target == targetAccepted || s.acceptanceOnly(ch)
}

// Review and publication can finish before an Engineer returns from a
// wait. The last relevant return hands the result back to the Director.
// Unrelated Changes can progress independently.
func (s *state) handoff(k *v1.Candidate) {
	acceptance := false
	for _, id := range k.Submission.Changes {
		ch := s.change(id)
		e := s.invocation(ch.Engineer)
		if e.State == running || e.State == queued {
			return
		}
		acceptance = acceptance || s.judgedAtAcceptance(ch)
	}
	if r := s.release(k.Submission.Id); r.GetReleased() {
		// Its Director judges the publication together with its health.
		if completed(r) && s.combination() == nil {
			s.direct(r.Execution, "released "+r.Candidate, k.Revision)
		}
	} else if acceptance {
		s.direct(k.Submission.Id, "accepted", s.agreement().Base)
	}
}

func (s *state) offer(k *v1.Candidate) {
	if s.reviewAccepted(k) {
		published := s.release(k.Submission.Id).GetReleased()
		notifyDirector := published
		for _, id := range k.Submission.Changes {
			ch := s.change(id)
			ch.Phase = accepted
			if published {
				ch.Phase = released
			}
			if !s.contribution(ch) && s.judgedAtAcceptance(ch) {
				notifyDirector = true
			}
		}
		if notifyDirector {
			s.handoff(k)
		}
	}
	s.offerRelease(k)
}

func (s *state) offerRelease(k *v1.Candidate) {
	if !s.publishable(k) {
		return
	}
	r := s.release(k.Submission.Id)
	if r != nil && !routeless(r) {
		if r.Host != "" || r.Execution == "" {
			return
		}
		// Restore a queued request only while its grant still applies. A previous
		// attempt requires reconciliation, even if its result is unknown.
		i := s.invocation(r.Execution)
		if len(r.Attempts) == 0 && i.State == retired && !s.retryRetained(i) {
			s.notify(owner, r.Candidate, "publication authority needed")
		}
		return
	}
	if s.combination() != nil {
		if s.nextShippingCheck(k, s.agreement().Checks) == len(s.agreement().Checks) {
			s.admitRelease(s.combination(), k, s.agreement().Destinations)
		}
		return
	}
	// The repository's shipping lane decides when this Candidate ships, and
	// with what. Without a destination only the owner can move it on.
	destinations := s.destinations(k)
	switch {
	case len(destinations) == 0 || validateDestinations(s.agreement(), k.Submission) != nil:
		s.unauthorized(k)
	case s.inLane():
	case r != nil:
		s.begin(r, k, destinations)
	default:
		s.requestRelease(k, destinations)
	}
}

// unauthorized is what follows for accepted work that may go nowhere yet.
func (s *state) unauthorized(k *v1.Candidate) {
	if s.owesPublication() {
		s.investigate(k)
		return
	}
	s.notify(owner, k.Submission.Id, "publication authority needed")
}

// requestRelease publishes one Candidate at once, by itself.
func (s *state) requestRelease(k *v1.Candidate, destinations []string) {
	i := s.enqueue(shipper, accepted, k.Revision, subject(releaseKind, k.Submission.Id))
	next := &v1.Release{Candidate: k.Submission.Id, Destinations: destinations, Execution: i.Id}
	resume(next, s.planned(k.Submission.Id))
	s.Releases = append(s.Releases, next)
}

func (s *state) grant(ctx context.Context, op string, g *v1.PublicationGrant, now time.Time) error {
	k := s.candidate(g.Candidate)
	record := &v1.GrantRecord{Id: op, Recorded: now.UnixMilli(), Grant: g}
	if g.Revoke {
		if k == nil || len(g.Destinations) == 0 {
			return invalid("name the Candidate and the destinations that lose authority")
		}
		s.Grants = append(s.Grants, record)
		return nil
	}
	if !s.publishable(k) {
		return stale("select an accepted Candidate awaiting publication")
	}
	if len(g.Destinations) == 0 {
		return invalid("name the authorized destinations")
	}
	a := s.agreement()
	if err := validateGrant(&v1.AgreeRequest{Artifact: a.Artifact, Destinations: g.Destinations}); err != nil {
		return err
	}
	s.Grants = append(s.Grants, record)
	if r := s.release(g.Candidate); s.owesPublication() && (r == nil || r.Discovery || !carried(s, r)) {
		s.reach(ctx, k)
		s.renew(s.release(g.Candidate), k)
		return nil
	} else if r != nil {
		return s.regrant(ctx, r, k, g.Destinations)
	}
	if !s.inLane() {
		s.requestRelease(k, g.Destinations)
	}
	return nil
}

// renew carries on with a Release that nobody publishes any more, once the
// owner granted again what it goes to.
func (s *state) renew(r *v1.Release, k *v1.Candidate) {
	if r == nil || routeless(r) || r.Released || r.Failure != "" || len(r.Destinations) == 0 || carried(s, r) ||
		s.inLane() || live(s.invocation(r.Execution)) {
		return
	}
	r.Execution = s.enqueue(shipper, accepted, k.Revision, subject(releaseKind, r.Candidate)).Id
}

func (s *state) regrant(ctx context.Context, r *v1.Release, k *v1.Candidate, destinations []string) error {
	planned := carried(s, r)
	if r.Failure != "" || planned && sameDestinations(r.Destinations, destinations) {
		// The lane offers restored work again once it has a new grant.
		return nil
	}
	if planned {
		if len(r.Attempts) > 0 || s.invocation(r.Execution).GetState() == running {
			if s.owesPublication() {
				// Another Release follows this one to whatever it does not reach.
				return nil
			}
			return stale("the destinations of this Release are frozen, because its publication has begun; " +
				"revoke the grant for a destination to keep it from there, or grant others for a new Candidate")
		}
		// Nothing was written, so the lane selects the work again.
		s.withdraw(r)
		return nil
	}
	prior := s.invocation(r.Execution)
	if prior.State != ended && prior.State != retired {
		return stale("wait for the current publication to end")
	}
	// Keep every attempt, including effects at removed destinations.
	// Only the new grant can authorize further installations.
	r.Destinations = slices.Clone(destinations)
	if r.Released && s.confirmed(ctx, r, "") {
		return nil
	}
	r.Released = false
	for _, id := range k.Submission.Changes {
		s.change(id).Phase = accepted
	}
	r.Execution = s.enqueue(shipper, accepted, k.Revision, subject(releaseKind, r.Candidate)).Id
	return nil
}

// carried reports a Release that a batch or a frozen plan governs.
func carried(s *state, r *v1.Release) bool {
	return r.Host != "" || r.Batch != "" || len(s.record.Rollouts[r.Candidate]) > 0
}

func sameDestinations(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

func (c *Controller) publish(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	out *v1.ActResponse,
) error {
	r := s.release(i.Subject.Id)
	k := s.candidate(i.Subject.Id)
	dest := m.GetPublish()
	planned := r != nil && len(s.record.Rollouts[r.Candidate]) > 0
	if r == nil || r.Released && !planned || r.Host != "" || r.Execution != i.Id || !s.publishable(k) ||
		!slices.Contains(r.Destinations, dest) {
		return denied("publish only the current accepted Candidate to an authorized destination")
	}
	if !isFile(dest) {
		return invalid("only a guarded operation changes " + dest + "; propose it with transition")
	}
	reassessed(r, dest)
	if planned {
		return c.publishRollout(ctx, s, r, k, m, out)
	}
	if _, err := c.permitWrite(ctx, s, r, k, dest, false); err != nil {
		return denied("nothing was written: " + err.Error())
	}
	a := s.agreement()
	target := publication.Target{
		Repository:  a.Repository,
		Revision:    k.Revision,
		Artifact:    a.Artifact,
		Destination: dest,
	}
	effect := &v1.Effect{
		Destination: dest,
		OperationId: m.OperationId,
		UnixMillis:  c.now().UnixMilli(),
		Uncertainty: "awaiting confirmation",
	}
	r.Attempts = append(r.Attempts, effect)
	c.history(s, i.Id, m.OperationId, publicationRequested, dest, i.Subject)
	if failure := c.save(ctx, s); failure != nil {
		return failure
	}
	// Install inspects under the directory lock and reconciles leftovers
	// even when the destination already contains the accepted executable.
	receipt, err := target.Install(ctx)
	effect.Changed = receipt.Changed
	if err != nil {
		effect.Uncertainty = err.Error()
	} else if receipt.Confirmed {
		effect.Confirmed = true
		effect.Digest = receipt.Digest
		effect.Uncertainty = ""
	}
	effect.UnixMillis = c.now().UnixMilli()
	out.Effect = effect
	return nil
}

// A Shipper's own confirmed effect is a historical fact, even if another
// installation follows before return. Recheck receipts from earlier runs
// when relying on them under a fresh grant or on retry.
func (s *state) confirmed(ctx context.Context, r *v1.Release, execution string) bool {
	if s.expects(r) {
		return false
	}
	if len(s.record.Rollouts[r.Candidate]) > 0 || operated(r) {
		return r.Released
	}
	latest := map[string]*v1.Effect{}
	for _, e := range r.Attempts {
		latest[e.Destination] = e
	}
	a := s.agreement()
	for _, dest := range r.Destinations {
		effect := latest[dest]
		if !effect.GetConfirmed() {
			return false
		}
		if execution != "" && slices.ContainsFunc(s.History, func(h *v1.HistoryEntry) bool {
			return h.Actor == execution && h.OperationId == effect.OperationId
		}) {
			continue
		}
		target := publication.Target{
			Repository:  a.Repository,
			Revision:    s.candidate(r.Candidate).Revision,
			Artifact:    a.Artifact,
			Destination: dest,
		}
		receipt, err := target.Inspect(ctx)
		if err != nil || !receipt.Confirmed {
			return false
		}
	}
	return len(r.Destinations) > 0
}

func (s *state) fulfill(i *v1.Invocation, m *v1.Fulfillment) error {
	if m.Explanation == "" {
		return invalid("explain how the result fulfills the agreed Design")
	}
	if err := s.accountedFor(m); err != nil {
		return err
	}
	for _, f := range s.Findings {
		if f.CorrectionChange != "" && int64(len(f.Dispositions)) == f.DispositionsBeforeCorrection {
			return stale("record a disposition for correction " + f.Id)
		}
	}
	for _, other := range s.Invocations {
		if other != i && (other.State == running || other.State == queued) && !s.accountedExecution(m, other) {
			return stale("resolve outstanding execution " + other.Id)
		}
	}
	m.Explanation, _ = capture.Prose(m.Explanation)
	m.Limitations, _ = capture.Prose(m.Limitations)
	for _, entry := range m.Accounted {
		entry.Explanation, _ = capture.Prose(entry.Explanation)
	}
	s.Delivered = m
	s.retireQueued()
	return nil
}

func (s *state) validateReleases(m *v1.Fulfillment) error {
	for _, id := range m.Releases {
		r := s.release(id)
		if r == nil || !r.Released {
			return stale("confirm Release " + id)
		}
		if !completed(r) {
			return stale("wait for the health of Release " + id)
		}
	}
	return nil
}

func (s *state) accountedFor(m *v1.Fulfillment) error {
	if err := s.validateReleases(m); err != nil {
		return err
	}
	if err := s.established(m); err != nil {
		return err
	}
	// A grant permits destinations. Each Release names the actual commitments.
	if err := s.reconciled(m); err != nil {
		return err
	}
	hasResult := len(m.Releases) > 0
	for _, ch := range s.Changes {
		if ch.Generation != s.Generation || omitted(m, ch.Commission.Id) {
			continue
		}
		if s.acceptanceOnly(ch) && s.reviewAccepted(s.candidate(ch.Candidate)) {
			hasResult = true
			continue
		}
		if slices.Contains(m.Releases, ch.Candidate) {
			if !s.reviewAccepted(s.candidate(ch.Candidate)) {
				return stale("confirm current Review for " + ch.Candidate)
			}
			continue
		}
		if s.release(ch.Candidate).GetReleased() {
			return stale(
				"include confirmed Release " + ch.Candidate + " in releases or account for Change " + ch.Commission.Id,
			)
		}

		return stale(
			"account for Change " + ch.Commission.Id + ", seek a publication grant or set its target to Accepted if publication is unnecessary",
		)
	}
	if !hasResult {
		return stale("identify delivered software or accepted work")
	}
	return s.supported(m)
}

func (s *state) supported(m *v1.Fulfillment) error {
	for _, id := range m.Observations {
		if !slices.ContainsFunc(s.Observations, func(o *v1.Observation) bool { return o.Id == id }) {
			return invalid("cite recorded observations")
		}
	}
	return nil
}

func (s *state) retryReview(i *v1.Invocation, id string) error {
	k := s.candidate(id)
	if !s.applicable(k) ||
		i.Role != director && (i.Role != engineer || !slices.Contains(k.Submission.Changes, i.Subject.Id)) {
		return denied("select a current Candidate in your commission")
	}
	r := s.lastReview(k)
	if !s.agreement().SingleReviewer || r.GetStage() != "" {
		return stale("bounded Review cannot refresh discovery, inspect its gap")
	}
	if r == nil || s.invocation(r.Execution).Stopped {
		return stale("select an inconclusive or failed Review")
	}
	if r.Conclusion == v1.Conclusion_CONCLUSION_CHANGES_REQUESTED && i.Role == engineer {
		return s.reconsider(i, k, s.invocation(r.Execution))
	}
	return s.retry(r.Execution)
}

// A correction can dispute a Finding on the exact submission. Restore only
// that Engineer's link and check every other contributor is still current.
func (s *state) reconsider(i *v1.Invocation, k *v1.Candidate, prior *v1.Invocation) error {
	ch := s.change(i.Subject.Id)
	author := s.invocation(prior.Recipient)
	if ch.Candidate != "" || ch.Revision != k.Revision || k.Generation != s.Generation ||
		author.Subject.Id != ch.Commission.Id || author.CommissionVersion != ch.CommissionVersion {
		return stale("submit the current work for Review")
	}
	ch.Candidate = k.Submission.Id
	if !s.current(k) || !s.responsible(prior) {
		return stale("assemble the current contributions for Review")
	}
	s.resume(prior, "retry")
	return nil
}

func (s *state) lastReview(k *v1.Candidate) *v1.Review {
	return records.LatestReview(s.Design, k)
}

func (s *state) reviewFinding(i *v1.Invocation, f *v1.Finding) bool {
	author := s.invocation(f.Actor)
	return author != nil && author.Role == reviewer && author.Subject.Id == i.Subject.Id
}

func validateDestinations(a *v1.AgreeRequest, m *v1.Submission) error {
	for n, dest := range m.Destinations {
		if !slices.Contains(a.Destinations, dest) || slices.Contains(m.Destinations[:n], dest) {
			return denied("select distinct authorized destinations")
		}
	}
	return nil
}

func (s *state) verifyInputs(ctx context.Context, i *v1.Invocation, k *v1.Candidate) error {
	if len(k.Constituents) == 1 {
		return nil
	}
	inputs := make([]workspace.Input, 0, len(k.Constituents)-1)
	for id, rev := range k.Constituents {
		if id != i.Subject.Id {
			if rev == "" {
				return stale("wait for retained work from " + id)
			}
			inputs = append(inputs, workspace.Input{Commit: rev, Owned: s.change(id).Commission.Owned})
		}
	}
	if err := workspace.VerifyAssembly(
		ctx,
		s.agreement().Repository,
		k.Submission.Base,
		k.Revision,
		s.owned(i),
		inputs,
	); err != nil {
		return invalid(err.Error())
	}
	return nil
}

// integrated distinguishes a completed merge from a submission whose
// worker is still running. Source acceptance and check receipts are
// revalidated by authorizeCombination before publication.
func (s *state) integrated(k *v1.Candidate) bool {
	if s.combination() == nil || !s.current(k) || len(s.Reviews) != 0 || len(k.Sources) == 0 {
		return false
	}
	ch := s.change(combinationChange)
	return ch.GetCandidate() == k.Submission.Id && ch.Revision == k.Revision &&
		(ch.Phase == accepted || ch.Phase == released)
}

func (s *state) publishable(k *v1.Candidate) bool {
	if !s.integrated(k) && !s.reviewAccepted(k) {
		return false
	}
	for _, id := range k.Submission.Changes {
		if s.acceptanceOnly(s.change(id)) {
			return false
		}
	}
	return true
}

// A prior change can be outside the amended intent. A partial installation
// remains a fact even after its Candidate was superseded. The Director
// explains the treatment of each without changing any historical verdict.
func (s *state) reconciled(m *v1.Fulfillment) error {
	outstanding := make(map[v1.SubjectKind]map[string]bool)
	outstanding[assignmentKind] = s.openAssignments(m)
	outstanding[changeKind] = map[string]bool{}
	outstanding[releaseKind] = s.unfinishedReleases()
	waits, aliases := s.outstandingWaits(m)
	outstanding[waitKind] = waits
	for _, ch := range s.Changes {
		if ch.Generation != s.Generation || omitted(m, ch.Commission.Id) {
			outstanding[changeKind][ch.Commission.Id] = true
		}
	}
	for _, entry := range m.Accounted {
		ids := outstanding[entry.Subject.GetKind()]
		id := entry.Subject.GetId()
		if entry.Subject.GetKind() == waitKind && !ids[id] && aliases[id] != "" {
			id = aliases[id]
		}
		if entry.Explanation == "" {
			return invalid("explain the treatment of " + id)
		}
		if !ids[id] && !s.knownAccounting(entry.Subject) {
			return invalid("identify a recorded Change, Assignment, Release or wait by ID")
		}

		delete(ids, id)
	}
	var missing []string
	for kind, ids := range outstanding {
		for id := range ids {
			missing = append(missing, kind.String()+" "+id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	slices.Sort(missing)
	return stale("account for " + strings.Join(missing, ", ") + " in fulfillment with a subject and explanation")
}

// unfinishedReleases are the Candidates whose latest Release has not finished,
// or has a claim that is not met. A Director can still judge that the Design is
// fulfilled, but says why.
func (s *state) unfinishedReleases() map[string]bool {
	out := map[string]bool{}
	for _, r := range s.Releases {
		if (!r.Released || len(assurance.Outstanding(r)) > 0) && !r.Discovery && s.release(r.Candidate) == r {
			out[r.Candidate] = true
		}
	}
	return out
}

func (s *state) knownAccounting(sub *v1.Subject) bool {
	switch sub.GetKind() {
	case releaseKind:
		return s.release(sub.Id) != nil
	case assignmentKind:
		return s.assignment(sub.Id) != nil
	case changeKind:
		return s.change(sub.Id) != nil
	case waitKind:
		return slices.ContainsFunc(s.Waits, func(w *v1.Dependency) bool { return w.OperationId == sub.Id })
	default:
		return false
	}
}

// retain records an explicit judgment about unchanged work. The Candidate,
// Review and check observations keep the generations they actually examined.
func (s *state) retain(ctx context.Context, a *v1.Accounting) error {
	if a.Subject.GetKind() == changeKind {
		return s.retainChange(a)
	}
	k := s.candidate(a.Subject.GetId())
	if a.Subject.GetKind() != candidateKind || k == nil || k.Generation >= s.Generation || a.Explanation == "" {
		return invalid("select an earlier Candidate and explain why its assessment still applies")
	}
	old, now := s.Agreements[k.Generation-1], s.agreement()
	if k.Submission.Base != now.Base || old.Artifact != now.Artifact {
		return stale("base or artifact changed; submit for renewed assessment")
	}
	k.RetainedGeneration = s.Generation
	if !s.reviewAccepted(k) {
		return stale("select an independently accepted Candidate still representing its Changes")
	}
	phase := accepted
	for _, id := range k.Submission.Changes {
		ch := s.change(id)
		prior := ch.Generation
		ch.Generation = s.Generation
		ch.Phase = phase
		if s.release(k.Submission.Id).GetReleased() {
			ch.Phase = released
		}
		if prior != s.Generation {
			s.retainWorker(ch, s.invocation(ch.Engineer), prior)
		}
		s.contribution(ch)
	}
	s.offerRelease(k)
	if r := s.release(k.Submission.Id); r != nil && !routeless(r) {
		// The amendment can authorize or require other destinations.
		s.reach(ctx, k)
	}
	return nil
}

func omitted(m *v1.Fulfillment, id string) bool {
	return slices.ContainsFunc(m.Accounted, func(entry *v1.Accounting) bool {
		return entry.Subject.GetKind() == changeKind && entry.Subject.Id == id
	})
}

// A retry reconciles the original Release. Retaining the software cannot
// revive publication authority removed by an amendment.
func (s *state) retryRetained(i *v1.Invocation) bool {
	r := s.release(i.Subject.Id)
	if s.Execution != active || r == nil || r.Released || r.Host != "" || r.Execution != i.Id ||
		i.State != ended && i.State != retired ||
		!s.publishable(s.candidate(i.Subject.Id)) {
		return false
	}
	for _, d := range r.Destinations {
		if !slices.Contains(s.agreement().Destinations, d) {
			return false
		}
	}
	s.resume(i, "retry")
	return r.Execution != i.Id
}

func (s *state) openAssignments(m *v1.Fulfillment) map[string]bool {
	ids := map[string]bool{}
	for _, a := range s.Assignments {
		i := s.invocation(a.Execution)
		if i != nil && (i.State == queued || i.State == running) && s.currentRecipient(i) && s.responsible(i) &&
			!omitted(m, a.Change) {
			ids[a.Brief.Id] = true
		}
	}
	return ids
}

func (s *state) accountedExecution(m *v1.Fulfillment, i *v1.Invocation) bool {
	if i.GetReviewTask().GetDraft() != "" || !s.currentRecipient(i) || !s.responsible(i) {
		return true
	}
	switch i.Role {
	case engineer:
		return omitted(m, i.Subject.Id)
	case reviewer:
		for _, id := range s.candidate(i.Subject.Id).Submission.Changes {
			if !omitted(m, id) {
				return false
			}
		}
		return true
	case implementer:
		return true // reconciled requires the Assignment or its Change to be accounted for
	default:
		return false
	}
}

// An event can satisfy multiple requests. Use each operation's identity
// to account for a wait, allowing the event name when unambiguous.
func (s *state) outstandingWaits(m *v1.Fulfillment) (map[string]bool, map[string]string) {
	aliases := map[string]string{}
	waits := map[string]bool{}
	for _, w := range s.Waits {
		i := s.invocation(w.Recipient)
		if !pendingWait(w) || !s.currentRecipient(i) || !s.responsible(i) {
			continue
		}
		if (i.Role == engineer || i.Role == reviewer) && s.accountedExecution(m, i) ||
			i.Role == director && omitted(m, w.Reason.Change) {
			continue
		}
		id := cmp.Or(w.OperationId, w.Reason.Event)
		waits[id] = true
		if _, exists := aliases[w.Reason.Event]; exists {
			aliases[w.Reason.Event] = ""
		} else {
			aliases[w.Reason.Event] = id
		}
	}
	return waits, aliases
}

// Keep the reviewed tree as the correction base. A later contribution
// belongs beside it for comparison, even on a host with a fresh Git store.
func (s *state) correctionBase(ch *v1.Change, k *v1.Candidate) {
	ch.Revision = k.Revision
	e := s.invocation(ch.Engineer)
	if e.GetStatus() == ready && e.State == ended && !e.Stopped && !e.OutsideScope && e.Fault == "" &&
		e.Generation == ch.Generation && e.CommissionVersion == ch.CommissionVersion &&
		e.Revision != "" && e.Revision != k.Revision && e.Revision != k.Constituents[ch.Commission.Id] {
		ch.PendingReturn = e.Id
	}
}
