package grants

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// FleetWakeMember signals new demand for an admission ruling.
const FleetWakeMember FleetWakeReason = "member admission"

// WaitWarden means that a request has no permission to reserve resources.
const WaitWarden WaitReason = "awaiting Warden"

// MemberPlace deliberately omits the launch address and private permit.
type MemberPlace struct {
	Machine string `json:"machine"`
	Runner  string `json:"runner,omitempty"`
}

// MemberOffer describes one live request and its authorized destinations.
type MemberOffer struct {
	Subscribers int64      `json:"subscribers,omitempty"`
	DemandSince *time.Time `json:"oldestSubscriber,omitempty"`
	RequestID   string     `json:"requestId"`
	Workload    string     `json:"workload,omitempty"`
	Program     string     `json:"program,omitempty"`

	Submitted   *fleetv1.FleetDimensions `json:"submitted,omitempty"`
	PriorActual *fleetv1.FleetDimensions `json:"priorActual,omitempty"`
	PriorWall   *int64                   `json:"priorWallUsec,omitempty"`
	PriorCPU    *int64                   `json:"priorCpuUsec,omitempty"`
	Token       string                   `json:"offerId"`
	Project     string                   `json:"project"`
	Origin      string                   `json:"origin"`
	Kind        Kind                     `json:"kind"`
	Since       time.Time                `json:"since"`
	Expected    Expectation              `json:"expected"`
	Places      []MemberPlace            `json:"places"`
}

// MemberDecision selects a one-based place or keeps the caller waiting or denied.
type MemberDecision struct {
	Token   string `json:"offerId"`
	Choice  string `json:"choice"`
	Reason  string `json:"reason"`
	Place   int    `json:"place"`
	Seconds int    `json:"seconds"`
}

// One offer belongs to one attached stream. It cannot survive requeue,
// cancellation, a change of routes or size, or a daemon restart.
type memberReview struct {
	order    uint64
	token    string
	places   []Candidate
	expected Expectation
	approved int
	stop     func() bool
	deferred string
}

func (r *memberReview) clear() {
	if r.stop != nil {
		r.stop()
	}
	*r = memberReview{}
}

func (b *Broker) memberRequest(e *waiter) bool {
	host := b.hostOr(e.req.Host)
	_, registered := b.hosts[host]
	return b.memberAdmission && registered && host != b.host
}

func (b *Broker) memberViewLocked(w *Waiting, e *waiter) {
	if !b.memberRequest(e) {
		return
	}
	r := &e.review
	if r.expected != w.Expected || !slices.Equal(r.places, w.Candidates) || w.awaitingCapacity() {
		// A deferral grants no authority. Keep its wake and install the
		// current facts for the next offer. An approval or outstanding
		// token, in contrast, is bound to the exact facts offered.
		if r.stop == nil {
			if r.token != "" || r.approved != 0 {
				b.logger.Info("Warden member review invalidated", "request", cmp.Or(e.req.SignalID, e.id),
					"approved", r.approved != 0, "estimate_changed", r.expected != w.Expected,
					"routes_changed", !slices.Equal(r.places, w.Candidates), "pending_capacity", w.awaitingCapacity())
			}
			r.clear()
		}
		r.expected = w.Expected
		r.places = slices.Clone(w.Candidates)
	}
	w.needsReview = r.approved == 0
	if !w.needsReview && len(w.Candidates) > 0 {
		w.Candidates = w.Candidates[r.approved-1 : r.approved]
	}
}

func (b *Broker) notifyMembersLocked() {
	if !b.memberAdmission || b.fleetWake.wake == nil {
		return
	}
	var facts fleetFacts
	for _, e := range b.waiting {
		r := &e.review
		if e.unattached || e.reason != WaitWarden || r.token != "" || r.stop != nil {
			continue
		}
		if b.sampleHost != nil && len(b.unsampledOfLocked(e)) > 0 {
			continue
		}
		b.memberOfferSeq++
		r.order = b.memberOfferSeq
		r.token = rand.Text()
		if len(facts.reasons) == 0 {
			facts.add(FleetWakeMember, "Member work needs a ruling")
		}
	}
	b.wakeFleetLocked(facts)
}

// MemberOffers snapshots decisions in offer order. A deferred request
// returning to Warden goes behind unreviewed offers. Resource ordering and
// the original queue time shown to the judge stay unchanged.
func (b *Broker) MemberOffers() []MemberOffer {
	b.mu.Lock()
	defer b.mu.Unlock()
	pending := make([]*waiter, 0, len(b.waiting))
	for _, e := range b.waiting {
		if e.review.token != "" && !e.unattached {
			pending = append(pending, e)
		}
	}
	slices.SortStableFunc(pending, func(a, c *waiter) int { return cmp.Compare(a.review.order, c.review.order) })
	if len(pending) == 0 {
		return nil
	}
	offers := make([]MemberOffer, 0, len(pending))
	for _, e := range pending {
		origin := b.hostOr(e.req.Host)
		offer := MemberOffer{
			RequestID: cmp.Or(e.req.SignalID, e.id),
			Workload:  e.req.Provenance.GetWorkload(),
			Token:     e.review.token,
			Project:   e.req.Project,
			Origin:    origin,
			Kind:      e.req.Kind,
			Since:     e.queuedAt,
			Expected:  e.expected,
		}
		offer.Submitted = proto.CloneOf(e.req.Submitted)
		if len(e.req.Prior) > 0 {
			offer.addPrior(e.req.Prior[0])
		}
		if len(e.req.Command) > 0 {
			offer.Program = filepath.Base(e.req.Command[0])
		}
		for _, p := range e.review.places {
			offer.Places = append(offer.Places, MemberPlace{Machine: p.Machine, Runner: p.Runner})
		}
		if len(offer.Places) == 0 {
			offer.Places = []MemberPlace{{Machine: origin}}
		}
		offers = append(offers, offer)
	}
	return offers
}

func (o *MemberOffer) addPrior(prior *fleetv1.FleetFeedback) {
	o.PriorActual = proto.CloneOf(prior.GetActual())
	readings := prior.GetReadings()
	if readings == nil {
		return
	}
	if readings.WallUsec != nil {
		o.PriorWall = proto.Int64(readings.GetWallUsec())
	}
	if readings.CpuUsec != nil {
		o.PriorCPU = proto.Int64(readings.GetCpuUsec())
	}
}

// Valid checks the decision against the number of places offered.
func (d MemberDecision) Valid(n int) bool {
	if strings.TrimSpace(d.Reason) == "" || d.Token == "" {
		return false
	}
	switch d.Choice {
	case "approve":
		return d.Place > 0 && d.Place <= n && d.Seconds == 0
	case "deny":
		return d.Place == 0 && d.Seconds == 0
	case "wait":
		return d.Place == 0 && d.Seconds > 0 && int64(d.Seconds) <= int64((1<<63-1)/time.Second)
	}
	return false
}

// DecideMembers applies current decisions together, then rechecks placements under lock.
func (b *Broker) DecideMembers(ctx context.Context, decisions []MemberDecision) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("member ruling cancelled: %w", err)
	}
	ctx = context.WithoutCancel(ctx)
	byToken := map[string]*waiter{}
	for _, e := range b.waiting {
		if !e.unattached {
			byToken[e.review.token] = e
		}
	}
	var stale bool
	for _, d := range decisions {
		e := byToken[d.Token]
		if e == nil || !d.Valid(max(1, len(e.review.places))) {
			stale = true
			continue
		}
		delete(byToken, d.Token)
		b.logger.InfoContext(ctx, "Warden member ruling applied",
			"request", cmp.Or(e.req.SignalID, e.id), "offer", d.Token, "origin", b.hostOr(e.req.Host),
			"choice", d.Choice, "place", d.Place, "seconds", d.Seconds)
		r := &e.review
		r.token = ""
		switch d.Choice {
		case "approve":
			r.approved = d.Place
		case "deny":
			b.failLocked(ctx, e, fmt.Errorf("%w: %w: %s", ErrRefused, ErrMemberDenied, d.Reason))
		case "wait":
			r.deferred = d.Token
			r.stop = b.afterFunc(time.Duration(d.Seconds)*time.Second, func() { b.revisit(e, d.Token) })
		}
	}
	b.settleLocked(ctx)
	if stale {
		return errors.New("stale or invalid Warden decision")
	}
	return nil
}

func (b *Broker) revisit(e *waiter, token string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.closed && e.review.stop != nil && e.review.deferred == token {
		e.review.stop = nil
		e.review.deferred = ""
		b.logger.Info("Warden member deferral elapsed", "request", cmp.Or(e.req.SignalID, e.id), "offer", token)
		b.notifyMembersLocked()
	}
}

// ErrMemberDenied distinguishes an explicit Warden decision from a lost grant.
var ErrMemberDenied = errors.New("request denied by Warden")
