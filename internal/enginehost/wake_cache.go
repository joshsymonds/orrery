package enginehost

import (
	"context"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/wake"
)

// WakeCommandRead is for pending scheduler evaluation only. Disclosure,
// registration and re-adoption always use Goals.Command directly.
type WakeCommandRead func(context.Context, string, string) (string, time.Time, error)

type wakePass struct {
	*Goals
	command WakeCommandRead
}

// Only the scheduler touches progress, under Goals.mu. It lives exactly as
// long as its schedule version. Keep it separate from the immutable result
// slice returned at registration and from every durable decision.
type wakeProgress struct {
	cursor         uint64
	steps          map[string]wake.Result
	open, blockers int
}

func (c *Goals) rememberProgress(w *wakeSchedule) {
	if w.progress == nil {
		return
	}
	if c.wakeCache == nil {
		c.wakeCache = make(map[string]wakeSchedule)
	}
	c.wakeCache[wakeKey(w.Actor, w.Kind, w.ID)] = *w
}

func (p *wakeProgress) put(r wake.Result) {
	id, ok := strings.CutPrefix(r.Ref, "step:")
	if !ok {
		return
	}
	if prev, found := p.steps[id]; !found {
		p.open++
	} else if prev.Blocked {
		p.blockers--
	}
	if r.Terminal {
		p.open--
	}
	if r.Blocked {
		p.blockers++
	}
	p.steps[id] = r
}

func (p *wakeProgress) dirty(changes []string, refresh bool) []string {
	var ids []string
	if refresh {
		for id, r := range p.steps {
			if !r.Terminal {
				ids = append(ids, id)
			}
		}
		return ids
	}
	seen := make(map[string]bool)
	for _, id := range changes {
		if r, ok := p.steps[id]; ok && !r.Terminal && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

// Read the cursor before fetching rows. A concurrent write is either in
// this snapshot or invalidates it again on the next pass. Don't advance
// past a failed read. Startup and a lost window reload all mutable slots.
func (c *Goals) refreshProgress(ctx context.Context, w *wakeSchedule) error {
	if w.progress == nil {
		w.progress = &wakeProgress{}
	}
	p := w.progress
	if p.steps == nil {
		p.steps = make(map[string]wake.Result, len(w.Steps))
		for _, r := range w.Results {
			p.put(r)
		}
	}
	next, changed, refresh := c.DB.WakeStepChanges(p.cursor)
	if ids := p.dirty(changed, refresh); len(ids) > 0 {
		results, err := c.stepResults(ctx, w, ids)
		if err != nil {
			return err
		}
		for _, r := range results {
			p.put(r)
		}
	}
	p.cursor = next
	return nil
}

// For all/ended an open step proves the aggregate is still pending.
// Leave decisions, including competing triggers, to wake.Evaluate.
func (w *wakeSchedule) waitingOnSteps(now time.Time) bool {
	if w.progress == nil || w.progress.open == 0 || w.Mode != "all" ||
		w.Outcome != "" && w.Outcome != "ended" || w.OrBlocked && w.progress.blockers > 0 ||
		w.Goal != "" || w.DesignID != "" || len(w.Commands) != 0 {
		return false
	}
	due, err := w.deadline()
	return err == nil && (w.At == "" || now.Before(due))
}
