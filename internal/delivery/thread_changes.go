package delivery

import (
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// A Design's internal progress is not a repository status change. Compare
// only what the Shipper could show, including a withdrawal of an instruction
// retained by the lane after the originating Design closed.
func (c *Controller) notifyDesign(s *state) {
	if c.ThreadChanges == nil || len(s.Agreements) == 0 {
		return
	}
	repo := s.agreement().Repository
	l := &lane{ShippingLane: &v1.ShippingLane{Repository: repo}}
	facts := c.shipFacts(l, []*state{s})
	fields := append([]string{repo, s.Execution.String()}, facts.rows...)
	// Learning a workspace joins histories even when the queue is unchanged.
	for _, inv := range s.Invocations {
		if inv.Workspace != "" {
			fields = append(fields, inv.Host, inv.Workspace)
		}
	}
	for _, instruction := range s.Instructions {
		if instruction.Withdraw != "" {
			fields = append(fields, instruction.Withdraw)
		}
	}
	digest := digestID(fields...)
	if prior, ok := c.threadIndex.changes.Swap(s.id, digest); !ok || prior != digest {
		c.notifyShipper(repo)
	}
}

type roleTimer struct {
	deadline int64
	stop     func() bool
}

// The next time boundary is a projection change only. It must never wake
// the release queue or start a role. The next read arms the following one.
func (c *Controller) armRole(id string, l *lane, designs []*state) {
	if c.ThreadChanges == nil {
		return
	}
	now := c.now()
	next := nextHoldBoundary(now, l, designs)
	idx := &c.threadIndex
	idx.Lock()
	defer idx.Unlock()
	if idx.stopped || idx.timers[id].deadline == next {
		return
	}
	if old, ok := idx.timers[id]; ok {
		old.stop()
		delete(idx.timers, id)
	}
	if next == 0 {
		return
	}
	if idx.timers == nil {
		idx.timers = map[string]roleTimer{}
	}
	notify := c.ThreadChanges
	stop := c.intervals.AfterFunc(time.UnixMilli(next).Sub(now), func() {
		idx.Lock()
		defer idx.Unlock()
		if idx.timers[id].deadline == next {
			delete(idx.timers, id)
			notify(0, []string{id})
		}
	})
	idx.timers[id] = roleTimer{next, stop}
}

func (idx *threadIndex) close() {
	idx.Lock()
	defer idx.Unlock()
	idx.stopped = true
	for _, timer := range idx.timers {
		timer.stop()
	}
	clear(idx.timers)
}

func nextHoldBoundary(now time.Time, l *lane, designs []*state) int64 {
	var next int64
	consider := func(all []*v1.ShippingInstruction) {
		for _, i := range all {
			if !i.Hold {
				continue
			}
			for _, at := range []int64{i.From, i.Until} {
				if at > now.UnixMilli() && (next == 0 || at < next) {
					next = at
				}
			}
		}
	}
	consider(l.Instructions)
	for _, s := range designs {
		consider(s.Instructions)
	}
	return next
}
