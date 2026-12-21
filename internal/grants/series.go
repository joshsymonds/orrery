package grants

import (
	"context"
	"fmt"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

const memberSeries = "local_series"

// A declaration authorizes nothing. Only a live member offer can install a
// series. Each subsequent enqueue consumes exactly its next argv, once, and
// still needs a new host reading, Plan assignment and durable grant.
type commandSeries struct {
	writer                           store.CommandWriter
	project, repository, environment string
	pools, offer, first              string
	previous                         string
	needs                            []Need
	routes                           []Route
	places                           []Candidate
	limit                            time.Duration
	submitted                        *fleetv1.FleetDimensions
	remaining                        [][]string
	expires                          time.Time
	stop                             func() bool
	busy                             bool
}

func (q Request) fromWriter() bool {
	w, p := q.Writer, q.Provenance
	sameWorkspace := q.Workspace == w.Workspace && q.Repository == w.Workspace
	return w.Step != "" && q.Host == w.Host && sameWorkspace && q.Epic == w.Epic &&
		q.SignalID != "" && q.SignalID == q.Ref &&
		p.GetSession() == w.Step && p.GetRole() == w.Agent &&
		p.GetProject() != "" && p.GetEnvironment() != "" && p.GetWorkload() != ""
}

// The writer must declare all dimensions, including explicit zeros for
// CPU-only work. History and floors can take a run out of bounds.
func (e *waiter) withinSeriesDemand() bool {
	d, x := e.req.Submitted, e.expected
	return d != nil && d.GpuCount != nil && d.VramBytes != nil && x.Measured &&
		x.Cores() > 0 && x.PeakBytes > 0 && x.Cores() <= d.GetCpuCores() && x.PeakBytes <= d.GetRamBytes() &&
		x.GPU <= float64(d.GetGpuCount()) && x.VRAMBytes <= d.GetVramBytes()
}

func (b *Broker) seriesOrigin(e *waiter) bool {
	host := e.req.Host
	if e.req.RemoteOnly || (e.expected.Machine != "" && e.expected.Machine != host) || e.expected.Instance != "" {
		return false
	}
	for _, n := range e.req.Needs {
		if n.Host != host {
			return false
		}
	}
	for key := range b.holds {
		if key.host == host {
			return false
		}
	}
	return true
}

func (b *Broker) seriesEligible(e *waiter) bool {
	q := &e.req
	return q.Kind == KindCommand && q.GrantID == "" && q.Fleet == nil && q.Limit > 0 && q.fromWriter() &&
		b.sampleHost != nil && b.memberRequest(e) && e.admit.Request == "" && !e.unattached && !e.restored &&
		e.withinSeriesDemand() && b.seriesOrigin(e)
}

// Check for overlap before taking the broker lock. This only filters
// proposals. AddWriterGrant rechecks the sequence atomically at admission.
func (b *Broker) prepareWriterProposal(ctx context.Context, q *Request) {
	runs, err := b.store.OpenStepCommands(ctx, q.Writer.Step)
	if err != nil || len(runs) != 1 || runs[0].State != store.CommandQueued || fmt.Sprintf("c%d", runs[0].ID) != q.Ref {
		b.logger.InfoContext(ctx, "Warden series needs a single queued writer command", "request", q.Ref, "err", err)
		// A new proposal must not consume an earlier series even when
		// this proposal cannot be offered.
		q.Writer = store.CommandWriter{}
		q.Related = nil
	}
}

func cloneCommands(plan [][]string) [][]string {
	copyPlan := slices.Clone(plan)
	for i, args := range copyPlan {
		copyPlan[i] = slices.Clone(args)
	}
	return copyPlan
}

func (b *Broker) issueSeriesLocked(ctx context.Context, e *waiter, d MemberDecision) {
	q := e.req
	if b.series == nil {
		b.series = make(map[string]*commandSeries)
	}
	duration := time.Duration(d.Seconds) * time.Second
	s := &commandSeries{
		writer: q.Writer, project: q.Project, repository: q.Provenance.Project, environment: q.Provenance.Environment,
		pools: e.poolsJSON, needs: slices.Clone(q.Needs), places: slices.Clone(e.review.places),
		limit: q.Limit, submitted: proto.CloneOf(q.Submitted), offer: d.Token, first: q.SignalID,
		expires: b.now().Add(duration), busy: true,
	}
	for _, r := range q.Routes {
		r.Argv, r.Classes = slices.Clone(r.Argv), slices.Clone(r.Classes)
		s.routes = append(s.routes, r)
	}
	s.remaining = q.Related
	e.req.Related = nil
	b.series[s.writer.Step] = s
	e.series = s
	e.seriesSample = b.sampleSeq + 1
	s.stop = b.afterFunc(duration, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.series[s.writer.Step] == s {
			b.revokeSeriesLocked(s)
			b.settleLocked(ctx)
		}
	})
}

func (b *Broker) revokeSeriesLocked(s *commandSeries) {
	if s != nil && b.series[s.writer.Step] == s {
		delete(b.series, s.writer.Step)
		s.stop()
	}
}

func sameRoute(a, b Route) bool {
	return a.Runner == b.Runner && a.MachineEnv == b.MachineEnv && slices.Equal(a.Argv, b.Argv) &&
		slices.Equal(a.Classes, b.Classes)
}

func (s *commandSeries) matches(e *waiter) bool {
	q := &e.req
	return q.Writer.SameTurn(s.writer) && q.Project == s.project && q.Provenance.Project == s.repository &&
		q.Provenance.Environment == s.environment && q.Limit == s.limit && proto.Equal(q.Submitted, s.submitted) &&
		e.poolsJSON == s.pools && slices.Equal(s.needs, q.Needs) && slices.EqualFunc(s.routes, q.Routes, sameRoute) &&
		len(s.remaining) > 0 && slices.Equal(s.remaining[0], q.Command)
}

// Match only on arrival. An earlier wait, denial, requeue or another live
// stream must never turn into a retrospective approval.
func (b *Broker) claimSeriesLocked(e *waiter) {
	q := e.req
	s := b.series[q.Provenance.GetSession()]
	if s == nil {
		return
	}
	if s.busy || len(q.Related) != 0 || !b.seriesEligible(e) || !b.now().Before(s.expires) || !s.matches(e) {
		b.revokeSeriesLocked(s)
		return
	}
	s.remaining = s.remaining[1:]
	s.busy = true
	e.series = s
	e.seriesSample = b.sampleSeq + 1
	e.review.expected = e.expected
	e.review.places = slices.Clone(s.places)
}

func (b *Broker) sampledSeriesLocked(host string, seq uint64) {
	for _, entry := range b.waiting {
		if entry.series != nil && entry.req.Host == host && seq >= entry.seriesSample {
			entry.seriesSample = 0
		}
	}
}

func (b *Broker) seriesViewLocked(w *Waiting, e *waiter) {
	s := e.series
	if s == nil {
		return
	}
	sample := b.samples[e.req.Host]
	expired := !b.now().Before(s.expires)
	changed := !slices.Equal(w.Candidates, s.places)
	if b.series[s.writer.Step] != s || expired || !b.seriesEligible(e) ||
		w.awaitingCapacity() || changed || e.seriesSample == 0 && !sample.read {
		b.logger.Info("Warden command series invalidated", "request", e.req.SignalID, "offer", s.offer,
			"expired", expired, "host_read", sample.read, "routes_changed", changed)
		b.revokeSeriesLocked(s)
		e.series = nil
		e.req.Related = nil
		return
	}
	if e.seriesSample != 0 {
		w.memberWait = WaitFreshReading
		return
	}
	w.memberWait = ""
	w.Admitted = false
	if len(w.Candidates) > 0 {
		w.Candidates = w.Candidates[:1]
	}
}

func (b *Broker) storeMemberGrantLocked(ctx context.Context, e *waiter, row store.GrantRow) error {
	s := e.series
	if s == nil {
		if err := b.store.AddGrant(ctx, row); err != nil {
			return fmt.Errorf("store grant %s: %w", row.ID, err)
		}
		return nil
	}
	admission := store.WriterAdmission{
		Writer:   s.writer,
		Request:  e.req.SignalID,
		Previous: s.previous,
		Expires:  s.expires,
	}
	if err := b.store.AddWriterGrant(ctx, row, admission, b.now); err != nil {
		return fmt.Errorf("store grant %s: %w", row.ID, err)
	}
	s.previous = e.req.SignalID
	b.logger.InfoContext(
		ctx,
		"Warden command series grant",
		"offer",
		s.offer,
		"first",
		s.first,
		"request",
		e.req.SignalID,
		"grant",
		row.ID,
		"remaining",
		len(s.remaining),
	)
	return nil
}
