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
	AfterGrant string `json:"afterGrant,omitempty"`
	Machine    string `json:"machine"`
	Runner     string `json:"runner,omitempty"`
}

// MemberOffer describes one live request and its authorized destinations.
type MemberOffer struct {
	Series       [][]string `json:"-"`
	LimitSeconds int64      `json:"limitSeconds,omitempty"`
	Deferrals    int        `json:"-"`
	LastWait     string     `json:"-"`
	Due          time.Time  `json:"-"`
	Subscribers  int64      `json:"subscribers,omitempty"`
	DemandSince  *time.Time `json:"oldestSubscriber,omitempty"`
	RequestID    string     `json:"requestId"`
	Workload     string     `json:"workload,omitempty"`
	Program      string     `json:"program,omitempty"`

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
	series      bool // This token can only lose the series it initially offered.
	rejection   string
	conditions  map[int]*Grant
	after       *Grant
	conditional int
	changed     bool
	deferrals   int
	lastWait    string
	due         time.Time
	pack        bool
	order       uint64
	token       string
	places      []Candidate
	expected    Expectation
	approved    int
	stop        func() bool
	deferred    string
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
		b.revokeSeriesLocked(e.series)
		// A deferral grants no authority. Keep its wake and install the
		// current facts for the next offer. An approval or outstanding
		// token, in contrast, is bound to the exact facts offered.
		if r.stop == nil || r.after != nil {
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
	if r.approved == 0 {
		w.memberWait = WaitWarden
	}
	w.Admitted = w.Admitted || r.pack
	b.seriesViewLocked(w, e)
	if e.series != nil {
		return
	}
	if r.approved != 0 && len(w.Candidates) > 0 {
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
		if e.series != nil || e.unattached || e.reason != WaitWarden || r.token != "" || r.stop != nil {
			continue
		}
		if b.sampleHost != nil && len(b.unsampledOfLocked(e)) > 0 {
			continue
		}
		b.memberOfferSeq++
		r.order = b.memberOfferSeq
		r.changed = false
		r.token = rand.Text()
		r.series = b.seriesAvailable(e)
		b.bindConditionsLocked(e)
		if len(facts.reasons) == 0 {
			facts.add(FleetWakeMember, "Member work needs a ruling")
		}
	}
	b.wakeFleetLocked(facts)
}

// MemberOffers snapshots due reconsiderations first, then unseen offers. Resource ordering and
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
	slices.SortStableFunc(pending, memberOrder)
	if len(pending) == 0 {
		return nil
	}
	offers := make([]MemberOffer, 0, len(pending))
	for _, e := range pending {
		origin := b.hostOr(e.req.Host)
		offer := MemberOffer{
			Deferrals: e.review.deferrals, LastWait: e.review.lastWait, Due: e.review.due,
			RequestID: cmp.Or(e.req.SignalID, e.id),
			Workload:  e.req.Provenance.GetWorkload(),
			Token:     e.review.token,
			Project:   e.req.Project,
			Origin:    origin,
			Kind:      e.req.Kind,
			Since:     e.queuedAt,
			Expected:  e.expected,
		}
		e.review.series = e.review.series && b.seriesAvailable(e)
		if e.review.series {
			offer.Series = cloneCommands(append([][]string{e.req.Command}, e.req.Related...))
			offer.LimitSeconds = int64(e.req.Limit / time.Second)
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
		for place, g := range e.review.conditions {
			offer.Places[place-1].AfterGrant = g.ID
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
	case "approve", memberFast, memberRequired, memberPack:
		return d.Place > 0 && d.Place <= n && d.Seconds == 0
	case memberAfter, memberSeries:
		return d.Place > 0 && d.Place <= n && d.Seconds > 0 && int64(d.Seconds) <= int64((1<<63-1)/time.Second)
	case "deny":
		return d.Place == 0 && d.Seconds == 0
	case "wait":
		return d.Place == 0 && d.Seconds > 0 && int64(d.Seconds) <= int64((1<<63-1)/time.Second)
	}
	return false
}

// Allows checks origin-only rulings against the exact place offered.
func (d MemberDecision) Allows(origin string, places []MemberPlace) bool {
	if !d.Valid(len(places)) {
		return false
	}
	if d.Choice == memberAfter {
		return places[d.Place-1].AfterGrant != ""
	}
	if d.Choice != memberFast && d.Choice != memberRequired && d.Choice != memberSeries {
		return true
	}
	return origin != "" && places[d.Place-1].Machine == origin && places[d.Place-1].Runner == ""
}

// RetainMemberRejection explains an unresolved page to the waiting callers.
// Token matching keeps a replacement request from inheriting the old failure.
// This neither settles the queue nor changes the wait used for admission.
func (b *Broker) RetainMemberRejection(tokens []string, detail string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	page := make(map[string]bool, len(tokens))
	for _, token := range tokens {
		page[token] = true
	}
	for _, e := range b.waiting {
		if !e.unattached && e.review.token != "" && page[e.review.token] {
			e.review.rejection = "Warden answer rejected after correction: " + detail
		}
	}
}

// Keep diagnostic text separate from the wait checked by host admission.
func (e *waiter) memberRejection() string {
	if e.reason == WaitWarden {
		return e.review.rejection
	}
	return ""
}

func (b *Broker) seriesAvailable(e *waiter) bool {
	return len(e.req.Related) > 0 && b.seriesEligible(e) && b.series[e.req.Writer.Step] == nil
}

// Return only fixed explanations. Candidates may contain private endpoints.
func (b *Broker) memberDecisionFault(e *waiter, d MemberDecision) string {
	if !d.Valid(max(1, len(e.review.places))) {
		return "invalid choice, place, seconds or reason"
	}
	if d.Choice == memberAfter && e.review.conditions[d.Place] == nil {
		return "after_release condition unavailable at this place"
	}
	if d.Choice != memberFast && d.Choice != memberRequired && d.Choice != memberSeries {
		return ""
	}
	if d.Choice == memberSeries && (d.Place != 1 || !e.review.series || !b.seriesAvailable(e)) {
		return "local series unavailable, choose an individual ruling"
	}
	return b.localPlaceFault(e, d.Place)
}

func (b *Broker) localPlaceFault(e *waiter, place int) string {
	if e.req.RemoteOnly {
		return "remote-only request cannot run locally"
	}
	if len(e.review.places) == 0 {
		if len(e.req.Routes) == 0 {
			return ""
		}
	} else if e.review.places[place-1] == (Candidate{Machine: b.hostOr(e.req.Host)}) {
		return ""
	}
	return "place is not the origin candidate"
}

// ErrStaleMemberOffer means some tokens were no longer outstanding. All
// decisions for current offers were valid and have been applied.
var ErrStaleMemberOffer = errors.New("stale Warden member offer")

// InvalidMemberDecisionError identifies the first rejected live decision by its
// zero-based position in the submitted batch. Other valid decisions still apply.
type InvalidMemberDecisionError struct {
	Index int
	Cause string
}

func (e *InvalidMemberDecisionError) Error() string {
	return "invalid Warden member decision: " + e.Cause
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
	var invalid *InvalidMemberDecisionError
	for i, d := range decisions {
		e := byToken[d.Token]
		if e == nil {
			stale = true
			continue
		}
		if cause := b.memberDecisionFault(e, d); cause != "" {
			if invalid == nil {
				invalid = &InvalidMemberDecisionError{Index: i, Cause: cause}
			}
			continue
		}
		delete(byToken, d.Token)
		b.applyMemberLocked(ctx, e, d)
	}
	b.settleLocked(ctx)
	if invalid != nil {
		return invalid
	}
	if stale {
		return ErrStaleMemberOffer
	}
	return nil
}

func (b *Broker) applyMemberLocked(ctx context.Context, e *waiter, d MemberDecision) {
	b.logger.InfoContext(ctx, "Warden member ruling applied",
		"request", cmp.Or(e.req.SignalID, e.id), "offer", d.Token, "origin", b.hostOr(e.req.Host),
		"choice", d.Choice, "place", d.Place, "seconds", d.Seconds)
	r := &e.review
	r.token = ""
	r.rejection = ""
	switch d.Choice {
	case memberSeries:
		b.issueSeriesLocked(ctx, e, d)
	case "approve", memberFast, memberRequired, memberPack:
		r.approved = d.Place
		r.pack = d.Choice == memberFast || d.Choice == memberPack
	case "deny":
		b.failLocked(ctx, e, fmt.Errorf("%w: %w: %s", ErrRefused, ErrMemberDenied, d.Reason))
	case "wait", memberAfter:
		b.deferMember(e, d)
	}
}

func (b *Broker) revisit(e *waiter, token string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.closed && e.review.stop != nil && e.review.deferred == token {
		e.review.after = nil
		e.review.stop = nil
		e.review.deferred = ""
		b.logger.Info("Warden member deferral elapsed", "request", cmp.Or(e.req.SignalID, e.id), "offer", token)
		b.notifyMembersLocked()
	}
}

// ErrMemberDenied distinguishes an explicit Warden decision from a lost grant.
var ErrMemberDenied = errors.New("request denied by Warden")

// For a plain wait, a release racing the ruling requests another look, never a grant.
func (b *Broker) memberRoomLocked(host string) {
	if !b.memberAdmission || host == "" {
		return
	}
	for _, e := range b.waiting {
		r := &e.review
		if r.after != nil || e.unattached || (r.stop == nil && r.token == "") {
			continue
		}
		matches := len(r.places) == 0 && b.hostOr(e.req.Host) == host
		if !matches && !slices.ContainsFunc(r.places, func(p Candidate) bool { return p.Machine == host }) {
			continue
		}
		r.changed = true
		if r.stop != nil {
			r.stop()
			r.stop = nil
			r.deferred = ""
			r.due = b.now()
		}
	}
}

func (b *Broker) bindConditionsLocked(e *waiter) {
	r := &e.review
	r.conditions = make(map[int]*Grant)
	live := b.liveLocked()
	for _, active := range b.attached {
		g := active.grant
		if g == nil || active.restored || g.ID == "" {
			continue
		}
		host := b.countedOnLocked(active, live)
		for i := range max(1, len(r.places)) {
			name := b.hostOr(e.req.Host)
			if len(r.places) > 0 {
				name = r.places[i].Machine
			}
			if old := r.conditions[i+1]; name == host && (old == nil || g.ID < old.ID) {
				r.conditions[i+1] = g
			}
		}
	}
}

// Only the end of the same in-memory grant can satisfy the condition.
// Plan still checks capacity, normal fit and the unchanged placement.
func (b *Broker) memberReleasedLocked(g *Grant) {
	b.memberRoomLocked(g.releasedHost)
	for _, e := range b.waiting {
		r := &e.review
		if r.after != g || e.unattached {
			continue
		}
		r.stop()
		r.stop = nil
		r.deferred = ""
		r.after = nil
		if b.now().Before(r.due) {
			r.approved = r.conditional
		}
	}
}

const memberRequired = "local_required"
const memberPack = "pack"
const memberFast = "local_fast"
const memberAfter = "after_release"

func memberOrder(a, c *waiter) int {
	x, y := a.review.due, c.review.due
	if !x.IsZero() && !y.IsZero() && !x.Equal(y) {
		return x.Compare(y)
	}
	if x.IsZero() != y.IsZero() {
		if x.IsZero() {
			return 1
		}
		return -1
	}
	return cmp.Compare(a.review.order, c.review.order)
}

func (b *Broker) deferMember(e *waiter, d MemberDecision) {
	r := &e.review
	r.deferrals++
	r.lastWait = d.Reason
	r.due = b.now().Add(time.Duration(d.Seconds) * time.Second)
	if r.changed {
		r.due = b.now()
		return
	}
	if d.Choice == memberAfter {
		g := r.conditions[d.Place]
		if held := b.attached[g.ID]; held == nil || held.grant != g {
			return
		}
		r.after = g
		r.conditional = d.Place
	}
	r.deferred = d.Token
	r.stop = b.afterFunc(time.Duration(d.Seconds)*time.Second, func() { b.revisit(e, d.Token) })
}
