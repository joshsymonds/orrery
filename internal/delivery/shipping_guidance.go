package delivery

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/guidance"
	"github.com/joshsymonds/orrery/internal/delivery/knowledge"
	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

const (
	guidancePart = "guidance"
	// guidanceBody prefixes the key under which an instruction's text is stored
	// once, beside the bodies of Observations.
	guidanceBody = "guidance/"
)

// planGuidance records the project's instructions on a Release before its
// first Shipper reads them. A replacement continues from that record, whatever
// happened to the branches since. Instructions are only context, so a failure
// to read them is recorded and holds nothing back.
func (c *Controller) planGuidance(ctx context.Context, s *state, r *v1.Release) error {
	if r == nil || len(r.Guidance) > 0 {
		return nil
	}
	q, err := c.guidanceRequest(ctx, s, r)
	var next *v1.ReleaseGuidance
	if err == nil {
		next, err = guidance.Select(ctx, q)
	}
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("select guidance: %w", err)
		}
		c.history(s, controllerActor, "", "guidance unavailable", capture.Summary(err.Error()),
			subject(releaseKind, r.Candidate))
		return nil
	}
	next.Reason = "selected when the Release was planned"
	c.recordGuidance(s, r, controllerActor, next)
	c.history(s, controllerActor, "", "guidance selected", describeGuidance(next), subject(releaseKind, r.Candidate))
	return nil
}

// guidanceRequest compares the revision a Release publishes with the branch
// that the project integrates on. The policy only names that branch.
func (c *Controller) guidanceRequest(ctx context.Context, s *state, r *v1.Release) (guidance.Request, error) {
	q := guidance.Request{
		Repository: s.agreement().Repository, Fallback: s.agreement().Base,
		Shipped: cmp.Or(r.Revision, s.candidate(r.Candidate).GetRevision()),
	}
	for _, other := range s.Releases {
		if other.Candidate != r.Candidate {
			continue
		}
		for _, g := range other.Guidance {
			g = proto.CloneOf(g)
			// Git has every version but the one that a Shipper wrote.
			if err := c.restoreGuidance(ctx, cmp.Or(g.Record, other.Host, s.id), g, guidance.Reconciled); err != nil {
				return q, err
			}
			q.Earlier = append(q.Earlier, g)
		}
	}
	last := latestGuidance(r)
	q.Include = slices.Clone(last.GetInclude())
	_, policy, err := c.laneOf(ctx, s)
	switch {
	case err != nil:
		q.Integration = last.GetIntegration()
	case policy != nil:
		// Without a base, the local or the published branch counts, whichever is current now.
		q.Integration = policy.Base
	}
	return q, nil
}

func latestGuidance(r *v1.Release) *v1.ReleaseGuidance {
	if len(r.GetGuidance()) == 0 {
		return nil
	}
	return r.Guidance[len(r.Guidance)-1]
}

// recordGuidance appends a selection to a Release and sets its texts aside.
func (c *Controller) recordGuidance(s *state, r *v1.Release, actor string, next *v1.ReleaseGuidance) {
	next.Id = fmt.Sprintf("guidance-%d", len(r.Guidance)+1)
	next.Actor, next.UnixMillis = actor, c.now().UnixMilli()
	for _, d := range next.Documents {
		for _, t := range []*v1.GuidanceText{d.Effective, d.Main, d.Branch} {
			s.setAside(t)
		}
	}
	r.Guidance = append(r.Guidance, next)
}

// setAside leaves the digest of a text on the record. The save that follows
// stores the text once for all selections that share it.
func (s *state) setAside(t *v1.GuidanceText) {
	if t.GetDigest() == "" || t.Text == "" {
		return
	}
	key := guidanceBody + t.Digest
	if !s.record.Outputs[key] {
		if s.bodies == nil {
			s.bodies = map[string][]byte{}
		}
		s.bodies[key] = []byte(t.Text)
	}
	t.Text = ""
}

func describeGuidance(g *v1.ReleaseGuidance) string {
	if len(g.Documents) == 0 {
		return "no guide at " + g.Main + " or " + g.Shipped
	}
	parts := make([]string, 0, len(g.Documents))
	for _, d := range g.Documents {
		parts = append(parts, d.Path+" "+d.Source)
	}
	return g.Id + ": " + strings.Join(parts, ", ")
}

// refreshGuidance compares the recorded instructions with those of now and
// records a new selection when they differ or the Shipper decides something.
// It changes no receipt, no acceptance and no authority.
func (c *Controller) refreshGuidance(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.GuidanceRefresh,
	out *v1.ActResponse,
) error {
	r := s.release(i.Subject.Id)
	if r == nil || r.Host != "" {
		return stale("the record that carries out this Release holds its guidance")
	}
	if strings.TrimSpace(m.Reason) == "" {
		return invalid("say why the instructions are read again")
	}
	if err := s.decidable(r, m); err != nil {
		return err
	}
	q, err := c.guidanceRequest(ctx, s, r)
	if err != nil {
		return err
	}
	decides := m.Use+m.Text != ""
	switch {
	case decides:
		q.Decision = &guidance.Decision{Path: m.Path, Use: m.Use, Text: m.Text, Reason: m.Reason}
	case m.Path != "":
		q.Include = append(q.Include, m.Path)
	}
	next, err := guidance.Select(ctx, q)
	if err != nil {
		return invalid(err.Error())
	}
	last := latestGuidance(r)
	changed := guidance.Changed(last, next)
	unread := slices.DeleteFunc(slices.Clone(changed), func(path string) bool { return decides && path == m.Path })
	if len(m.Resume) > 0 && len(unread) > 0 {
		return stale("the instructions changed again: " + strings.Join(unread, ", ") +
			"; refresh without resume, read them and decide")
	}
	if last != nil && !decides && len(changed)+len(m.Reassess)+len(m.Resume) == 0 {
		out.Guidance = proto.CloneOf(last)
		return nil
	}
	next.Reason, next.Reassess, next.Resume = capture.Summary(m.Reason), m.Reassess, m.Resume
	c.recordGuidance(s, r, i.Id, next)
	reassessed(r, slices.Concat(m.Resume, m.Reassess)...)
	r.Reassessing = append(r.Reassessing, m.Reassess...)
	out.Guidance = proto.CloneOf(next)
	return nil
}

// decidable refuses to pause what is not pending, and to resume what is not
// paused, because the pause that was meant would stay in force.
func (s *state) decidable(r *v1.Release, m *v1.GuidanceRefresh) error {
	for _, at := range m.Resume {
		if !slices.Contains(r.Reassessing, at) {
			return invalid(at + " is not paused; these are: " + cmp.Or(strings.Join(r.Reassessing, ", "), "none"))
		}
	}
	return s.pendingAt(r, m.Reassess)
}

// pendingAt refuses to reopen what a Release has already done, and a pause that
// would hold nothing.
func (s *state) pendingAt(r *v1.Release, destinations []string) error {
	l, err := s.guarded(r.Candidate)
	if err != nil {
		return err
	}
	for _, dest := range destinations {
		if p := owes(&l, dest); p != nil {
			if p.Transition.Undoes() {
				return invalid(p.Transition.ID + " takes back a change of " + dest +
					", which no pause holds; propose another transition that replaces it")
			}
			continue
		}
		if !slices.Contains(r.Destinations, dest) && !slices.Contains(s.resources(), dest) {
			return invalid("this Release has nothing pending at " + dest)
		}
		if slices.ContainsFunc(r.Attempts, func(e *v1.Effect) bool {
			return e.Destination == dest && e.Confirmed && !e.Rollback
		}) {
			return invalid(dest + " already has a confirmed receipt, which stands; name only pending destinations")
		}
	}
	return nil
}

// owes finds the guarded operation that still has to change a resource, or nil.
// One that takes back a change comes last, because a pause does not hold it.
func owes(l *rollout.Ledger, resource string) *rollout.Progress {
	var undoing *rollout.Progress
	for n := range l.Transitions {
		p := &l.Transitions[n]
		if len(p.ReplacedBy) > 0 || !slices.ContainsFunc(p.Transition.Changes, func(change rollout.Change) bool {
			return change.Key() == resource && p.Receipt(change.Resource) == nil
		}) {
			continue
		}
		if !p.Transition.Undoes() {
			return p
		}
		undoing = p
	}
	return undoing
}

// reassessed ends the pause of destinations and resources. To publish there, to
// propose another operation or to resume the pending one is the Shipper's
// decision to go on under the instructions now on record.
func reassessed(r *v1.Release, decided ...string) {
	r.Reassessing = slices.DeleteFunc(r.Reassessing, func(at string) bool { return slices.Contains(decided, at) })
}

// pausedAt names what the Shipper has to decide about before a transition may
// go ahead. One resource holds all that its command changes, because the command
// cannot leave a part out. What takes back a change is not held.
func pausedAt(r *v1.Release, t *rollout.Transition) []string {
	if t.Undoes() {
		return nil
	}
	var out []string
	for _, change := range t.Changes {
		if slices.Contains(r.Reassessing, change.Key()) {
			out = append(out, change.Key())
		}
	}
	return out
}

// guidanceView reads the instructions of this record's Releases. Without an ID
// it lists every selection. A Candidate's ID gives the texts in force, and
// CANDIDATE/PATH or CANDIDATE/guidance-N one document or one earlier selection.
func (c *Controller) guidanceView(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	r *v1.InspectRequest,
) (*connect.Response[v1.InspectResponse], error) {
	candidate, name, narrowed := strings.Cut(r.Id, "/")
	view, err := knowledge.View(s.Design, i, "releases", candidate)
	if err != nil {
		return nil, invalid(err.Error())
	}
	out := &v1.InspectResponse{Version: s.version}
	if candidate == "" {
		for _, release := range view.Releases {
			out.Guidance = append(out.Guidance, release.Guidance...)
		}
		return connect.NewResponse(out), nil
	}
	if len(view.Releases) == 0 || latestGuidance(view.Releases[len(view.Releases)-1]) == nil {
		return nil, invalid("no guidance is recorded for " + candidate)
	}
	release := view.Releases[len(view.Releases)-1]
	chosen := latestGuidance(release)
	if !completed(release) {
		chosen.Newer = c.newerGuidance(ctx, s, release)
	}
	if narrowed {
		if chosen = selected(release, name); chosen == nil {
			return nil, invalid("name a document or a selection of " + candidate + ", not " + name)
		}
	}
	if failure := c.restoreGuidance(ctx, cmp.Or(chosen.Record, release.Host, s.id), chosen, ""); failure != nil {
		return nil, failure
	}
	out.Guidance = []*v1.ReleaseGuidance{chosen}
	return connect.NewResponse(out), nil
}

// newerGuidance names the instructions that a refresh would change now. The
// record stays readable when the source revisions are not.
func (c *Controller) newerGuidance(ctx context.Context, s *state, r *v1.Release) []string {
	q, err := c.guidanceRequest(ctx, s, r)
	if err != nil {
		return nil
	}
	q.Compare = true
	now, err := guidance.Select(ctx, q)
	if err != nil {
		return nil
	}
	return guidance.Changed(latestGuidance(r), now)
}

// selected narrows a Release's guidance to one earlier selection or to one
// document of the selected version.
func selected(r *v1.Release, name string) *v1.ReleaseGuidance {
	g := latestGuidance(r)
	id, path, narrowed := strings.Cut(name, "/")
	for _, version := range r.Guidance {
		if version.Id == id {
			if !narrowed {
				return version
			}
			g, name = version, path
			break
		}
	}
	for _, d := range g.Documents {
		if d.Path == name {
			g.Documents = []*v1.GuidanceDocument{d}
			return g
		}
	}
	return nil
}

// restoreGuidance returns the stored texts of documents with one source, or of
// all documents.
func (c *Controller) restoreGuidance(ctx context.Context, record string, g *v1.ReleaseGuidance, source string) error {
	const previewBytes = 64 << 10
	remaining := previewBytes
	index := source == "" && len(g.Documents) > 1
	for _, d := range g.Documents {
		if source != "" && d.Source != source {
			continue
		}
		for _, t := range []*v1.GuidanceText{d.Effective, d.Main, d.Branch} {
			if t.GetDigest() == "" {
				continue
			}
			body, err := c.db.DeliveryOutput(ctx, record, guidanceBody+t.Digest)
			if err != nil {
				return fmt.Errorf("retrieve guidance: %w", err)
			}
			if index && len(body) > remaining {
				return nil
			}
			remaining -= len(body)
			t.Text = string(body)
		}
	}
	return nil
}

// Guide reads or proposes a project's instructions for the owner.
func (c *Controller) Guide(
	ctx context.Context,
	r *connect.Request[v1.GuideRequest],
) (*connect.Response[v1.GuideResponse], error) {
	if r.Header().Get(protocol.HeaderSession) != "" {
		return nil, denied("read a guide with the delivery tools of this session")
	}
	if err := c.authorize(ctx, ""); err != nil {
		return nil, err
	}
	out, err := readGuide(ctx, r.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(out), nil
}

// readGuide shows which instructions a Release of a revision would get, and
// turns a proposed guide into a patch. It needs no Design, records nothing and
// starts nothing.
func readGuide(ctx context.Context, q *v1.GuideRequest) (*v1.GuideResponse, error) {
	if !filepath.IsAbs(q.Repository) {
		return nil, invalid("name the absolute path of a Git checkout on the controller")
	}
	found, err := guidance.Select(ctx, guidance.Request{
		Repository: q.Repository, Integration: q.Integration, Shipped: q.Revision, Include: q.Include, Preview: true,
	})
	if err != nil {
		return nil, invalid(err.Error())
	}
	out := &v1.GuideResponse{Guidance: found}
	if strings.TrimSpace(q.Proposal) == "" {
		return out, nil
	}
	if out.Proposal, err = guidance.Propose(ctx, q.Repository, found.Main, q.Path, q.Proposal); err != nil {
		return nil, invalid(err.Error())
	}
	return out, nil
}
