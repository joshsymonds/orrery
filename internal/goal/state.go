// Package goal records an execution's mandate independently of its provider context.
package goal

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	limited       = "limited"
	active        = "active"
	waiting       = "waiting"
	blocked       = "blocked"
	paused        = "paused"
	maxEmptyTurns = 3
)

// Spec describes the objective and optional bounds.
type Spec struct {
	Objective   string `json:"objective,omitempty"`
	Duration    string `json:"duration,omitempty"`
	Deadline    string `json:"deadline,omitempty"`
	TokenBudget int64  `json:"tokenBudget,omitempty"`
	AtLimit     string `json:"atLimit,omitempty"`
}

// Command is a caller operation on one execution.
type Command struct {
	Spec
	Session      string `json:"session,omitempty"`
	Operation    string `json:"operationId,omitempty"`
	Expected     int64  `json:"expectedRevision,omitempty"`
	Instruction  string `json:"ownerInstruction,omitempty"`
	Action       string `json:"action,omitempty"`
	Status       string `json:"status,omitempty"`
	Progress     string `json:"progress,omitempty"`
	Evidence     string `json:"evidence,omitempty"`
	Dependency   string `json:"dependency,omitempty"`
	WakeID       string `json:"wakeId,omitempty"`
	ReconsiderAt string `json:"reconsiderAt,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

// Entry captures the evidence at a transition.
type Entry struct {
	ID        string `json:"id"`
	Objective string `json:"objective,omitempty"`

	At       time.Time `json:"at"`
	Status   string    `json:"status"`
	Reason   string    `json:"reason"`
	Progress string    `json:"progress,omitempty"`
	Evidence string    `json:"evidence,omitempty"`
}

// State is the durable snapshot including receipts and observations.
type State struct {
	Resumed   bool   `json:"-"`
	Parent    string `json:"parent,omitempty"`
	Allocated int64  `json:"allocated,omitempty"`

	Spec
	ID            string            `json:"id"`
	Session       string            `json:"session"`
	Caller        string            `json:"caller"`
	Revision      int64             `json:"revision"`
	Status        string            `json:"status"`
	Reason        string            `json:"reason"`
	Started       time.Time         `json:"started"`
	Until         time.Time         `json:"until"`
	Updated       time.Time         `json:"updated"`
	Working       time.Duration     `json:"workingNs"`
	Waiting       time.Duration     `json:"waitingNs"`
	Billed        *int64            `json:"billedNanoUsd"`
	Incomplete    bool              `json:"usageIncomplete"`
	WorkWrites    []string          `json:"workWrites,omitempty"`
	Received      []string          `json:"received,omitempty"`
	Tokens        int64             `json:"tokens"`
	Requests      int64             `json:"requests"`
	QueuedWrite   string            `json:"queuedWrite,omitempty"`
	Continuations int64             `json:"continuations"`
	Cursor        int64             `json:"cursor"`
	Instruction   int64             `json:"instructionSeq"`
	Progress      string            `json:"progress"`
	Evidence      string            `json:"evidence"`
	Dependency    string            `json:"dependency"`
	WakeID        string            `json:"wakeId,omitempty"`
	ReconsiderAt  time.Time         `json:"reconsiderAt,omitzero"`
	Empty         int               `json:"empty"`
	Reported      bool              `json:"reported"`
	Settling      bool              `json:"settling,omitempty"`
	Ready         bool              `json:"ready"`
	History       []Entry           `json:"history"`
	Receipts      map[string]string `json:"receipts"`
}

// Set establishes the window once.
func (g *State) Set(id, caller string, s Spec, now time.Time) error {
	if strings.TrimSpace(s.Objective) == "" || s.TokenBudget < 0 {
		return errors.New("provide an objective and a nonnegative token budget")
	}
	until, err := bound(s, now)
	if err != nil {
		return err
	}
	if g.ID != "" {
		*g = State{
			Revision:    g.Revision,
			Cursor:      g.Cursor,
			Ready:       g.Ready,
			History:     g.History,
			Receipts:    g.Receipts,
			Instruction: g.Instruction,
			Received:    g.Received,
		}
	}
	g.ID = fmt.Sprintf("%s-%d", id, g.Revision+1)
	g.Session, g.Caller, g.Spec, g.Started, g.Until = id, caller, s, now, until
	g.Incomplete = true
	if g.Receipts == nil {
		g.Receipts = make(map[string]string)
	}
	g.Change(active, "established", now)
	return nil
}

func bound(s Spec, now time.Time) (time.Time, error) {
	var until time.Time
	if s.Duration != "" {
		d, err := time.ParseDuration(s.Duration)
		if err != nil || d <= 0 {
			return until, errors.New("use a positive duration such as 2h")
		}
		until = now.Add(d)
	}
	if s.Deadline != "" {
		end, err := time.Parse(time.RFC3339, s.Deadline)
		if err != nil || !end.After(now) {
			return until, errors.New("use a future RFC3339 deadline")
		}
		if until.IsZero() || end.Before(until) {
			until = end
		}
	}
	return until, nil
}

// Change accounts elapsed time in the preceding state.
func (g *State) Change(status, reason string, now time.Time) {
	elapsed := max(0, now.Sub(g.Updated))
	switch g.Status {
	case active:
		g.Working += elapsed
	case waiting:
		g.Waiting += elapsed
	}
	g.Status, g.Reason, g.Updated = status, reason, now
	if status != active {
		g.Ready = false
	}
	if status == active || !g.Open() {
		g.Dependency, g.WakeID, g.ReconsiderAt = "", "", time.Time{}
	}
	g.Revision++
	g.History = append(
		g.History,
		Entry{
			ID:        g.ID,
			Objective: g.Objective,
			At:        now,
			Status:    status,
			Reason:    reason,
			Progress:  g.Progress,
			Evidence:  g.Evidence,
		},
	)
}

// Charge counts disjoint uncached, cached and output tokens.
func (g *State) Charge(input, cached, output int64, now time.Time) {
	g.Tokens += input + cached + output
	g.Requests++
	if g.TokenBudget > 0 && g.Tokens >= g.TokenBudget {
		g.Change(limited, "token budget exhausted", now)
	}
}

// Open reports whether the mandate can still require work.
func (g *State) Open() bool {
	return g.Status == active || g.Status == waiting || g.Status == blocked || g.Status == paused
}

// Expire closes an elapsed window without extending it.
func (g *State) Expire(now time.Time) bool {
	if g.Open() && !g.Until.IsZero() && !now.Before(g.Until) {
		g.Change(limited, "deadline reached", g.Until)
		return true
	}
	return false
}

// Control applies an authorized caller decision.
func (g *State) Control(c Command, now time.Time) error {
	if !g.Open() && (g.Status != limited || c.Action != "extend") {
		return errors.New("goal is closed")
	}
	switch c.Action {
	case "pause":
		g.Change(paused, "paused by caller", now)
	case "resume":
		return g.resume(now)
	case "cancel":
		g.Change("cancelled", "cancelled by caller", now)
	case "extend":
		return g.extend(c, now)
	default:
		return errors.New("choose pause, resume, cancel or extend")
	}
	return nil
}

func (g *State) extend(c Command, now time.Time) error {
	until := g.Until
	if c.Duration != "" || c.Deadline != "" {
		var err error
		until, err = bound(c.Spec, maxTime(now, g.Until))
		if err != nil {
			return err
		}
	}
	budget := g.TokenBudget
	if c.TokenBudget != 0 {
		budget = c.TokenBudget
	}
	if budget < g.TokenBudget || budget > 0 && budget <= g.Tokens+g.Allocated || !until.IsZero() && !until.After(now) {
		return errors.New("extend all exhausted bounds")
	}
	g.Until, g.TokenBudget = until, budget
	if g.Status == limited {
		g.Status = paused
	}
	g.Change(g.Status, "extended", now)
	return nil
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// Report validates the working model’s explicit report.
func (g *State) Report(c Command, now time.Time) error {
	if g.Status != active {
		return g.late(c, now)
	}
	status, reason := c.Status, c.Reason
	switch status {
	case "complete":
		if strings.TrimSpace(c.Evidence) == "" {
			return errors.New("completion requires evidence")
		}
	case waiting:
		if err := g.wait(c, now); err != nil {
			return err
		}
	case blocked:
		if strings.TrimSpace(reason) == "" {
			return errors.New("describe the blocker")
		}
	case "", active:
		if c.Progress == "" && c.Evidence == "" {
			return errors.New("report progress or evidence")
		}
		status = active
	default:
		return errors.New("unknown report status")
	}
	if c.Progress != "" && c.Progress != g.Progress {
		g.Progress = c.Progress
		g.Reported = true
	}
	if c.Evidence != "" && c.Evidence != g.Evidence {
		g.Evidence = c.Evidence
		g.Reported = true
	}
	g.Change(status, reason, now)
	return nil
}

// End accounts for one Goal turn, including a turn that armed a wait.
func (g *State) End(failed, interrupted bool, now time.Time) {
	if !g.Open() {
		return
	}
	if interrupted {
		g.Change(paused, "owner interrupted", now)
		return
	}
	if g.Status != active && g.Status != waiting {
		return
	}
	if failed {
		g.Change(blocked, "provider error", now)
		return
	}
	if g.Reported {
		g.Empty = 0
	} else {
		g.Empty++
	}
	g.Reported = false
	if g.Empty >= maxEmptyTurns {
		g.Change(blocked, "three turns without progress", now)
		return
	}
	// A result can arrive before the reporting turn ends. Keep the wake
	// reason for dispatch, and leave a pending wait asleep.
	if g.Status == waiting || g.Ready {
		return
	}
	g.Ready = true
	g.Change(active, "turn ended without completion", now)
}

// Prompt summarizes the next action and the remaining authority.
func (g *State) Prompt(now time.Time) string {
	budget := "unbounded"
	if !g.Until.IsZero() {
		budget = g.Until.Sub(now).String() + " left"
	}
	if g.TokenBudget > 0 {
		budget += fmt.Sprintf(", %d tokens left", g.TokenBudget-g.Allocated-g.Tokens)
	}
	return fmt.Sprintf(
		"Goal %s (%s): %s\n%s. Progress: %.400s. Evidence: %.400s. Continue useful work. Report via goal_update with operationId and progress, blocked with reason, or complete with evidence. To wait, choose a future RFC3339 reconsiderAt suited to the work. Use wake_when or report status waiting with that time and optionally a dependency step ID or wakeId. Preserve partial results before limits: %s",
		g.ID,
		budget,
		g.Objective,
		g.Reason,
		g.Progress,
		g.Evidence,
		g.AtLimit,
	)
}

func (g *State) late(c Command, now time.Time) error {
	if c.Evidence != "" && (g.Status == limited || g.Status == "cancelled") {
		g.Evidence = c.Evidence
		g.Change(g.Status, "late evidence", now)
		return nil
	}
	return errors.New("report on an active goal")
}
