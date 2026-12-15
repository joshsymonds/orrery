package grants

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// A view owns its read transaction's values. Only immutable request metadata
// and stream cancellation travel out of the broker lock to the probes.
type rulingView struct {
	state   store.FleetRestore
	streams map[string]*waiter
	loads   []reservationLoad
}

type reservationLoad struct {
	lease  *fleetv1.FleetRecord
	charge fleet.Allocation
	row    store.GrantRow
}

func (b *Broker) rulingView(ctx context.Context) (rulingView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var view rulingView
	if err := b.readyLocked(); err != nil {
		return view, err
	}
	state, err := b.readFleet(ctx)
	if err != nil {
		return view, err
	}
	view.state = state
	view.streams = make(map[string]*waiter)
	for _, entry := range b.waiting {
		view.streams[entry.id] = entry
	}
	for _, entry := range b.attached {
		if entry.req.Fleet != nil {
			view.streams[entry.id] = entry
		}
	}
	view.loads = reservations(state)
	return view, nil
}

func reservations(state store.FleetRestore) []reservationLoad {
	grants := make(map[string]store.GrantRow)
	for _, row := range state.Grants {
		grants[row.ID] = row
	}
	charges := make(map[string]fleet.Allocation)
	for _, decision := range state.Decisions {
		maps.Copy(charges, decision.Allocations)
	}
	var loads []reservationLoad
	for _, history := range state.Histories {
		owner, lease := store.FleetOwner(history)
		if lease == nil {
			owner, lease = residueOwner(state, history)
		}
		if lease == nil {
			continue
		}
		charge, ok := charges[owner.LeaseID]
		if !ok {
			charge = fleet.Allocation{
				CPU:     history.Request.Minimum.GetCpuCores(),
				RAM:     history.Request.Minimum.GetRamBytes(),
				Devices: int64(len(lease.GetLease().DeviceIds)),
			}
		}
		row, live := grants[owner.GrantID]
		if !live {
			// A released workspace (or a lost grant row) still owns the
			// exact members from the admission, across all projects.
			row.ID = owner.GrantID
			for _, m := range useFor(state, owner).Placement.Members {
				row.Members = append(row.Members, store.GrantMember{Host: m.Host, Pool: m.Pool, Member: m.Name})
			}
		}
		loads = append(loads, reservationLoad{lease: lease, charge: charge, row: row})
		delete(grants, owner.GrantID)
	}
	for _, row := range state.Grants {
		if _, ok := grants[row.ID]; ok {
			loads = append(loads, reservationLoad{row: row})
		}
	}
	return loads
}

func dimensions(wire *fleetv1.FleetDimensions) fleet.Dimensions {
	if wire == nil {
		return fleet.Dimensions{}
	}
	return fleet.Dimensions{
		CPUCores:  wire.CpuCores,
		RAMBytes:  wire.RamBytes,
		GPUCount:  wire.GpuCount,
		VRAMBytes: wire.VramBytes,
	}
}

func (view rulingView) running(page *fleet.BoardPage) {
	for _, load := range view.loads {
		id := load.lease.GetRequestId()
		history := historyFor(view.state, id)
		owner, _ := store.FleetOwner(history)
		if owner.LeaseID == "" && load.lease != nil {
			owner, _ = residueOwner(view.state, history)
		}
		minimum := dimensions(history.Request.GetMinimum())
		lease := fleet.LeaseView{RequestID: id, LeaseID: owner.LeaseID, Lease: load.lease.GetLease(), Minimum: minimum}
		for _, member := range load.row.Members {
			lease.Members = append(
				lease.Members,
				fleet.Member{Host: member.Host, Pool: member.Pool, Name: member.Member},
			)
		}
		if load.lease == nil {
			lease.Lease = &fleetv1.FleetLease{GrantId: load.row.ID}
			owner.GrantID = load.row.ID
		}
		page.Leases = append(page.Leases, lease)
		run := fleet.RunningAttempt{
			Use:             useFor(view.state, owner),
			Started:         load.row.Granted,
			Minimum:         minimum,
			Estimate:        dimensions(history.Request.GetEstimate()),
			EffectUncertain: true,
		}
		if stream := view.streams[id]; stream != nil {
			run.Restartable = stream.req.Fleet.Restartable
			run.EffectUncertain = claimed(view.state, owner)
		}
		for _, reason := range view.state.Pending {
			if reason.Handoff != nil && store.SameAttempt(reason.Handoff.Process.Attempt, owner) {
				run.Process = reason.Handoff.Process
			}
		}
		page.Running = append(page.Running, run)
	}
}

func (view rulingView) waiting(entry store.FleetQueueEntry, now time.Time) fleet.WaitingRequest {
	id := entry.Version.RequestID
	request := historyFor(view.state, id).Request
	item := fleet.WaitingRequest{
		Version:        entry.Version,
		State:          entry.State,
		Arrived:        entry.Arrived,
		Age:            max(0, now.Sub(entry.Arrived)),
		PriorAttemptID: entry.PreviousAttemptID,
		Keys:           request.GetKeys(),
		Origin:         request.GetOrigin(),
		Minimum:        dimensions(request.GetMinimum()),
		Estimate:       dimensions(request.GetEstimate()),
	}
	if entry.Diagnostic != nil {
		item.Keys = entry.Diagnostic.Keys
		item.Findings = entry.Diagnostic.Findings
	}
	if len(item.Keys) > 0 {
		item.Project = item.Keys[0].Repository
		item.Kind = item.Keys[0].Kind.String()
	}
	if stream := view.streams[id]; stream != nil {
		item.Project = stream.req.Project
		item.Kind = string(stream.req.Kind)
	}
	var revision int64
	for _, decision := range view.state.Decisions {
		for _, target := range decision.Targets {
			if target.Version.RequestID != id || target.Version.Revision <= revision {
				continue
			}
			revision = target.Version.Revision
			item.LastDecisionID = decision.ID
			item.DecisionLatency = target.Latency
			for _, action := range decision.Batch.Actions {
				if action.Target != nil && *action.Target == target.Version {
					item.Reason = action.Reason
				}
			}
		}
	}
	return item
}

// Snapshot durably publishes the entire cross-project view before returning a page.
func (b *Broker) Snapshot(ctx context.Context, limit int) (fleet.BoardPage, error) {
	view, err := b.rulingView(ctx)
	if err != nil {
		return fleet.BoardPage{}, err
	}
	state := view.state
	page := fleet.BoardPage{
		Snapshot: fleet.SnapshotRef{ID: rand.Text(), Generation: state.Generation},
		AsOf:     b.now(),
		Holds:    state.Holds,
		Reasons:  state.Pending,
		Signals:  b.FleetSignals(),
	}
	for _, hold := range state.OperatorHolds {
		page.OperatorHolds = append(page.OperatorHolds, fleet.PoolHold{Host: hold.Host, Member: hold.Member})
	}
	view.running(&page)
	versions := sha256.New()
	for _, entry := range state.Queue {
		if entry.State != store.FleetWaiting {
			continue
		}
		item := view.waiting(entry, page.AsOf)
		if entry.Diagnostic == nil {
			version := b.candidates(ctx, view, &item, page.Snapshot.ID)
			fmt.Fprintf(versions, "%q:%q;", entry.Version.RequestID, version)
		}
		page.Waiting = append(page.Waiting, item)
	}
	page.Snapshot.FactsVersion = fmt.Sprintf("%x", versions.Sum(nil))
	page.Totals = fleet.BoardCounts{
		Waiting:       len(page.Waiting),
		Running:       len(page.Running),
		Leases:        len(page.Leases),
		OperatorHolds: len(page.OperatorHolds),
		Holds:         len(page.Holds),
		Reasons:       len(page.Reasons),
		Signals:       len(page.Signals),
	}
	if writeErr := b.commit(ctx, store.FleetCommit{Snapshot: &page}); writeErr != nil {
		return fleet.BoardPage{}, writeErr
	}
	return pageAt(page, 0, limit), nil
}

func (b *Broker) candidates(ctx context.Context, view rulingView, item *fleet.WaitingRequest, snapshot string) string {
	id := item.Version.RequestID
	stream := view.streams[id]
	inventory, failure := b.fresh(ctx, view, stream, id)
	if failure.Code != "" {
		item.Findings = append(item.Findings, failure)
		return ""
	}
	item.Findings = append(item.Findings, inventory.Findings...)
	for _, key := range slices.Sorted(maps.Keys(inventory.Routes)) {
		candidate := inventory.Routes[key]
		item.Exclusive = candidate.Profile.Exclusive
		for _, members := range selections(stream.req) {
			place := fleet.Placement{
				Destination: candidate.Destination,
				RouteID:     key,
				DeviceIDs:   candidate.DeviceIDs,
				Members:     members,
				HolderID:    holderToken(snapshot, id, inventory.Version),
			}
			checked := b.checkSelection(view, stream, inventory, place, "")
			if len(checked.findings) > 0 {
				item.Findings = append(item.Findings, checked.findings...)
				continue
			}
			item.Eligible = append(item.Eligible, checked.eligible)
		}
	}
	if stream.req.Fleet.Client != nil && len(item.Eligible) == 0 && len(item.Findings) == 0 {
		item.Findings = append(
			item.Findings,
			fleet.Diagnostic{
				Code:    "client-route",
				Field:   "route",
				Summary: "No authorized local placement for this client.",
			},
		)
	}
	return inventory.Version
}

// This opaque selector also fences the per-occurrence private facts version;
// neither the actual holder directory nor the private version goes on the board.
func holderToken(snapshot, id, version string) string {
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%q:%q:%q", snapshot, id, version)))
}

// Enumerate alternatives, never pick the first available member.
func selections(req Request) [][]fleet.Member {
	sets := [][]fleet.Member{nil}
	for _, need := range req.Needs {
		index := slices.IndexFunc(
			req.Pools,
			func(def pools.Pool) bool { return def.Host == need.Host && def.Name == need.Pool },
		)
		if index < 0 {
			return nil
		}
		var next [][]fleet.Member
		for _, set := range sets {
			memberSets(need, req.Pools[index].Members, set, &next)
		}
		sets = next
	}
	return sets
}
func memberSets(need Need, names []string, set []fleet.Member, out *[][]fleet.Member) {
	if need.Count == 0 {
		*out = append(*out, slices.Clone(set))
		return
	}
	for i, name := range names {
		if len(names)-i < need.Count {
			return
		}
		remaining := need
		remaining.Count--
		memberSets(remaining, names[i+1:], append(set, fleet.Member{Host: need.Host, Pool: need.Pool, Name: name}), out)
	}
}

// FleetPage uses the persisted board, including when the live head has moved.
func (b *Broker) FleetPage(ctx context.Context, req fleet.PageRequest) (fleet.BoardPage, error) {
	if err := b.ready(); err != nil {
		return fleet.BoardPage{}, err
	}
	page, err := b.rulings.Journal.ReadFleetSnapshot(ctx, req.Snapshot.ID)
	if err != nil {
		return fleet.BoardPage{}, fmt.Errorf("page snapshot: %w", err)
	}
	offset := 0
	if req.Cursor != "" {
		offset, err = strconv.Atoi(req.Cursor)
	}
	if err != nil || offset < 0 || page.Snapshot != req.Snapshot {
		return fleet.BoardPage{}, fleet.ErrStaleRuling
	}
	return pageAt(page, offset, req.Limit), nil
}

func pageAt(page fleet.BoardPage, offset, limit int) fleet.BoardPage {
	if limit <= 0 {
		limit = int(^uint(0) >> 1)
	}
	start := offset
	left := limit
	page.Waiting = part(page.Waiting, &offset, &left)
	page.Running = part(page.Running, &offset, &left)
	page.Leases = part(page.Leases, &offset, &left)
	page.OperatorHolds = part(page.OperatorHolds, &offset, &left)
	page.Holds = part(page.Holds, &offset, &left)
	page.Reasons = part(page.Reasons, &offset, &left)
	page.Signals = part(page.Signals, &offset, &left)
	totals := page.Totals
	total := totals.Waiting + totals.Running + totals.Leases + totals.OperatorHolds + totals.Holds + totals.Reasons + totals.Signals
	if left == 0 && start+limit < total {
		page.Next = strconv.Itoa(start + limit)
	}
	return page
}
func part[T any](items []T, offset, left *int) []T {
	skip := min(*offset, len(items))
	*offset -= skip
	count := min(*left, len(items)-skip)
	*left -= count
	return items[skip : skip+count]
}
