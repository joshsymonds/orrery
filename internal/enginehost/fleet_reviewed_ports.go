package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/store"
)

// ErrReviewedAuthority means reviewed proof authority is absent or incomplete.
// No callback runs and no execution begins.
var ErrReviewedAuthority = errors.New("reviewed proof authority is incomplete")

// ErrReviewedSubstitution means the reopened occurrence, its source, its
// generation or its prior placement is not the one the selector recorded.
var ErrReviewedSubstitution = errors.New("reviewed proof occurrence does not match its selector")

// ReviewedIdentity names the original occurrence. Each field is an opaque
// identity compared exactly. Serializing it grants nothing by itself.
type ReviewedIdentity struct {
	Work        string `json:"work"`
	Generation  uint64 `json:"generation"`
	Request     string `json:"request"`
	Capture     string `json:"capture"`
	Manifest    string `json:"manifest"`
	Selection   string `json:"selection"`
	Arrival     string `json:"arrival"`
	Reviewed    string `json:"reviewed"`
	Environment string `json:"environment"`
}

// ReviewedLaunch is the candidate side. The candidate revision may differ from
// the reviewed source without changing the occurrence. Argv is the approved
// argv; Launch is the private envelope identity. Neither is a route.
type ReviewedLaunch struct {
	Candidate string   `json:"candidate"`
	Argv      []string `json:"argv"`
	Launch    string   `json:"launch"`
}

// ArgvIdentity digests only the approved argv.
func (l ReviewedLaunch) ArgvIdentity() string {
	return signalIdentity(append([]string{argvPart}, l.Argv...)...)
}

// EnvelopeIdentity digests the candidate revision and private launch identity,
// never the argv, so either can change without moving the other.
func (l ReviewedLaunch) EnvelopeIdentity() string {
	return signalIdentity("envelope", l.Candidate, l.Launch)
}

// ReviewedSelector is the durable record that lets the original occurrence
// survive restart. It holds no callback, secret or unapproved bytes. Authority
// is the unexported reservation, set only by ReviewedPorts.Open after a live
// reopen, so a restored selector is unauthorized until reopened.
type ReviewedSelector struct {
	Identity ReviewedIdentity `json:"identity"`
	Launch   ReviewedLaunch   `json:"launch"`

	reservation *ReviewedReservation
}

// ReviewedReservation is the authenticated reservation and its exact source. Outputs are the approved outputs the
// reservation authorizes, with their private members and bounds. They are authority, never serialized, and only Open's
// reopened reservation carries them into the selector.
type ReviewedReservation struct {
	Selector ReviewedSelector
	Source   string
	Outputs  []fleettransport.ReviewedOutput

	// exchange is the managed projectExchange the reopened check resolved: its recipe request and the proof identity it
	// preserves. It is private to this process, never serialized, and set only by ReviewedProducer.Reopen.
	exchange projectExchange

	// occurrence is the live occurrence the producer rebuilt from the reserved check before placement. It is private to this
	// process, never serialized, and set only by ReviewedProducer.Reopen.
	occurrence *FleetInvocation
}

// ReviewedPlacement is the checkpointed placement of one generation.
type ReviewedPlacement struct {
	Generation uint64
	Grant      string
	Host       string
	Attempt    string
}

// ReviewedGrant is a validated grant to checkpoint before any effect.
type ReviewedGrant struct {
	Selector  ReviewedSelector
	Placement ReviewedPlacement
}

// ReviewedCommit is a verified return. Receipt is its digest and Imported the whole verified return, so a binding can compare
// the digest, the committed result and request, and the fence with the durable placement.
type ReviewedCommit struct {
	Selector ReviewedSelector
	Receipt  string
	Imported ReviewedImported
}

// ReviewedPorts are narrow callbacks supplied at composition. Origin's
// ProofCheckStore and physicalCheck adapt to them there; this boundary does not
// import the proof package. The zero value has no authority.
//
// Bind checks a verified return against the durable placement before its evidence is accepted. Consume runs after the
// evidence is accepted and must record nothing new: it re-checks the same binding, so a placement that moved in between is
// refused, and a replay of the same return is accepted again.
type ReviewedPorts struct {
	Reopen        func(context.Context, ReviewedSelector) (ReviewedReservation, error)
	Compare       func(context.Context, ReviewedSelector, ReviewedPlacement) error
	Checkpoint    func(context.Context, ReviewedGrant) error
	VerifyReclaim func(context.Context, ReviewedSelector, ReviewedPlacement) error
	Bind          func(context.Context, ReviewedCommit) error
	Consume       func(context.Context, ReviewedCommit) error
}

func (p ReviewedPorts) complete() bool {
	return p.Reopen != nil && p.Compare != nil && p.Checkpoint != nil && p.VerifyReclaim != nil && p.Bind != nil &&
		p.Consume != nil
}

// authorized reports whether this selector was reopened in this process.
func (s ReviewedSelector) authorized() bool {
	return s.reservation != nil
}

func (id ReviewedIdentity) complete() bool {
	return id.Work != "" && id.Generation > 0 && id.Request != "" && id.Capture != "" && id.Manifest != "" &&
		id.Selection != "" && id.Arrival != "" && id.Reviewed != "" && id.Environment != ""
}

// Open reopens the authenticated reservation and its exact source before any
// physical row exists. The reopened occurrence must match the selector.
func (p ReviewedPorts) Open(ctx context.Context, sel ReviewedSelector) (ReviewedSelector, error) {
	if !p.complete() || !sel.Identity.complete() || sel.Launch.Candidate == "" || sel.Launch.Launch == "" {
		return ReviewedSelector{}, ErrReviewedAuthority
	}
	reservation, err := p.Reopen(ctx, sel)
	if err != nil {
		return ReviewedSelector{}, fmt.Errorf("reopen reviewed reservation: %w", err)
	}
	got := reservation.Selector
	if got.Identity != sel.Identity || !sameLaunch(got.Launch, sel.Launch) ||
		reservation.Source != sel.Identity.Reviewed {
		return ReviewedSelector{}, ErrReviewedSubstitution
	}
	sel.reservation = &reservation
	return sel, nil
}

// Resume compares a prior placement with the selector's generation before the
// store checks it. An unauthorized selector cannot resume.
func (p ReviewedPorts) Resume(ctx context.Context, sel ReviewedSelector, prior ReviewedPlacement) error {
	if !p.complete() || !sel.authorized() {
		return ErrReviewedAuthority
	}
	if prior.Generation != sel.Identity.Generation {
		return ErrReviewedSubstitution
	}
	if err := p.Compare(ctx, sel, prior); err != nil {
		return fmt.Errorf("compare reviewed placement: %w", err)
	}
	return nil
}

// Record checkpoints a validated grant for the selector's generation.
func (p ReviewedPorts) Record(ctx context.Context, sel ReviewedSelector, placement ReviewedPlacement) error {
	if !p.complete() || !sel.authorized() {
		return ErrReviewedAuthority
	}
	if placement.Generation != sel.Identity.Generation {
		return ErrReviewedSubstitution
	}
	if err := p.Checkpoint(ctx, ReviewedGrant{Selector: sel, Placement: placement}); err != nil {
		return fmt.Errorf("checkpoint reviewed grant: %w", err)
	}
	return nil
}

// Reclaim verifies a placement recovered from the broker before reuse.
func (p ReviewedPorts) Reclaim(ctx context.Context, sel ReviewedSelector, placement ReviewedPlacement) error {
	if !p.complete() || !sel.authorized() {
		return ErrReviewedAuthority
	}
	if placement.Generation != sel.Identity.Generation {
		return ErrReviewedSubstitution
	}
	if err := p.VerifyReclaim(ctx, sel, placement); err != nil {
		return fmt.Errorf("verify reclaimed placement: %w", err)
	}
	return nil
}

// Accept binds a verified return to the durable placement before any of its evidence is accepted. A refused binding means the
// consumer never runs.
func (p ReviewedPorts) Accept(ctx context.Context, sel ReviewedSelector, imported ReviewedImported) error {
	if !p.complete() || !sel.authorized() {
		return ErrReviewedAuthority
	}
	if imported.Digest == "" {
		return ErrReviewedSubstitution
	}
	if err := p.Bind(ctx, ReviewedCommit{Selector: sel, Receipt: imported.Digest, Imported: imported}); err != nil {
		return fmt.Errorf("bind verified return: %w", err)
	}
	return nil
}

// Commit consumes one verified return for the selector after its evidence was accepted. It is called once per import; a
// replay of the same return reaches it again with the same digest.
func (p ReviewedPorts) Commit(ctx context.Context, sel ReviewedSelector, imported ReviewedImported) error {
	if !p.complete() || !sel.authorized() {
		return ErrReviewedAuthority
	}
	if imported.Digest == "" {
		return ErrReviewedSubstitution
	}
	if err := p.Consume(ctx, ReviewedCommit{Selector: sel, Receipt: imported.Digest, Imported: imported}); err != nil {
		return fmt.Errorf("consume reviewed exchange: %w", err)
	}
	return nil
}

func sameLaunch(a, b ReviewedLaunch) bool {
	return a.Candidate == b.Candidate && a.Launch == b.Launch && slices.Equal(a.Argv, b.Argv)
}

// ReviewedPorts supplies the reviewed ports of this coordinator's durable ledger. Authority comes only from a durable stage
// reservation that holds the selector's exact work and generation. Reopen delegates to the reviewed producer. Checkpoint,
// Compare and VerifyReclaim verify the placement the check's bind already made durable. Bind and Consume verify the verified
// return against that same durable placement, its committed attempt and request, and its digest; they record nothing. A nil
// coordinator, or one without the ledger, the physical executor or the origins, supplies zero ports, so no reviewed work is
// admitted.
func (p *ProofCoordinator) ReviewedPorts(origins FleetOrigins) ReviewedPorts {
	if p == nil {
		return ReviewedPorts{}
	}
	physical, ok := p.Services.Executor.(*ProofPhysical)
	st, stOK := p.Ledger.(*store.Store)
	if !ok || physical == nil || physical.Store == nil || !stOK || st == nil || origins == nil {
		return ReviewedPorts{}
	}
	verify := func(ctx context.Context, sel ReviewedSelector, placement ReviewedPlacement) error {
		held, err := reviewedStageOf(ctx, st, physical, sel.Identity)
		if err != nil {
			return err
		}
		return reviewedDurable(ctx, physical, held, sel, placement)
	}
	bound := func(ctx context.Context, c ReviewedCommit) error {
		return reviewedBound(ctx, st, physical, c.Selector, c.Imported)
	}
	return ReviewedPorts{
		Reopen: func(ctx context.Context, sel ReviewedSelector) (ReviewedReservation, error) {
			held, err := reviewedStageOf(ctx, st, physical, sel.Identity)
			if err != nil {
				return ReviewedReservation{}, err
			}
			return ReviewedProducer{Physical: physical, Run: held.auth, Origins: origins}.Reopen(ctx, sel)
		},
		Checkpoint: func(ctx context.Context, grant ReviewedGrant) error {
			return verify(ctx, grant.Selector, grant.Placement)
		},
		Compare:       verify,
		VerifyReclaim: verify,
		Bind:          bound,
		Consume:       bound,
	}
}
