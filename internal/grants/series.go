package grants

import (
	"context"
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

func (b *Broker) seriesEligible(e *waiter) bool {
	q := e.req
	w, p, d := q.Writer, q.Provenance, q.Submitted
	if q.Kind != KindCommand || w.Step == "" || q.GrantID != "" || q.RemoteOnly || q.Fleet != nil ||
		q.Host != w.Host || q.Workspace != w.Workspace || q.Repository != w.Workspace || q.Epic != w.Epic ||
		q.SignalID == "" || q.SignalID != q.Ref || p.GetSession() != w.Step || p.GetRole() != w.Agent ||
		p.GetProject() == "" || p.GetEnvironment() == "" || p.GetWorkload() == "" || q.Limit <= 0 ||
		b.sampleHost == nil || !b.memberRequest(e) || e.admit.Request != "" || e.unattached || e.restored {
		return false
	}
	// Missing CPU or memory is not a zero-cost request. The submitted common
	// bounds must cover the current estimate, including comparable history.
	x := e.expected
	if d == nil || d.GpuCount == nil || d.VramBytes == nil || !x.Measured || x.Cores() <= 0 || x.PeakBytes <= 0 || x.Cores() > d.GetCpuCores() || x.PeakBytes > d.GetRamBytes() ||
		x.GPU > float64(d.GetGpuCount()) || x.VRAMBytes > d.GetVramBytes() ||
		(x.Machine != "" && x.Machine != q.Host) ||
		x.Instance != "" {
		return false
	}
	for _, n := range q.Needs {
		if n.Host != q.Host {
			return false
		}
	}
	for key := range b.holds {
		if key.host == q.Host {
			return false
		}
	}
	return true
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
	for _, args := range q.Related {
		s.remaining = append(s.remaining, slices.Clone(args))
	}
	b.series[s.writer.Step] = s
	e.series = s
	e.seriesSince = b.now()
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

// Match only on arrival. An earlier wait, denial, requeue or another live
// stream must never turn into a retrospective approval.
func (b *Broker) claimSeriesLocked(e *waiter) {
	q := e.req
	s := b.series[q.Provenance.GetSession()]
	if s == nil || q.Kind != KindCommand {
		return
	}
	if s.busy || len(s.remaining) == 0 || len(q.Related) != 0 || !b.seriesEligible(e) || !b.now().Before(s.expires) ||
		q.Writer != s.writer || q.Project != s.project || q.Provenance.Project != s.repository ||
		q.Provenance.Environment != s.environment || q.Limit != s.limit || !proto.Equal(q.Submitted, s.submitted) ||
		e.poolsJSON != s.pools || !slices.Equal(s.needs, q.Needs) || !slices.EqualFunc(s.routes, q.Routes, sameRoute) ||
		!slices.Equal(s.remaining[0], q.Command) {
		b.revokeSeriesLocked(s)
		return
	}
	s.remaining = s.remaining[1:]
	s.busy = true
	e.series = s
	e.seriesSince = b.now()
	e.review.expected = e.expected
	e.review.places = slices.Clone(s.places)
}

func (b *Broker) seriesViewLocked(w *Waiting, e *waiter) {
	s := e.series
	if s == nil {
		return
	}
	sample := b.samples[e.req.Host]
	if b.series[s.writer.Step] != s || !b.now().Before(s.expires) || !b.seriesEligible(e) ||
		w.awaitingCapacity() || !slices.Equal(w.Candidates, s.places) || e.seriesSince.IsZero() && !sample.read {
		b.revokeSeriesLocked(s)
		e.series = nil
		e.req.Related = nil
		return
	}
	if !e.seriesSince.IsZero() {
		return
	}
	w.needsReview = false
	w.Admitted = false
	if len(w.Candidates) > 0 {
		w.Candidates = w.Candidates[:1]
	}
}

func (b *Broker) storeMemberGrantLocked(ctx context.Context, e *waiter, row store.GrantRow) error {
	s := e.series
	if s == nil {
		return b.store.AddGrant(ctx, row)
	}
	admission := store.WriterAdmission{
		Writer:   s.writer,
		Request:  e.req.SignalID,
		Previous: s.previous,
		Expires:  s.expires,
	}
	if err := b.store.AddWriterGrant(ctx, row, admission, b.now); err != nil {
		return err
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
