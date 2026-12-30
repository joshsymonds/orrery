package delivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/rollout"
	"github.com/joshsymonds/vada/internal/delivery/selection"
	"github.com/joshsymonds/vada/internal/delivery/workspace"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/store"
)

// The row of a repository's lane, and the prefix of the records that ship a
// combination. No Design can have an ID with a slash, so the two never meet.
const (
	lanePrefix     = "shipping/"
	artifactPrefix = "artifact/"
	batchPrefix    = "ship-"
	batchActive    = "active"
	batchAside     = "aside"
	batchReleased  = "released"
	batchDissolved = "dissolved"
	shortIdentity  = 12
)

// lane is the release selection shared by every Design of one repository.
// Its own row serializes decisions that span Designs. Nothing holds a
// Design's gate while it waits for a lane's, or the reverse.
type lane struct {
	defaults repositoryPolicy
	*v1.ShippingLane
	id      string
	version int64
	saved   []byte
	// unmet are the decisions that ready work without a Release waits for.
	unmet []unmet
	// answers are what the project's integrator said this pass, by policy and revision.
	answers map[[2]string]suitability
}

// suitability is the integrator's answer about one revision.
type suitability struct {
	ok  bool
	err error
}

// suitable asks the project's integrator about a revision once for each lane
// pass. A batch that gives up its place and takes it back in the same pass would
// otherwise ask about the same commit again, and the answer cannot change within
// the pass.
func (c *Controller) suitable(ctx context.Context, l *lane, policy, revision string) (bool, error) {
	key := [2]string{policy, revision}
	if known, ok := l.answers[key]; ok {
		return known.ok, known.err
	}
	ok, err := c.Integrator.Suitable(ctx, l.Repository, policy, revision)
	if ctx.Err() == nil {
		if l.answers == nil {
			l.answers = map[[2]string]suitability{}
		}
		l.answers[key] = suitability{ok: ok, err: err}
	}
	return ok, err //nolint:wrapcheck // the integrator's reason is shown to the owner as it stands
}

func identity(parts ...string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%q", parts))
	return hex.EncodeToString(sum[:])[:shortIdentity]
}

func laneID(repository string) string { return lanePrefix + identity(repository) }

func reserved(id string) bool { return strings.Contains(id, "/") }

var combinationID = regexp.MustCompile(`^` + batchPrefix + `[0-9a-f]{12}-batch-\d+$`)

// combines reports whether an ID belongs to the record of a combination.
func combines(id string) bool { return combinationID.MatchString(id) }

func (s *state) combination() *v1.ShippingBatch { return s.record.GetCombination() }

func (c *Controller) loadLane(ctx context.Context, id string) (*lane, error) {
	row, found, err := c.db.Delivery(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read shipping lane: %w", err)
	}
	record := &v1.DeliveryRecord{}
	if found {
		if err = proto.Unmarshal(row.Data, record); err != nil {
			return nil, fmt.Errorf("decode shipping lane: %w", err)
		}
	}
	if record.Lane == nil {
		record.Lane = &v1.ShippingLane{}
	}
	l := &lane{ShippingLane: record.Lane, id: id, version: row.Version}
	l.saved, err = l.encode()
	return l, err
}

func (l *lane) encode() ([]byte, error) {
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(&v1.DeliveryRecord{Lane: l.ShippingLane})
	if err != nil {
		return nil, fmt.Errorf("encode shipping lane: %w", err)
	}
	return data, nil
}

// saveLane commits the decision before anything acts on it.
func (c *Controller) saveLane(ctx context.Context, l *lane) error {
	data, err := l.encode()
	if err != nil || bytes.Equal(data, l.saved) {
		return err
	}
	row := store.DeliveryRecord{ID: l.id, Version: l.version + 1, Data: data}
	if err = c.db.SaveDeliveryVersion(ctx, row, nil, nil); err != nil {
		return fmt.Errorf("commit shipping lane: %w", err)
	}
	l.version, l.saved = row.Version, data
	c.notifyShipper(l.Repository)
	gate := c.gate(l.id)
	close(gate.changed)
	gate.changed = make(chan struct{})
	return nil
}

func (l *lane) batch(id string) *v1.ShippingBatch {
	for _, b := range l.Batches {
		if b.Id == id {
			return b
		}
	}
	return nil
}

// unfinished reports a batch that has the target or waits to have it again.
func unfinished(b *v1.ShippingBatch) bool { return b.State == batchActive || b.State == batchAside }

// readDesigns loads every open Design of a repository, and the closed ones that
// an unfinished batch still names.
func (c *Controller) readDesigns(ctx context.Context, l *lane) ([]*state, error) {
	ids, err := c.db.OpenDeliveryIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list Designs that ship together: %w", err)
	}
	designs, err := c.readLaneDesigns(ctx, l, ids)
	if err != nil {
		return nil, err
	}
	return designs, c.readRepositoryTiming(ctx, l, designs)
}

func (c *Controller) readLaneDesigns(ctx context.Context, l *lane, ids []string) ([]*state, error) {
	for _, id := range l.waiting() {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	out := make([]*state, 0, len(ids))
	for _, id := range ids {
		if reserved(id) {
			continue
		}
		s, readErr := c.shares(ctx, id, l.Repository)
		if readErr != nil {
			return nil, readErr
		}
		if s != nil {
			out = append(out, s)
		}
	}
	// A command may be recovered before the lane has saved a new instruction
	// or withdrawal. Use the same current records for selection and dispatch.
	l.adopt(out)
	project := l.projectMandate()
	for _, s := range out {
		s.project = project
	}
	return out, nil
}

// waiting names the records that the lane's unfinished batches cover, or that
// ship them.
func (l *lane) waiting() []string {
	var ids []string
	for _, b := range l.Batches {
		if !unfinished(b) {
			continue
		}
		for _, m := range b.Members {
			ids = append(ids, m.Design)
		}
		if b.Host != "" {
			ids = append(ids, b.Host)
		}
	}
	return ids
}

// shares reads a record of the repository, or returns nil for another one's.
func (c *Controller) shares(ctx context.Context, id, repository string) (*state, error) {
	s, err := c.snapshot(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(s.Agreements) == 0 || s.agreement().Repository != repository {
		return nil, nil //nolint:nilnil // The row belongs to another project or to a draft.
	}
	// Readiness is the time of the return that completed it. Only a Review
	// that did not record its own end needs the history for that.
	if !slices.ContainsFunc(s.Reviews, func(r *v1.Review) bool {
		return r.Sealed == 0 && r.Conclusion != v1.Conclusion_CONCLUSION_UNSPECIFIED
	}) {
		return s, nil
	}
	return s, c.recall(ctx, s)
}

// destinations are where the current authority sends a Candidate.
func (s *state) destinations(k *v1.Candidate) []string {
	if k == nil {
		return s.needed(s.agreement().Destinations)
	}
	r := s.release(k.Submission.Id)
	if r != nil && r.Failure == "" && !routeless(r) {
		if more := s.further(r); len(more) > 0 {
			return more
		}
		return r.Destinations
	}
	if s.owesPublication() {
		return s.needed(s.authority(k))
	}
	for _, g := range slices.Backward(s.Grants) {
		if g.Grant.Candidate == k.Submission.Id && !g.Grant.Revoke {
			return g.Grant.Destinations
		}
	}
	if r != nil {
		return r.Destinations
	}
	if len(k.Submission.Destinations) > 0 {
		return k.Submission.Destinations
	}
	return s.agreement().Destinations
}

// primary identifies the target a Candidate competes for.
func (p *shippingPolicy) primary(destinations []string) string {
	if len(destinations) == 0 {
		return ""
	}
	return p.order(destinations)[0]
}

// restrict leaves the work of one target in a copy of a Design, without the
// Candidates that the lane withholds. A Release is shown as published only
// when all of it is, so a batch stays frozen while its rollout is under way.
// One that was undone is not shown at all.
func (s *state) restrict(
	p *shippingPolicy,
	target string,
	withheld map[string]bool,
	routes map[*v1.Candidate]string,
) *v1.Design {
	out := &v1.Design{
		Agreements: s.shippingAgreements(p), Generation: s.Generation, Execution: s.Execution, Reviews: s.Reviews,
		Observations: s.Observations, History: s.History, Waits: s.Waits, Delivered: s.Delivered,
	}
	foreign := map[string]bool{}
	for _, k := range s.Candidates {
		id := k.Submission.Id
		wanted := s.destinations(k)
		// Work that its audience keeps from every authorized destination has no target.
		apart := len(wanted) == 0 && (len(s.authority(k)) > 0 || s.mandate() != nil)
		if routes[k] != target && len(wanted) > 0 || apart || withheld[s.id+"/"+id] {
			foreign[id] = true
			continue
		}
		if !slices.Equal(k.Submission.Destinations, wanted) && !s.shows(s.release(id)) {
			k = proto.CloneOf(k)
			k.Submission.Destinations = wanted
		}
		out.Candidates = append(out.Candidates, s.shippingCandidate(k, out.Agreements[len(out.Agreements)-1].Checks))
	}
	for _, ch := range s.Changes {
		if foreign[ch.Candidate] ||
			ch.Candidate == "" && len(s.agreement().Destinations) > 0 &&
				p.primary(s.agreement().Destinations) != target {
			continue
		}
		out.Changes = append(out.Changes, ch)
	}
	out.Releases = s.standing(foreign)
	return out
}

// shows reports a Release that says where its Candidate goes. One that nobody
// could plan, that was undone or that another must follow does not.
func (s *state) shows(r *v1.Release) bool {
	return r != nil && r.Failure == "" && !routeless(r) && len(s.further(r)) == 0
}

// standing lists the last Release of each Candidate that nobody undid. One
// that is under way shows no receipts yet.
func (s *state) standing(foreign map[string]bool) []*v1.Release {
	var out []*v1.Release
	for _, r := range s.Releases {
		if foreign[r.Candidate] || !s.shows(r) || s.release(r.Candidate) != r {
			continue
		}
		if !completed(r) {
			r = &v1.Release{Candidate: r.Candidate, Destinations: r.Destinations}
		}
		out = append(out, r)
	}
	return out
}

// routes gives each Candidate one queue. Required Changes compete at a
// common destination in stage order, even when a private one is listed
// first. Later arrivals cannot move a frozen batch to another queue.
func (l *lane) routes(p *shippingPolicy, designs []*state) map[*v1.Candidate]string {
	routes := map[*v1.Candidate]string{}
	offers := map[*v1.Candidate][]string{}
	for _, s := range designs {
		if s.combination() != nil || s.closed() {
			continue
		}
		for _, k := range s.Candidates {
			if !s.current(k) {
				continue
			}
			if b := l.latest(&v1.ShippingMember{Design: s.id, Candidate: k.Submission.Id}); b != nil && unfinished(b) {
				routes[k] = b.Destination
				continue
			}
			offers[k] = s.destinations(k)
			routes[k] = p.primary(offers[k])
		}
	}
	p.routeRequired(designs, offers, routes)
	return routes
}

// Choose a queue for connected requirements. Selection still decides which
// entries may proceed together, including already satisfied dependencies.
func (p *shippingPolicy) routeRequired(
	designs []*state,
	offers map[*v1.Candidate][]string,
	routes map[*v1.Candidate]string,
) {
	byChange := map[selection.ChangeRef]*v1.Candidate{}
	for _, s := range designs {
		for _, k := range s.Candidates {
			if len(offers[k]) == 0 {
				continue
			}
			for _, id := range k.Submission.Changes {
				if !s.provided(id) {
					byChange[selection.ChangeRef{Design: s.id, Change: id}] = k
				}
			}
		}
	}
	for k, group := range requiredPeers(designs, byChange) {
		common := slices.DeleteFunc(slices.Clone(offers[k]), func(d string) bool {
			return slices.ContainsFunc(
				group,
				func(peer *v1.Candidate) bool { return !slices.Contains(offers[peer], d) },
			)
		})
		if len(common) > 0 {
			slices.Sort(common)
			routes[k] = p.primary(common)
		}
	}
}

func requiredPeers(designs []*state, byChange map[selection.ChangeRef]*v1.Candidate) map[*v1.Candidate][]*v1.Candidate {
	groups := map[*v1.Candidate][]*v1.Candidate{}
	for _, s := range designs {
		for _, r := range s.relations() {
			if selection.RelationKind(r.Kind) != selection.Requires {
				continue
			}
			a := byChange[selection.ChangeRef{Design: s.id, Change: r.Change}]
			b := byChange[selection.ChangeRef{Design: r.WithDesign, Change: r.WithChange}]
			if a == nil || b == nil || a == b || slices.Contains(groups[a], b) {
				continue
			}
			if groups[a] == nil {
				groups[a] = []*v1.Candidate{a}
			}
			if groups[b] == nil {
				groups[b] = []*v1.Candidate{b}
			}
			group := slices.Concat(groups[a], groups[b])
			for _, k := range group {
				groups[k] = group
			}
		}
	}
	return groups
}

func (l *lane) targets(p *shippingPolicy, designs []*state) []string {
	var out []string
	add := func(t string) {
		if t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	for _, s := range designs {
		if s.combination() != nil || s.closed() {
			continue
		}
		add(p.primary(s.agreement().Destinations))
	}
	for _, t := range l.routes(p, designs) {
		add(t)
	}
	for t := range l.Selections {
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	slices.Sort(out)
	return out
}

func moment(millis int64) time.Time {
	if millis == 0 {
		return time.Time{}
	}
	return time.UnixMilli(millis).UTC()
}

func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// terms gathers the rules of one destination: the policy, the owner's
// instructions and the grants. They come from the current records, so a caller
// can ask again before each effect.
func (l *lane) terms(p *shippingPolicy, designs []*state, target string, now time.Time) selection.Input {
	in := selection.Input{
		Now:      now,
		Target:   selection.Target{Repository: l.Repository, Destination: target},
		Policies: []selection.Policy{p.timing(target)},
	}
	if p == nil && !l.directed(designs) {
		// Outside the queue, the agreement's tracked executable and absolute
		// path define how to publish.
		in.Policies[0].Publisher = rollout.LocalExecutable
	}
	instructions := slices.Clone(l.Instructions)
	for _, s := range designs {
		if s.combination() != nil {
			continue
		}
		if m := s.mandate(); m != nil && inForce(m, now) &&
			slices.ContainsFunc(
				s.Candidates,
				func(k *v1.Candidate) bool { return slices.Contains(s.destinations(k), target) },
			) {
			in.Delegated = append(in.Delegated, s.id)
		}
		instructions = merge(instructions, s.Instructions)
		for _, g := range s.Grants {
			for _, d := range g.Grant.Destinations {
				in.Grants = append(in.Grants, selection.Grant{
					ID: g.Id, Design: s.id, Candidate: g.Grant.Candidate, Destination: d, At: moment(g.Recorded),
					Expires: moment(g.Grant.Expires), Revoked: g.Grant.Revoke,
				})
			}
		}
	}
	// Specific owner instructions keep precedence over project defaults, even
	// when an unrelated default was edited more recently.
	if terms := l.defaults.timing(l.Repository); terms != nil {
		in.Instructions = append(in.Instructions, *terms)
	}
	in.Instructions = append(in.Instructions, l.instructions(instructions)...)
	return in
}

// input adds to the terms of one target the work that competes for it.
func (c *Controller) input(
	ctx context.Context,
	l *lane,
	p *shippingPolicy,
	designs []*state,
	target string,
) (selection.Input, error) {
	in := l.terms(p, designs, target, c.now())
	var err error
	if in.State, err = l.selection(target); err != nil {
		return in, err
	}
	in.Excused = l.excused(designs, target, in.State)
	withheld := l.withheld(designs)
	routes := l.routes(p, designs)
	for _, s := range designs {
		if s.combination() != nil {
			continue
		}
		in.Designs = append(in.Designs, s.restrict(p, target, withheld, routes))
		for _, r := range s.relations() {
			in.Relations = append(in.Relations, selection.Relation{
				Kind:     selection.RelationKind(r.Kind),
				Of:       selection.ChangeRef{Design: s.id, Change: r.Change},
				With:     selection.ChangeRef{Design: r.WithDesign, Change: r.WithChange},
				Source:   r.Actor + "/" + r.Id,
				Reason:   r.Reason,
				Expected: moment(r.Expected),
			})
		}
	}
	if in.Met, err = c.met(ctx, designs, in.Relations); err != nil {
		return in, err
	}
	in.Relations = append(in.Relations, l.apart(designs)...)
	return in, nil
}

// selection reads what the lane remembers about one target.
func (l *lane) selection(target string) (selection.State, error) {
	var kept selection.State
	if data := l.Selections[target]; len(data) > 0 {
		if err := json.Unmarshal(data, &kept); err != nil {
			return kept, fmt.Errorf("decode shipping selection: %w", err)
		}
	}
	return kept, nil
}

// withheld names the Candidates that are not offered now. A batch that was set
// aside still has its members. The same members do not ship again after a
// rollback until one of them changes or the owner grants one again.
func (l *lane) withheld(designs []*state) map[string]bool {
	out := map[string]bool{}
	for _, b := range l.Batches {
		if b.State != batchAside && !barred(designs, b) {
			continue
		}
		for _, m := range b.Members {
			out[m.Design+"/"+m.Candidate] = true
		}
	}
	return out
}

func barred(designs []*state, b *v1.ShippingBatch) bool {
	return b.Restored != 0 && !slices.ContainsFunc(b.Members, func(m *v1.ShippingMember) bool {
		s := find(designs, m.Design)
		return !stands(s, m) || slices.ContainsFunc(s.Grants, func(g *v1.GrantRecord) bool {
			return g.Grant.Candidate == m.Candidate && !g.Grant.Revoke && g.Recorded > b.Restored
		})
	})
}

// stands reports whether a member is still the accepted work of an open
// Design.
func stands(s *state, m *v1.ShippingMember) bool {
	if s == nil || s.closed() {
		return false
	}
	k := s.candidate(m.Candidate)
	return k != nil && k.Revision == m.Revision && s.reviewAccepted(k)
}

// met lists the required Changes that have shipped, wherever that was. This
// target's own records do not show the work of a closed Design or of one that
// publishes elsewhere.
func (c *Controller) met(
	ctx context.Context,
	designs []*state,
	relations []selection.Relation,
) ([]selection.ChangeRef, error) {
	var out []selection.ChangeRef
	for _, e := range relations {
		if e.Kind != selection.Requires || slices.Contains(out, e.With) {
			continue
		}
		s := find(designs, e.With.Design)
		if s == nil {
			var err error
			if s, err = c.snapshot(ctx, e.With.Design); err != nil {
				return nil, err
			}
		}
		if s.provided(e.With.Change) {
			out = append(out, e.With)
		}
	}
	return out, nil
}

// provided reports whether a Release that still stands has shipped a Change to
// every destination it was meant for.
func (s *state) provided(change string) bool {
	return slices.ContainsFunc(s.Releases, func(r *v1.Release) bool {
		return completed(r) && r.Failure == "" &&
			slices.Contains(s.candidate(r.Candidate).GetSubmission().GetChanges(), change)
	})
}

func (l *lane) instructions(all []*v1.ShippingInstruction) []selection.Instruction {
	standing := inEffect(all)
	var out []selection.Instruction
	for _, i := range all {
		if !slices.Contains(standing, i.Id) || i.Hold && len(i.Effects) > 0 {
			// A hold of single effects is asked about with each of them.
			continue
		}
		next := selection.Instruction{
			ID: i.Id, Authority: owner, Text: i.Text, At: moment(i.Recorded), From: moment(i.From),
			Until: moment(i.Until), Hold: i.Hold, WaitSeconds: i.WaitSeconds, IgnoreWindows: i.IgnoreWindows,
			Scope: selection.Scope{
				Repository: l.Repository, Destination: i.Destination, Design: i.Design, Change: i.Change,
			},
		}
		if i.Limit != nil {
			limit := int(i.GetLimit())
			next.Limit = &limit
		}
		next.Windows = windows(i.Windows)
		out = append(out, next)
	}
	return out
}

// apart preserves incompatible publication inputs and owner separations.
func (l *lane) apart(designs []*state) []selection.Relation {
	var all []offer
	for _, s := range designs {
		if s.combination() != nil || s.closed() {
			continue
		}
		for _, k := range s.Candidates {
			if s.publishable(k) {
				all = append(all, offer{s, k})
			}
		}
	}
	var out []selection.Relation
	for n, a := range all {
		for _, b := range all[n+1:] {
			reason := l.separates(a, b)
			if reason == "" {
				continue
			}
			out = append(out, selection.Relation{
				Kind:   selection.Conflicts,
				Of:     selection.ChangeRef{Design: a.s.id, Change: a.k.Submission.Changes[0]},
				With:   selection.ChangeRef{Design: b.s.id, Change: b.k.Submission.Changes[0]},
				Source: controllerActor, Reason: reason,
			})
		}
	}
	return out
}

// offer is a Candidate that a batch could take, with its Design.
type offer struct {
	s *state
	k *v1.Candidate
}

func (o offer) in(b *v1.ShippingBatch) bool {
	return slices.ContainsFunc(b.Members, func(m *v1.ShippingMember) bool {
		return m.Design == o.s.id && m.Candidate == o.k.Submission.Id
	})
}

// separates says why two Candidates cannot share a Release, or nothing.
func (l *lane) separates(a, b offer) string {
	switch {
	case (a.s.mandate() == nil) != (b.s.mandate() == nil):
		return "only one Design delegates delivery; authorize the other or use the project publisher for both"
	case a.s.mandate() == nil && a.s.agreement().Artifact != b.s.agreement().Artifact &&
		(slices.ContainsFunc(a.s.destinations(a.k), isFile) || slices.ContainsFunc(b.s.destinations(b.k), isFile)):
		return "the file publisher installs one executable; agree on the same artifact or publish separately"
	case a.s.Environment.GetVersion() != b.s.Environment.GetVersion():
		return "different source profiles; approve the same inputs and private bindings for both Designs or ship separately"
	}
	for _, old := range l.Batches {
		if !unfinished(old) && l.dismissed(old) && a.in(old) && b.in(old) {
			return "the owner dissolved " + old.Id
		}
	}
	return ""
}

// dismissed reports whether the owner told the batch to give up its place.
func (l *lane) dismissed(b *v1.ShippingBatch) bool {
	return slices.ContainsFunc(l.Instructions, func(i *v1.ShippingInstruction) bool { return i.Dissolve == b.Id })
}

// ship decides and carries out the timing of one repository's releases.
func (c *Controller) ship(ctx context.Context, id string) error {
	gate := c.gate(id)
	gate.Lock()
	defer gate.Unlock()
	l, err := c.loadLane(ctx, id)
	if err != nil {
		return err
	}
	if l.Repository == "" {
		if l.Repository = c.repository(id); l.Repository == "" {
			return nil
		}
	}
	designs, err := c.designs(ctx, l)
	if err != nil {
		return err
	}
	if failure := c.approvePolicy(ctx, l.ShippingLane, designs); failure != nil {
		return failure
	}
	wake, err := c.consider(ctx, l, designs)
	if err != nil {
		return err
	}
	if failure := c.saveLane(ctx, l); failure != nil {
		return failure
	}
	c.armLane(gate, id, wake)
	return errors.Join(c.queueIncidents(ctx, l, designs), c.advanceLane(ctx, l, designs))
}

func (c *Controller) advanceLane(ctx context.Context, l *lane, designs []*state) error {
	// A step below can wake this lane again. It takes only other gates.
	var failures []error
	for _, b := range l.Batches {
		failures = append(failures, c.shareIncidents(ctx, b, designs))
		if unfinished(b) || find(designs, b.Host) != nil {
			failures = append(failures, c.carry(ctx, l, b, designs))
		}
		failures = append(failures, c.routeLeft(ctx, b, designs))
	}
	return errors.Join(failures...)
}

// consider decides under the policy in force, or reports that nobody can read
// it. A repository that never entered the queue has nothing to decide.
func (c *Controller) consider(ctx context.Context, l *lane, designs []*state) (time.Time, error) {
	policy, problem := readPolicy(ctx, l.Repository, l.PolicyRevision)
	if problem == nil && policy == nil && !l.directed(designs) {
		return time.Time{}, nil
	}
	var wake time.Time
	var err error
	if problem != nil {
		l.unread(designs, problem)
		err = c.reportPolicy(ctx, designs, problem)
	} else {
		if checksErr := c.localChecks(ctx, designs, policy); checksErr != nil {
			return time.Time{}, checksErr
		}
		if wake, err = c.decide(ctx, l, policy, designs); err == nil {
			err = c.unroutable(ctx, policy, designs)
		}
	}
	l.Read = inputs(designs)
	return wake, err
}

// inputs is a digest of what a lane reads of its Designs.
func inputs(designs []*state) []byte {
	all := sha256.New()
	for _, s := range designs {
		sum := s.shippingInputs()
		all.Write(append([]byte(s.id), sum[:]...))
	}
	return all.Sum(nil)
}

// queueVersion waits until the queue of a repository is newer than a version
// that was read before. It returns the version, which counts from one because
// zero asks for the queue as it is.
func (c *Controller) queueVersion(ctx context.Context, s *state, after int64) (int64, error) {
	id := laneID(s.agreement().Repository)
	gate := c.gate(id)
	for {
		l, err := c.loadLane(ctx, id)
		if err != nil {
			return 0, err
		}
		if l.version+1 > after {
			return l.version + 1, nil
		}
		// The gate is held while the lane works, so only a reader that waits
		// for its result takes it.
		gate.Lock()
		changed := gate.changed
		l, err = c.loadLane(ctx, id)
		gate.Unlock()
		if err != nil || l.version+1 > after {
			continue
		}
		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("wait for the release queue: %w", ctx.Err())
		case <-changed:
		}
	}
}

// reportPolicy tells the owner of every accepted Candidate that an unreadable
// policy holds it, once per policy and cause.
func (c *Controller) reportPolicy(ctx context.Context, designs []*state, problem error) error {
	why := capture.Summary(problem.Error())
	for _, d := range designs {
		if d.combination() != nil || !slices.ContainsFunc(d.Candidates, func(k *v1.Candidate) bool {
			return d.publishable(k) && !d.release(k.Submission.Id).GetReleased()
		}) {
			continue
		}
		if err := c.change(ctx, d.id, func(s *state) bool {
			const cause = "shipping policy invalid"
			if slices.ContainsFunc(
				s.History,
				func(h *v1.HistoryEntry) bool { return h.Cause == cause && h.Detail == why },
			) {
				return false
			}
			c.history(s, controllerActor, "", cause, why, subject(designKind, s.id))
			s.notify(owner, s.id, cause)
			return true
		}); err != nil {
			return err
		}
	}
	return nil
}

// managed reports whether the repository's lane decides when this record's
// work ships. A project that states no policy, with an owner and roles that
// state no timing, publishes each accepted Candidate at once as before.
func (c *Controller) managed(ctx context.Context, s *state) bool {
	if queues(s.Instructions) || len(s.Relations) > 0 {
		return true
	}
	a := s.agreement()
	if workspace.Object(ctx, a.Repository, a.Base, policyFile) != "" {
		return true
	}
	l, err := c.loadLane(ctx, laneID(a.Repository))
	// A lane that cannot be read decides later instead of being passed over.
	return err != nil || l.PolicyVersion != "" || l.entered()
}

func (s *state) inLane() bool { return s.managed != nil && s.managed(s) }

// entered reports whether the queue has ever decided for this project. Work
// that waits in it cannot leave when whatever put it there has ended.
func (l *lane) entered() bool { return queues(l.Instructions) || len(l.Selections) > 0 }

// directed reports whether a project without a policy is in the queue.
func (l *lane) directed(designs []*state) bool {
	return l.entered() || slices.ContainsFunc(designs, func(s *state) bool {
		return queues(s.Instructions) || len(s.Relations) > 0
	})
}

// adopt keeps an instruction about the repository or a batch, and what
// withdraws it, after the Design that recorded it has closed. An owner who
// withdraws the record of a combination dissolves its batch.
func (l *lane) adopt(designs []*state) {
	for _, b := range l.Batches {
		if s := find(designs, b.Id); unfinished(b) && s != nil && s.Execution == withdrawn {
			l.Instructions = merge(l.Instructions, []*v1.ShippingInstruction{{
				Id: b.Id + "/withdrawn", Text: "The combination was withdrawn", Dissolve: b.Id,
			}})
		}
	}
	keep := func(lasting func(*v1.ShippingInstruction) bool) {
		for _, s := range designs {
			for _, i := range s.Instructions {
				if lasting(i) {
					l.Instructions = merge(l.Instructions, []*v1.ShippingInstruction{i})
				}
			}
		}
	}
	keep(func(i *v1.ShippingInstruction) bool { return i.Repository || i.Dissolve != "" })
	keep(func(i *v1.ShippingInstruction) bool {
		return slices.ContainsFunc(l.Instructions, func(o *v1.ShippingInstruction) bool { return o.Id == i.Withdraw })
	})
}

func (c *Controller) armLane(gate *lock, id string, wake time.Time) {
	if gate.stopTimer != nil {
		gate.stopTimer()
		gate.stopTimer = nil
	}
	if !wake.IsZero() {
		gate.stopTimer = c.intervals.AfterFunc(wake.Sub(c.now()), func() { c.wakeDesign(id) })
	}
}

func (c *Controller) decide(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	designs []*state,
) (time.Time, error) {
	var wake time.Time
	for _, b := range l.Batches {
		if err := l.observe(b, hosted(designs, b), c.now()); err != nil {
			return wake, err
		}
	}
	for _, target := range l.targets(policy, designs) {
		next, err := c.decideTarget(ctx, l, policy, target, designs)
		if err != nil {
			return wake, err
		}
		if !next.IsZero() && (wake.IsZero() || next.Before(wake)) {
			wake = next
		}
	}
	return c.placeAll(ctx, l, policy, designs, wake)
}

// placeAll gives each batch without a host one, and returns when to look again.
func (c *Controller) placeAll(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	designs []*state,
	wake time.Time,
) (time.Time, error) {
	for _, b := range l.Batches {
		if b.State == batchActive && b.Host == "" {
			if err := c.place(ctx, l, policy, b, designs); err != nil {
				return wake, err
			}
		}
		if b.Host == "" && (b.State == batchActive || b.State == batchAside) {
			wake = earlier(wake, c.now().Add(lookAgain))
		}
	}
	return wake, nil
}

// decideTarget settles and selects for one target. It returns when to look again.
func (c *Controller) decideTarget(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	target string,
	designs []*state,
) (time.Time, error) {
	if err := c.reassess(ctx, l, policy, target, designs); err != nil {
		return time.Time{}, err
	}
	in, err := c.input(ctx, l, policy, designs, target)
	if err != nil {
		return time.Time{}, err
	}
	d, next, err := selection.Decide(in)
	if err != nil {
		return time.Time{}, fmt.Errorf("select releases for %s: %w", target, err)
	}
	l.lacks(target, d)
	if b := l.follow(target, in.State.Batch, next.Batch, designs); b != nil {
		why, impededErr := c.impeded(ctx, l, policy, b, d, designs)
		if impededErr != nil {
			return time.Time{}, impededErr
		}
		if why != "" || b.Host != "" {
			// One without a host keeps why it has none, which its owner knows.
			b.Detail = why
		}
		if why != "" {
			return c.yield(ctx, l, policy, b, next, why, designs, d.Wake)
		}
	}
	return d.Wake, l.remember(target, next)
}

// follow records what a selection did with the batch of a target. It returns
// the batch if that stays the same.
func (l *lane) follow(target string, was, is *selection.Batch, designs []*state) *v1.ShippingBatch {
	if was != nil && is != nil && was.ID == is.ID {
		return l.batch(l.batchID(target, is.ID))
	}
	if was != nil {
		// Every member already has a receipt of its own.
		if kept := l.batch(l.batchID(target, was.ID)); kept != nil && kept.State == batchActive {
			kept.State = batchReleased
		}
	}
	if is != nil {
		l.freeze(target, is, designs)
	}
	return nil
}

// reassess ends the batch of a target that can end, and gives a free target
// back to one that was set aside.
func (c *Controller) reassess(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	target string,
	designs []*state,
) error {
	if err := c.settle(ctx, l, policy, target, designs); err != nil {
		return err
	}
	resumed, err := c.resume(ctx, l, policy, target, designs)
	if err != nil || !resumed {
		return err
	}
	// The target may have moved while the batch was set aside.
	return c.settle(ctx, l, policy, target, designs)
}

// impeded says why a frozen batch that has written nothing cannot go on until
// somebody decides or repairs something, or nothing when it can. It answers
// the same for a batch that has the target and for one that wants it back.
func (c *Controller) impeded(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	b *v1.ShippingBatch,
	d selection.Decision,
	designs []*state,
) (string, error) {
	r := hosted(designs, b)
	if len(r.GetAttempts()) > 0 {
		return "", nil
	}
	if host := find(designs, b.Host); host != nil {
		// A second correction keeps the place, unless it cannot go on either.
		if why := host.impediment(); why != "" &&
			(!corrected(why) || d.Action == selection.Blocked || !l.yielded(b)) {
			return why, nil
		}
	}
	if plan := unwritten(designs, b); plan != nil && plan.Stop != nil {
		return "its rollout stopped at " + plan.Stop.Destination + ": " + plan.Stop.Reason, nil
	}
	if r.GetBlocked() {
		return r.Waiting, nil
	}
	if d.Action == selection.Blocked {
		return d.Why, nil
	}
	return c.unplaced(ctx, l, policy, b, designs)
}

// unplaced says why a batch has nowhere to go now, and tells its owner. One
// that has no host yet gives up its place when the project cannot examine it.
func (c *Controller) unplaced(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	b *v1.ShippingBatch,
	designs []*state,
) (string, error) {
	if b.Host == "" {
		_, _, why, err := c.examine(ctx, l, policy, b)
		if err != nil || why == "" {
			return "", err
		}
		return why, c.cannotPlace(ctx, b, designs, why)
	}
	_, err := l.targetBase(ctx, policy, b)
	if errors.Is(err, errApart) {
		why := err.Error()
		return why, c.cannotPlace(ctx, b, designs, why)
	}
	return "", err
}

// yield sets an impeded batch aside when other work could have its place. A
// batch that was set aside earlier goes before new work. The impeded one keeps
// its members and whatever its combination has done so far.
func (c *Controller) yield(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	b *v1.ShippingBatch,
	kept selection.State,
	why string,
	designs []*state,
	wake time.Time,
) (time.Time, error) {
	frozen, err := json.Marshal(kept.Batch)
	if err != nil {
		return wake, fmt.Errorf("encode shipping selection: %w", err)
	}
	free := kept
	free.Batch = nil
	state, detail := b.State, b.Detail
	b.State, b.Detail, b.Selection = batchAside, why, frozen
	if failure := l.remember(b.Destination, free); failure != nil {
		return wake, failure
	}
	if failure := c.reassess(ctx, l, policy, b.Destination, designs); failure != nil {
		return wake, failure
	}
	in, err := c.input(ctx, l, policy, designs, b.Destination)
	if err != nil {
		return wake, err
	}
	d, next, err := selection.Decide(in)
	if err != nil {
		return wake, fmt.Errorf("select releases for %s: %w", b.Destination, err)
	}
	if next.Batch == nil {
		b.State, b.Detail, b.Selection = state, detail, nil
		next.Batch = kept.Batch
		return wake, l.remember(b.Destination, next)
	}
	l.follow(b.Destination, in.State.Batch, next.Batch, designs)
	return earlier(wake, d.Wake), l.remember(b.Destination, next)
}

// yielded reports whether the members already gave up their place once. They
// keep it during a second correction, or work that ships meanwhile could move
// the base under every one.
func (l *lane) yielded(b *v1.ShippingBatch) bool {
	return slices.ContainsFunc(l.Batches, func(old *v1.ShippingBatch) bool {
		return old != b && len(old.Selection) > 0 && sharesMember(old, b)
	})
}

// earlier treats zero as unknown.
func earlier(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

// resume gives a free target back to the oldest batch that was set aside and
// can go on. One whose members changed ends instead.
func (c *Controller) resume(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	target string,
	designs []*state,
) (bool, error) {
	free, err := l.selection(target)
	if err != nil {
		return false, err
	}
	for _, b := range l.Batches {
		if b.State != batchAside || b.Destination != target {
			continue
		}
		if why := l.ended(b, designs); why != "" {
			b.State, b.Detail = batchDissolved, why
			l.bar(b, c.now())
			continue
		}
		if free.Batch != nil {
			continue
		}
		next, ready, readyErr := c.returns(ctx, l, policy, b, free, designs)
		if readyErr != nil {
			return false, readyErr
		}
		if ready {
			b.State, b.Detail = batchActive, ""
			return true, l.remember(target, next)
		}
	}
	return false, nil
}

// returns reports whether a batch that was set aside could go on now, and the
// selection that has it.
func (c *Controller) returns(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	b *v1.ShippingBatch,
	free selection.State,
	designs []*state,
) (selection.State, bool, error) {
	next := free
	if err := json.Unmarshal(b.Selection, &next.Batch); err != nil {
		return next, false, fmt.Errorf("decode shipping selection: %w", err)
	}
	in, err := c.input(ctx, l, policy, designs, b.Destination)
	if err != nil {
		return next, false, err
	}
	in.State, in.Designs = next, nil
	others := l.withheld(designs)
	routes := l.routes(policy, designs)
	for _, m := range b.Members {
		delete(others, m.Design+"/"+m.Candidate)
	}
	for _, s := range designs {
		if s.combination() == nil {
			in.Designs = append(in.Designs, s.restrict(policy, b.Destination, others, routes))
		}
	}
	d, _, err := selection.Decide(in)
	if err != nil {
		return next, false, fmt.Errorf("select releases for %s: %w", b.Destination, err)
	}
	why, err := c.impeded(ctx, l, policy, b, d, designs)
	if err != nil {
		return next, false, err
	}
	if why != "" {
		b.Detail = why
	}
	// Its old plan expects what the destinations had before other work shipped.
	return next, why == "" && unwritten(designs, b) == nil, nil
}

// ended says why a batch can never ship as it was frozen, or nothing.
func (l *lane) ended(b *v1.ShippingBatch, designs []*state) string {
	switch {
	case l.dismissed(b):
		return "the owner dissolved it"
	case !frozen(designs, b):
		return "a member is no longer the accepted work"
	}
	return ""
}

// bar keeps a single member that the owner took out of the queue from coming
// back at once. It waits for a new grant. Several members ship one at a time.
func (l *lane) bar(b *v1.ShippingBatch, now time.Time) {
	if l.dismissed(b) && len(b.Members) == 1 && b.Restored == 0 {
		b.Restored = millis(now)
	}
}

// observe copies what the Release of a batch has established to the lane,
// which outlives the record that ships it.
func (l *lane) observe(b *v1.ShippingBatch, r *v1.Release, now time.Time) error {
	if r == nil {
		return nil
	}
	b.Holding = written(r)
	if len(b.Holding) > 0 {
		b.Revision = r.Revision
	}
	if r.Failure == "" || b.Restored != 0 || !settled(r) {
		return nil
	}
	b.Restored = millis(now)
	if b.State != batchReleased {
		return nil
	}
	// What it brought is gone, so nothing may count on it any more.
	b.State, b.Detail = batchDissolved, undone(r)
	kept, err := l.selection(b.Destination)
	if err != nil {
		return err
	}
	kept.Shipped = slices.DeleteFunc(kept.Shipped, func(e selection.Shipped) bool {
		return slices.ContainsFunc(b.Members, func(m *v1.ShippingMember) bool {
			return m.Design == e.Design && m.Revision == e.Revision && slices.Contains(m.Changes, e.Change)
		})
	})
	return l.remember(b.Destination, kept)
}

func undone(r *v1.Release) string {
	if r.Failure == restored {
		return "the earlier software was restored"
	}
	return "the earlier software was restored, except at " + strings.Join(holding(r), ", ")
}

// holding lists the destinations that have a Release's software, as far as is
// known. After a rollback, a destination that already had the content before
// the Release says nothing about it.
func holding(r *v1.Release) []string {
	latest := map[string]*v1.Effect{}
	for _, e := range r.Attempts {
		latest[e.Destination] = e
	}
	var out []string
	for _, d := range r.Destinations {
		if e := latest[d]; e != nil && e.Confirmed != e.Rollback && (r.Failure == "" || e.Changed) {
			out = append(out, d)
		}
	}
	return out
}

// written says when a Release wrote what its destinations still have of it.
func written(r *v1.Release) map[string]int64 {
	held := holding(r)
	out := map[string]int64{}
	for _, e := range r.Attempts {
		if e.Confirmed && !e.Rollback && slices.Contains(held, e.Destination) {
			out[e.Destination] = e.UnixMillis
		}
	}
	return out
}

// holder is the batch whose software a destination has, because it wrote there
// last. Batches do not write in the order in which they were frozen.
func (l *lane) holder(dest string, except *v1.ShippingBatch) *v1.ShippingBatch {
	var last *v1.ShippingBatch
	for _, b := range l.Batches {
		if at := b.Holding[dest]; b != except && at != 0 && at >= last.GetHolding()[dest] {
			last = b
		}
	}
	return last
}

func (l *lane) remember(target string, next selection.State) error {
	data, err := json.Marshal(next)
	if err != nil {
		return fmt.Errorf("encode shipping selection: %w", err)
	}
	if l.Selections == nil {
		l.Selections = map[string][]byte{}
	}
	l.Selections[target] = data
	return nil
}

func (l *lane) batchID(target, batch string) string {
	return batchPrefix + identity(l.Repository, target) + "-" + batch
}

func (l *lane) freeze(target string, b *selection.Batch, designs []*state) {
	next := &v1.ShippingBatch{
		Id: l.batchID(target, b.ID), Destination: target, Why: b.Why, Frozen: millis(b.FrozenAt),
		State: batchActive, PolicyRevision: l.PolicyRevision,
	}
	for _, m := range b.Members {
		for _, covered := range m.Covers {
			member := &v1.ShippingMember{
				Design: covered.Design, Candidate: covered.Candidate, Changes: covered.Changes, Revision: m.Revision,
			}
			if s := find(designs, covered.Design); s != nil {
				member.Generation = s.Generation
				member.Destinations = slices.Clone(s.destinations(s.candidate(covered.Candidate)))
				for _, dest := range member.Destinations {
					if !slices.Contains(next.Destinations, dest) {
						next.Destinations = append(next.Destinations, dest)
					}
				}
			}
			next.Members = append(next.Members, member)
		}
	}
	l.Batches = append(l.Batches, next)
}

func find(designs []*state, id string) *state {
	for _, s := range designs {
		if s.id == id {
			return s
		}
	}
	return nil
}

// settle ends the frozen batch of a target when its Release is complete, or
// when a member is no longer the work that was frozen and nothing uncertain
// was written for it.
func (c *Controller) settle(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	target string,
	designs []*state,
) error {
	kept, err := l.selection(target)
	if err != nil || kept.Batch == nil {
		return err
	}
	b := l.batch(l.batchID(target, kept.Batch.ID))
	if b == nil {
		return nil
	}
	if err = c.conclude(ctx, l, policy, b, designs); err != nil || b.State == batchActive {
		return err
	}
	outcome := selection.Dissolved
	if b.State == batchReleased {
		outcome = selection.Released
	}
	next, err := selection.Finish(kept, kept.Batch.ID, outcome)
	if err != nil {
		return fmt.Errorf("finish shipping batch: %w", err)
	}
	return l.remember(target, next)
}

// conclude gives an active batch its end, if it has come to one.
func (c *Controller) conclude(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	b *v1.ShippingBatch,
	designs []*state,
) error {
	r := hosted(designs, b)
	switch why := l.ended(b, designs); {
	case b.Restored != 0:
		b.State, b.Detail = batchDissolved, undone(r)
	case orphaned(designs, b, r):
		b.State, b.Detail = batchDissolved, "its Design has closed, and others still await a destination"
	case shared(designs, b, r):
		b.State, b.Revision = batchReleased, r.Revision
	case r != nil && !settled(r):
	case why != "":
		b.State, b.Detail = batchDissolved, why
		l.bar(b, c.now())
	case r.GetReleased() || !verified(r) || find(designs, b.Host).finishingCorrection():
	default:
		// The same members are combined with the new base and accepted again.
		// Receipts that they already have stay.
		moved, err := c.moved(ctx, l, policy, b, designs)
		if err != nil || moved == "" {
			return err
		}
		b.State, b.Detail = batchDissolved, "the target moved to "+moved
	}
	return nil
}

// shared reports a Release that has nothing left to do for its members.
// Nobody follows the health of one whose Design has closed.
func shared(designs []*state, b *v1.ShippingBatch, r *v1.Release) bool {
	return completed(r) && linked(designs, b) || r.GetReleased() && settled(r) && find(designs, b.Host).closed()
}

// verified reports whether everything a Release has written so far is healthy.
func verified(r *v1.Release) bool {
	return !slices.ContainsFunc(r.GetAttempts(), func(e *v1.Effect) bool {
		unprobed := e.Health == "" && !isFile(e.Destination)
		return e.Confirmed && e.Health != healthy && !unprobed
	})
}

// moved returns the target's base when a batch no longer contains it. A batch
// without a host has no revision to compare, so it has not moved.
func (c *Controller) moved(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	b *v1.ShippingBatch,
	designs []*state,
) (string, error) {
	if b.Host == "" {
		return "", nil
	}
	base, err := l.targetBase(ctx, policy, b)
	if errors.Is(err, errApart) {
		return "", nil
	}
	if err != nil || base == "" || base == b.Base {
		return "", err
	}
	revision := b.Revision
	if host := find(designs, b.Host); host != nil && host.combination() != nil && len(host.Candidates) > 0 {
		revision = host.Candidates[len(host.Candidates)-1].Revision
	}
	if revision == "" {
		return base, nil
	}
	contained, err := workspace.Contains(ctx, l.Repository, revision, base)
	if err != nil {
		return "", fmt.Errorf("compare with the target's base: %w", err)
	}
	if contained {
		return "", nil
	}
	return base, nil
}

// hosted returns the Release that carries out a batch, or nil before it has one.
func hosted(designs []*state, b *v1.ShippingBatch) *v1.Release {
	return find(designs, b.Host).hosted(b)
}

func (s *state) hosted(b *v1.ShippingBatch) *v1.Release {
	if s == nil {
		return nil
	}
	for _, r := range slices.Backward(s.Releases) {
		if r.Batch == b.Id && r.Host == "" {
			return r
		}
	}
	return nil
}

// unwritten returns the rollout of a batch that was planned and has written
// nothing, or nil.
func unwritten(designs []*state, b *v1.ShippingBatch) *rollout.State {
	r := hosted(designs, b)
	if r == nil || len(r.Attempts) > 0 {
		return nil
	}
	recorded, err := find(designs, b.Host).rollout(r.Candidate)
	if err != nil {
		return nil
	}
	return recorded
}

// linked reports whether every member Design has the shared receipt.
func linked(designs []*state, b *v1.ShippingBatch) bool {
	return !slices.ContainsFunc(b.Members, func(m *v1.ShippingMember) bool {
		s := find(designs, m.Design)
		return s != nil && !s.closed() && !s.release(m.Candidate).GetReleased()
	})
}

// settled reports whether every write of a Release has a known outcome.
func settled(r *v1.Release) bool {
	latest := map[string]*v1.Effect{}
	for _, e := range r.Attempts {
		latest[e.Destination] = e
	}
	for _, e := range latest {
		if !e.Confirmed {
			return false
		}
	}
	return true
}

func frozen(designs []*state, b *v1.ShippingBatch) bool {
	return !slices.ContainsFunc(b.Members, func(m *v1.ShippingMember) bool {
		s := find(designs, m.Design)
		if s == nil {
			return false
		}
		if s.Delivered != nil {
			// Fulfillment ends its authority for anything not published yet.
			return !s.release(m.Candidate).GetReleased()
		}
		return !stands(s, m) || !s.within(m, b)
	})
}

// within reports whether a batch still goes where a member's Design sends it.
// An audience can shrink while the batch goes on. The rollout drops what
// nobody wants any more.
func (s *state) within(m *v1.ShippingMember, b *v1.ShippingBatch) bool {
	destinations := s.destinations(s.candidate(m.Candidate))
	if !s.owesPublication() {
		return sameDestinations(destinations, memberDestinations(m, b.Destinations))
	}
	return len(destinations) > 0 &&
		!slices.ContainsFunc(
			destinations,
			func(d string) bool { return !slices.Contains(memberDestinations(m, b.Destinations), d) },
		)
}

// errApart means that no single commit holds what a batch would replace.
var errApart = errors.New(
	"the destinations hold revisions of which none contains the others; name a base in the policy",
)

// targetBase is the commit that a revision must contain to replace what its
// destinations have. The policy names a ref, or else the last Release from
// here that each destination still holds stands in for it. It is empty when
// neither is known.
func (l *lane) targetBase(ctx context.Context, policy *shippingPolicy, b *v1.ShippingBatch) (string, error) {
	if policy == nil || policy.Base != "" {
		return policy.base(), nil
	}
	var held []string
	for _, d := range b.Destinations {
		if other := l.holder(d, b); other != nil && !slices.Contains(held, other.Revision) {
			held = append(held, other.Revision)
		}
	}
	return newest(ctx, l.Repository, held)
}

// newest is the revision that contains all the others.
func newest(ctx context.Context, repository string, all []string) (string, error) {
	for _, one := range all {
		whole := true
		for _, other := range all {
			contained, err := workspace.Contains(ctx, repository, one, other)
			if err != nil {
				return "", fmt.Errorf("compare revisions: %w", err)
			}
			whole = whole && contained
		}
		if whole {
			return one, nil
		}
	}
	if len(all) > 0 {
		return "", errApart
	}
	return "", nil
}

// place decides which record ships a batch. A revision that is accepted as it
// stands ships unchanged from its own Design. Anything else is a new
// combination with an acceptance of its own.
func (c *Controller) place(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	b *v1.ShippingBatch,
	designs []*state,
) error {
	base, combine, why, err := c.examine(ctx, l, policy, b)
	if err != nil {
		return err
	}
	if why != "" {
		return c.cannotPlace(ctx, b, designs, why)
	}
	b.Base, b.Detail = base, ""
	if !combine {
		// A source can carry the Release only within its own destinations.
		for _, m := range b.Members {
			if sameDestinations(memberDestinations(m, b.Destinations), b.Destinations) {
				b.Host, b.Candidate, b.Revision = m.Design, m.Candidate, m.Revision
				return nil
			}
		}
	}
	b.Host, b.Candidate, b.Revision = b.Id, "", ""
	return nil
}

// examine finds what a batch is built on and whether that takes a new
// combination, or says why nobody can tell.
func (c *Controller) examine(
	ctx context.Context,
	l *lane,
	policy *shippingPolicy,
	b *v1.ShippingBatch,
) (base string, combine bool, why string, err error) {
	base, err = l.targetBase(ctx, policy, b)
	if errors.Is(err, errApart) {
		return "", false, err.Error(), nil
	}
	if err != nil {
		return "", false, "", err
	}
	first := b.Members[0]
	if slices.ContainsFunc(b.Members, func(m *v1.ShippingMember) bool { return m.Revision != first.Revision }) {
		return base, true, "", nil
	}
	if base != "" {
		current, failure := workspace.Contains(ctx, l.Repository, first.Revision, base)
		if failure != nil {
			return "", false, "", fmt.Errorf("compare with the target's base: %w", failure)
		}
		if !current {
			return base, true, "", nil
		}
	}
	suitable, err := c.suitable(ctx, l, b.PolicyRevision, first.Revision)
	if err != nil && ctx.Err() == nil {
		// The project's own tool failed on this commit. Other work goes on.
		return "", false, cannotExamine + ": " + err.Error(), nil
	}
	if err != nil {
		return "", false, "", fmt.Errorf("examine the accepted commit: %w", err)
	}
	return base, !suitable, "", nil
}

// cannotExamine is why a batch has nowhere to go when the project's tool cannot examine its commit.
const cannotExamine = "the project cannot examine the accepted commit"

// cannotPlace tells the owner once for each cause why a batch has nowhere to
// go. The rest of the reason is detail, and a tool may word it differently each
// time it is asked.
func (c *Controller) cannotPlace(ctx context.Context, b *v1.ShippingBatch, designs []*state, why string) error {
	fresh := causeOf(b.Detail) != causeOf(why)
	b.Detail = why
	if !fresh {
		return nil
	}
	for _, m := range b.Members {
		if s := find(designs, m.Design); s == nil || s.closed() {
			continue
		}
		if err := c.change(ctx, m.Design, func(s *state) bool {
			c.history(s, controllerActor, "", "batch not placed", why, subject(designKind, s.id))
			s.notify(owner, b.Id, "batch not placed")
			return true
		}); err != nil {
			return err
		}
	}
	return nil
}

// causeOf is what a reason says went wrong. The output that the project's tool
// printed after one of its own reasons is detail, and is left out. Any other
// reason is a cause of its own.
func causeOf(reason string) string {
	for _, tool := range []string{cannotExamine, errUnprepared.Error()} {
		if strings.HasPrefix(reason, tool+": ") {
			return tool
		}
	}
	return reason
}
