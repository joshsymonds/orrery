package delivery

import (
	"path/filepath"
	"slices"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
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
	roots := c.workspaceRoots(s.Design)
	for _, instruction := range s.Instructions {
		if instruction.Withdraw != "" {
			fields = append(fields, instruction.Withdraw)
		}
	}
	digest := digestID(fields...)
	ids := c.threadIndex.workspaceChanges(s.id, roots)
	if prior, ok := c.threadIndex.changes.Swap(s.id, digest); !ok || prior != digest {
		if repo != "" {
			ids = append(ids, localProject(repo).threadID())
		}
	}
	if len(ids) > 0 {
		slices.Sort(ids)
		c.ThreadChanges(0, slices.Compact(ids))
	}
}

func (c *Controller) workspaceRoots(d *v1.Design) map[projectLocation]string {
	var roots map[projectLocation]string
	if len(d.GetAgreements()) == 0 {
		return nil
	}
	repo := d.Agreements[len(d.Agreements)-1].Repository
	if loc, _, ok := c.checkoutLocation(d); ok {
		roots = map[projectLocation]string{loc: repo}
	}
	for _, inv := range d.Invocations {
		if inv.Workspace != "" && repo != "" {
			if roots == nil {
				roots = make(map[projectLocation]string)
			}
			roots[c.location(inv.Host, inv.Workspace)] = repo
		}
	}
	return roots
}

// Register before reading the source versions so a concurrent commit either
// appears in the projection or wakes the reader. Only remember addresses,
// never use these hints to resolve membership or authorize a turn.
func (idx *threadIndex) remember(c *Controller, rows []store.ConversationProject) {
	idx.Lock()
	defer idx.Unlock()
	for _, row := range rows {
		if row.Dir != "" {
			idx.rememberAddress(row.ID, c.location(row.Host, row.Dir))
		}
	}
}

func (idx *threadIndex) rememberAddress(id string, loc projectLocation) {
	if idx.addresses == nil {
		idx.addresses = make(map[string]projectLocation)
	}
	idx.addresses[id] = loc
}

func (idx *threadIndex) workspaceChanges(id string, roots map[projectLocation]string) []string {
	idx.Lock()
	defer idx.Unlock()
	prev := idx.workspaces[id]
	if len(prev) == 0 && len(roots) == 0 {
		return nil
	}
	if idx.workspaces == nil {
		idx.workspaces = make(map[string]map[projectLocation]string)
	}
	idx.workspaces[id] = roots
	var ids []string
	for at, repo := range roots {
		if prev[at] != repo {
			ids = idx.appendAffected(ids, at, repo)
		}
	}
	for at, repo := range prev {
		if roots[at] != repo {
			ids = idx.appendAffected(ids, at, repo)
		}
	}
	return ids
}

func (idx *threadIndex) appendAffected(ids []string, at projectLocation, repo string) []string {
	ids = append(ids, at.threadID(), localProject(repo).threadID())
	for session, loc := range idx.addresses {
		if loc.host == at.host && withinWorkspace(loc.dir, at.dir) {
			ids = append(ids, session, loc.threadID())
		}
	}
	return ids
}

func withinWorkspace(dir, root string) bool {
	for dir != root {
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
	return true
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
