// Package goal records an execution's mandate independently of its provider context.
package goal

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

type Spec struct {
	Objective   string `json:"objective,omitempty"`
	Duration    string `json:"duration,omitempty"`
	Deadline    string `json:"deadline,omitempty"`
	TokenBudget int64  `json:"tokenBudget,omitempty"`
	AtLimit     string `json:"atLimit,omitempty"`
}

type Command struct {
	Spec
	Session     string `json:"session,omitempty"`
	Operation   string `json:"operationId,omitempty"`
	Expected    int64  `json:"expectedRevision,omitempty"`
	Instruction string `json:"ownerInstruction,omitempty"`
	Action      string `json:"action,omitempty"`
	Status      string `json:"status,omitempty"`
	Progress    string `json:"progress,omitempty"`
	Evidence    string `json:"evidence,omitempty"`
	Dependency  string `json:"dependency,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

type Entry struct {
	At       time.Time `json:"at"`
	Status   string    `json:"status"`
	Reason   string    `json:"reason"`
	Progress string    `json:"progress,omitempty"`
	Evidence string    `json:"evidence,omitempty"`
}

type State struct {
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
	Tokens        int64             `json:"tokens"`
	Requests      int64             `json:"requests"`
	Continuations int64             `json:"continuations"`
	Cursor        int64             `json:"cursor"`
	Instruction   int64             `json:"instructionSeq"`
	Progress      string            `json:"progress"`
	Evidence      string            `json:"evidence"`
	Dependency    string            `json:"dependency"`
	Empty         int               `json:"empty"`
	Reported      bool              `json:"reported"`
	Ready         bool              `json:"ready"`
	History       []Entry           `json:"history"`
	Receipts      map[string]string `json:"receipts"`
}

func (g *State) Set(id, caller string, s Spec, now time.Time) error {
	if strings.TrimSpace(s.Objective) == "" || s.TokenBudget < 0 {
		return errors.New("provide an objective and a nonnegative token budget")
	}
	until, err := bound(s, now)
	if err != nil {
		return err
	}
	g.ID = fmt.Sprintf("%s-%d", id, g.Revision+1)
	g.Session, g.Caller, g.Spec, g.Started, g.Until = id, caller, s, now, until
	g.Receipts = make(map[string]string)
	g.Change("active", "established", now)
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

func (g *State) Change(status, reason string, now time.Time) {
	elapsed := max(0, now.Sub(g.Updated))
	switch g.Status {
	case "active":
		g.Working += elapsed
	case "waiting":
		g.Waiting += elapsed
	}
	g.Status, g.Reason, g.Updated = status, reason, now
	g.Revision++
	g.History = append(g.History, Entry{At: now, Status: status, Reason: reason, Progress: g.Progress, Evidence: g.Evidence})
}

func (g *State) Charge(input, cached, output int64, now time.Time) {
	g.Tokens += input + cached + output
	g.Requests++
	if g.TokenBudget > 0 && g.Tokens >= g.TokenBudget {
		g.Change("limited", "token budget exhausted", now)
	}
}

func (g *State) Open() bool {
	return g.Status == "active" || g.Status == "waiting" || g.Status == "blocked" || g.Status == "paused"
}

func (g *State) Expire(now time.Time) bool {
	if g.Open() && !g.Until.IsZero() && !now.Before(g.Until) {
		g.Change("limited", "deadline reached", g.Until)
		return true
	}
	return false
}

func (g *State) Control(c Command, now time.Time) error {
	if !g.Open() && !(g.Status == "limited" && c.Action == "extend") {
		return errors.New("goal is closed")
	}
	switch c.Action {
	case "pause":
		g.Change("paused", "paused by caller", now)
	case "resume":
		if g.Status != "paused" && g.Status != "blocked" {
			return errors.New("resume a paused or blocked goal")
		}
		g.Ready, g.Empty = true, 0
		if g.Dependency != "" {
			g.Change("waiting", g.Dependency, now)
		} else {
			g.Change("active", "explicit resume", now)
		}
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
	if budget < g.TokenBudget || budget > 0 && budget <= g.Tokens || !until.IsZero() && !until.After(now) {
		return errors.New("extend all exhausted bounds")
	}
	g.Until, g.TokenBudget = until, budget
	if g.Status == "limited" {
		g.Status = "paused"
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

func (g *State) Report(c Command, now time.Time) error {
	if g.Status != "active" {
		return errors.New("report on an active goal")
	}
	status, reason := c.Status, c.Reason
	switch status {
	case "complete":
		if strings.TrimSpace(c.Evidence) == "" {
			return errors.New("completion requires evidence")
		}
	case "waiting":
		if c.Dependency == "" {
			return errors.New("name the dependent step")
		}
		g.Dependency = c.Dependency
	case "blocked":
		if strings.TrimSpace(reason) == "" {
			return errors.New("describe the blocker")
		}
	case "", "active":
		if c.Progress == "" && c.Evidence == "" {
			return errors.New("report progress or evidence")
		}
		status = "active"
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

func (g *State) End(failed, interrupted bool, now time.Time) {
	if !g.Open() {
		return
	}
	if interrupted {
		g.Change("paused", "owner interrupted", now)
		return
	}
	if g.Status != "active" {
		return
	}
	if failed {
		g.Change("blocked", "provider error", now)
		return
	}
	if g.Reported {
		g.Empty = 0
	} else {
		g.Empty++
	}
	g.Reported = false
	if g.Empty >= 3 {
		g.Change("blocked", "three turns without progress", now)
		return
	}
	g.Ready = true
	g.Change("active", "turn ended without completion", now)
}

func (g *State) Prompt(now time.Time) string {
	budget := "unbounded"
	if !g.Until.IsZero() {
		budget = g.Until.Sub(now).String() + " left"
	}
	if g.TokenBudget > 0 {
		budget += fmt.Sprintf(", %d tokens left", g.TokenBudget-g.Tokens)
	}
	return fmt.Sprintf("Goal %s (%s): %s\n%s. Progress: %.400s. Evidence: %.400s. Continue useful work. Report via goal_update with operationId and progress, status waiting with dependency step ID, blocked with reason, or complete with evidence. Preserve partial results before limits: %s", g.ID, budget, g.Objective, g.Reason, g.Progress, g.Evidence, g.AtLimit)
}
