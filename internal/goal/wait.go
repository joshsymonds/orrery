package goal

import (
	"errors"
	"strings"
	"time"
)

// The runtime checks ownership of steps and wakes before reporting a wait.
func (g *State) wait(c Command, now time.Time) error {
	if c.Dependency != "" && c.WakeID != "" {
		return errors.New("choose either dependency or wakeId")
	}
	if strings.TrimSpace(c.Dependency) != c.Dependency {
		return errors.New("use the exact step ID")
	}
	if c.WakeID != "" && strings.TrimSpace(c.WakeID) == "" {
		return errors.New("wakeId cannot be blank")
	}
	var at time.Time
	if c.Dependency != "" && c.ReconsiderAt == "" {
		at = g.dependencyFallback(now)
	} else {
		var err error
		at, err = time.Parse(time.RFC3339, c.ReconsiderAt)
		if err != nil || !at.After(now) {
			return errors.New("choose a future RFC3339 reconsiderAt for the wait")
		}
	}
	g.Dependency, g.WakeID, g.ReconsiderAt = c.Dependency, c.WakeID, at
	return nil
}

// Older callers name only a step. Leave half the remaining window for work,
// or reconsider once in an hour when there is no bound. Never arm on load.
func (g *State) dependencyFallback(now time.Time) time.Time {
	if g.Until.IsZero() {
		return now.Add(time.Hour)
	}
	const halves = 2
	return now.Add(g.Until.Sub(now) / halves)
}

func (g *State) resume(now time.Time) error {
	undated := g.Dependency != "" && g.ReconsiderAt.IsZero()
	canResume := g.Status == paused || g.Status == blocked || g.Status == waiting && undated
	if !canResume {
		return errors.New("resume a paused or blocked goal or an undated dependency wait")
	}
	g.Empty, g.Reported = 0, false
	if undated {
		g.ReconsiderAt = g.dependencyFallback(now)
	}
	if !g.ReconsiderAt.IsZero() {
		g.Change(waiting, "explicit resume", now)
	} else {
		g.Ready = true
		g.Change(active, "explicit resume", now)
	}
	return nil
}

// Wake consumes the current wait after the runtime observes a matching event
// or the reconsideration time. It reports whether a continuation became ready.
func (g *State) Wake(reason string, now time.Time) bool {
	if g.Status != waiting || g.Expire(now) {
		return false
	}
	g.Ready = true
	g.Change(active, reason, now)
	return true
}
