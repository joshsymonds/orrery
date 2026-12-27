package delivery

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleet "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The snapshot has the dispatches, consumer links and current commission.
// Health and open steps can change independently of the Design version.
// Like source and search, return transient text in Diff, never as evidence.
func (c *Controller) pressureView(
	ctx context.Context,
	actor string,
	req *v1.InspectRequest,
) (*connect.Response[v1.InspectResponse], error) {
	if req.Await || req.AfterVersion != 0 || req.Cursor != 0 {
		return nil, invalid("inspect pressure by attempt id without waiting or a cursor")
	}
	s, err := c.snapshot(ctx, req.DesignId)
	if err != nil {
		return nil, err
	}
	if s.version == 0 {
		return nil, refuse(connect.CodeNotFound, "unknown Design")
	}
	i := s.invocation(actor)
	if actor != "" && (i.GetRole() != engineer || i.State != running || !s.authorized(i)) {
		return nil, denied("inspect pressure as the responsible Engineer")
	}
	a := s.visibleAttempt(i, req.Id)
	if a == nil {
		return nil, denied("select an accessible attempt")
	}
	return connect.NewResponse(&v1.InspectResponse{
		Version: s.version, Diff: c.pressure(ctx, s, actor, a),
	}), nil
}

func (c *Controller) pressure(ctx context.Context, s *state, actor string, a *v1.CommandAttempt) string {
	// The fleet key is fixed at dispatch. Placement can change and the OS
	// hostname in a capture receipt need not be a fleet name.
	if a.Host == "" {
		return "Attempt host unknown. Pressure unavailable."
	}
	now := c.now()
	var b strings.Builder
	fmt.Fprintf(&b, "Attempt %q (%s) on %q as of %s.\n", a.Id, a.GetStatus().GetPhase(), a.Host, pressureTime(now))
	from, to := time.UnixMilli(a.Started), now
	until := "now"
	if a.Ended != 0 {
		to = time.UnixMilli(a.Ended)
		until = pressureTime(to)
	}
	window := a.Started != 0 && !to.Before(from) && !to.After(now)
	if window {
		fmt.Fprintf(&b, "Dispatch window %s to %s (%s, includes setup and waits). %s\n",
			pressureTime(from), until, to.Sub(from).Truncate(time.Millisecond), c.windowLoad(ctx, a.Host, from, to))
	} else {
		b.WriteString("Dispatch window unavailable.\n")
	}
	fmt.Fprintf(&b, "Latest fleet health %s. Load is the 1-minute average per CPU. Memory is percent in use.\n",
		c.latestLoad(ctx, a.Host, now))
	overlap, open := competingAttempts(s.Attempts, a, to.UnixMilli())
	b.WriteString("Other dispatches recorded on this host for this Design (")
	if window {
		fmt.Fprintf(&b, "overlapping %d, ", overlap)
	}
	fmt.Fprintf(&b, "open now %d). %s", open, c.openSteps(ctx, a.Host, actor))
	return b.String()
}

func (c *Controller) openSteps(ctx context.Context, host, actor string) string {
	rows, err := c.db.RunningStepListings(ctx)
	if err != nil {
		return "Host step count unavailable."
	}
	count := 0
	for _, step := range rows {
		if step.Host == host && step.ID != actor {
			count++
		}
	}
	return fmt.Sprintf("Host-wide count of other open steps %d (includes held, excludes caller).", count)
}

// There is one attempt per physical dispatch, even when several operations
// share it. These intervals include preparation and waiting for a host.
func competingAttempts(attempts []*v1.CommandAttempt, target *v1.CommandAttempt, end int64) (overlap, open int) {
	for _, a := range attempts {
		if a == target || a.Host != target.Host || a.Started == 0 {
			continue
		}
		if a.Ended == 0 {
			open++
		}
		until := end
		if a.Ended != 0 {
			until = min(end, a.Ended)
		}
		if max(a.Started, target.Started) < until {
			overlap++
		}
	}
	return overlap, open
}

func pressureTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// Read only numeric fleet readings. Health can also contain arbitrary status
// output and diagnostics. A missing reading must not turn into a measured zero.
func pressureSample(row store.HostHealth) (time.Time, *fleet.HostReadings) {
	var h fleet.Health
	if proto.Unmarshal(row.Health, &h) != nil || h.Time.CheckValid() != nil {
		return row.HostTime, nil
	}
	at := h.Time.AsTime()
	r := h.Readings
	if h.ReadingsUnread != "" || r == nil {
		return at, nil
	}
	if r.LoadPercent < 0 || math.IsNaN(r.LoadPercent) || math.IsInf(r.LoadPercent, 0) ||
		r.MemoryPercent < 0 || r.MemoryPercent > 100 || math.IsNaN(r.MemoryPercent) {
		return at, nil
	}
	return at, r
}

func (c *Controller) latestLoad(ctx context.Context, host string, now time.Time) string {
	row, found, err := c.db.NewestHostHealth(ctx, host)
	if err != nil {
		return "unavailable"
	}
	if !found {
		return "missing"
	}
	at, r := pressureSample(row)
	freshness := "recent"
	switch {
	case row.Received.After(now) || at.After(now):
		freshness = "future timestamp"
	case !fleetctl.Online(row.Received, now) || !fleetctl.Online(at, now):
		freshness = "stale"
	}
	summary := "readings unavailable"
	if r != nil {
		summary = fmt.Sprintf("load %.4g%%, memory %.4g%%", r.LoadPercent, r.MemoryPercent)
	}
	return fmt.Sprintf("%s (host %s, received %s), %s",
		freshness, pressureTime(at), pressureTime(row.Received), summary)
}

func (c *Controller) windowLoad(ctx context.Context, host string, from, to time.Time) string {
	rows, err := c.db.HostHealthBetween(ctx, host, from, to)
	if err != nil {
		return "Fleet health unavailable."
	}
	if len(rows) == 0 {
		return "No readings (no retained fleet reports in window)."
	}
	var n int
	var lowLoad, highLoad, lowMemory, highMemory float64
	var first, last time.Time
	for _, row := range rows {
		// The store selects by controller receipt second. Use the precise
		// host timestamp to exclude late and boundary reports.
		at, r := pressureSample(row)
		if r == nil || at.Before(from) || at.After(to) {
			continue
		}
		if n == 0 {
			first, lowLoad, lowMemory = row.Received, r.LoadPercent, r.MemoryPercent
		}
		n++
		last = row.Received
		lowLoad, highLoad = min(lowLoad, r.LoadPercent), max(highLoad, r.LoadPercent)
		lowMemory, highMemory = min(lowMemory, r.MemoryPercent), max(highMemory, r.MemoryPercent)
	}
	if n == 0 {
		return fmt.Sprintf("0/%d reports with usable in-window readings.", len(rows))
	}
	coverage := fmt.Sprintf("%d/%d reports with usable in-window readings (received %s to %s).",
		n, len(rows), pressureTime(first), pressureTime(last))
	return fmt.Sprintf(
		"%s Load %.4g%%–%.4g%%, memory %.4g%%–%.4g%%.",
		coverage,
		lowLoad,
		highLoad,
		lowMemory,
		highMemory,
	)
}
