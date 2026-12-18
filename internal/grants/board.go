package grants

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// ErrNotWaiting reports that the request Reorder was asked to move is not waiting for the host, so it has no place in
// that host's queue to move.
var ErrNotWaiting = errors.New("request is not waiting")

// Board returns the board of host at the time of the call: the requests running on the host, the requests waiting for
// it in queue order, and the host's last sample. It reads under the broker's lock and changes nothing. An empty host is
// this broker's own.
func (b *Broker) Board(host string) Board {
	host = b.hostOr(host)
	b.mu.Lock()
	defer b.mu.Unlock()
	return Board{
		Host: host, At: b.now(), Running: b.runningOnLocked(host), Waiting: b.waitingOnLocked(host),
		Sample: hostSampleStatus(host, b.lastSampleLocked(host)),
	}
}

// GrantedRun returns the granted run with grant id as a BoardRun, and whether one is granted: a grant a call holds, or one
// Restore kept. It returns false for a grant that is not granted. Only the run's identity is set (its grant, epic, ref,
// project, task, repository, workspace, kind and command); its measured fields are zero. It reads under the broker's lock
// and changes nothing.
func (b *Broker) GrantedRun(grant string) (BoardRun, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	run := b.holderLocked(grant)
	if run == nil {
		return BoardRun{}, false
	}
	return BoardRun{
		Grant:      grant,
		Epic:       run.req.Epic,
		Ref:        run.req.Ref,
		Project:    run.req.Project,
		Task:       run.req.Task,
		Repository: run.req.Repository,
		Workspace:  run.req.Workspace,
		Kind:       run.req.Kind,
		Command:    slices.Clone(run.req.Command),
	}, true
}

// runningOnLocked returns the granted requests with a member on host, in grant id order. Those are the grants a call
// holds and the grants Restore kept, since each holds its members until its client or holder ends it.
func (b *Broker) runningOnLocked(host string) []BoardRun {
	granted := make(map[string]*waiter, len(b.attached)+len(b.detached))
	maps.Copy(granted, b.detached)
	maps.Copy(granted, b.attached)
	var runs []BoardRun
	for _, id := range slices.Sorted(maps.Keys(granted)) {
		run := granted[id]
		if !slices.ContainsFunc(run.grant.Members, func(m Member) bool { return m.Host == host }) {
			continue
		}
		runs = append(runs, b.boardRunLocked(host, id, run))
	}
	return runs
}

// waitingOnLocked returns the queued requests whose needs name host, in queue order.
func (b *Broker) waitingOnLocked(host string) []BoardWait {
	var waits []BoardWait
	for _, entry := range b.waiting {
		if !entry.needsHost(host) {
			continue
		}
		waits = append(waits, b.boardWaitLocked(entry))
	}
	return waits
}

// needsHost reports whether the request of w needs a member of host.
func (w *waiter) needsHost(host string) bool {
	return slices.ContainsFunc(w.req.Needs, func(n Need) bool { return n.Host == host })
}

// Reorder moves the waiting requests of host named by ids to the front of the queue, in the order ids gives, and keeps
// the rest of the queue in its order. It then settles, so Plan judges the new order. An empty host is this broker's
// own. An id named twice moves once, to its first place. It returns ErrNotWaiting, naming each id that is not a request
// waiting for host, and moves nothing when there is one, and it returns ErrClosed after Close.
func (b *Broker) Reorder(host string, ids []string) error {
	if b.Ruled() {
		return fleet.ErrRulingsUnavailable
	}
	host = b.hostOr(host)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrClosed
	}
	var front []*waiter
	var missing []string
	for _, id := range ids {
		i := slices.IndexFunc(b.waiting, func(entry *waiter) bool { return entry.id == id && entry.needsHost(host) })
		if i < 0 {
			missing = append(missing, id)
			continue
		}
		if !slices.Contains(front, b.waiting[i]) {
			front = append(front, b.waiting[i])
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf(
			"reorder on host %q: %s not waiting for it: %w", host, strings.Join(missing, ", "), ErrNotWaiting,
		)
	}
	queue := front
	for _, entry := range b.waiting {
		if !slices.Contains(front, entry) {
			queue = append(queue, entry)
		}
	}
	b.waiting = queue
	b.settleLocked(context.Background())
	return nil
}

func (b *Broker) boardRunLocked(host, id string, run *waiter) BoardRun {
	current, seen := b.scopeMemoryLocked(host, run.req.Holder)
	watch := run.watch
	return BoardRun{
		Comparison:     run.req.comparisonText(),
		Grant:          id,
		Epic:           run.req.Epic,
		Ref:            run.req.Ref,
		Project:        run.req.Project,
		Task:           run.req.Task,
		Repository:     run.req.Repository,
		RepositoryHost: b.hostOr(run.req.Host),
		Workspace:      run.req.Workspace,
		Kind:           run.req.Kind,
		Command:        slices.Clone(run.req.Command),
		Expected:       run.expected,
		Current:        current,
		CurrentSeen:    seen,
		Since:          run.grantedAt,
		Limit:          run.req.Limit,
		Machine:        watch.machine,
		Normal:         watch.normal,
		NormalRuns:     watch.runs,
		Point:          watch.failure,
		Disaster:       watch.disaster,
		Mark:           watch.mark,
		Stalled:        watch.stalled,
		Stall:          watch.stall,
		Admit:          run.admit,
	}
}
func (b *Broker) boardWaitLocked(entry *waiter) BoardWait {
	return BoardWait{
		MemberRejection: entry.memberRejection(),
		Comparison:      entry.req.comparisonText(),
		Request:         entry.id, Epic: entry.req.Epic, Ref: entry.req.Ref, Project: entry.req.Project,
		Repository: entry.req.Repository, RepositoryHost: b.hostOr(entry.req.Host),
		Kind: entry.req.Kind, Command: slices.Clone(entry.req.Command), Expected: entry.expected, Since: entry.queuedAt,
		Reason: entry.reason, ReasonOn: entry.reasonOn, Admit: entry.admit,
	}
}
