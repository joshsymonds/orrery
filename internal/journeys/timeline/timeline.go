// Package timeline summarizes a journey's recorded events into spans and totals. Every Elapsed is read from the
// recorder's clock, so wall durations compare across sources. Logical offsets come from an actor's driven clock and
// compare only within one Source. Payloads never reach a Summary; prompts are measured by size alone.
package timeline

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys"
)

const (
	phaseStart = "start"
	phaseEnd   = "end"
)

// Span is one start event and, when recorded, the end whose Cause names it. A nil Wall marks an interrupted span;
// a nil Logical means no driven clock was read at both ends by the same Source. Durations encode as nanoseconds.
type Span struct {
	ID      string         `json:"id"`
	Source  string         `json:"source"`
	Kind    journeys.Kind  `json:"kind"`
	Name    string         `json:"name"`
	Stage   string         `json:"stage,omitempty"`
	Attempt string         `json:"attempt,omitempty"`
	Role    string         `json:"role,omitempty"`
	Model   string         `json:"model,omitempty"`
	Harness string         `json:"harness,omitempty"`
	Host    string         `json:"host,omitempty"`
	Outcome string         `json:"outcome,omitempty"`
	Start   time.Duration  `json:"start"`
	Wall    *time.Duration `json:"wall,omitempty"`
	Logical *time.Duration `json:"logical,omitempty"`
}

// Summary is the compact timing of one run, with durations encoded as nanoseconds. Wall spans every recorded
// event. Busy is the time covered by at least one completed span and Overlap the time covered by two or more.
// Stages totals completed spans named for a delivery stage. Logical is each Source's driven-clock advance.
// PromptBytes counts input separately from scripted turn text (ReplyBytes). The latter excludes wire framing,
// peer-generated metadata replies and any provider reasoning. Neither includes tool output.
// Attempts counts distinct attempt identities by role. Interrupted counts spans with no end; Unknown lists the IDs
// of ends with no recorded start, in recorded order.
type Summary struct {
	Wall        time.Duration            `json:"wall"`
	Busy        time.Duration            `json:"busy"`
	Overlap     time.Duration            `json:"overlap"`
	Stages      map[string]time.Duration `json:"stages"`
	Logical     map[string]time.Duration `json:"logical"`
	Attempts    map[string]int           `json:"attempts"`
	PromptBytes int                      `json:"promptBytes"`
	ReplyBytes  int                      `json:"replyBytes,omitempty"`
	Interrupted int                      `json:"interrupted"`
	Unknown     []string                 `json:"unknown"`
	Spans       []Span                   `json:"spans"`
}

// Summarize measures a recorded trace. Repeated IDs, a second end for one span and an end earlier than its start
// contradict the trace and fail; an end whose start was never recorded is reported as unknown.
func Summarize(events []journeys.Event) (Summary, error) {
	sum := Summary{
		Stages:   map[string]time.Duration{},
		Logical:  map[string]time.Duration{},
		Attempts: map[string]int{},
	}
	starts, err := tally(&sum, events)
	if err != nil {
		return Summary{}, err
	}
	extents(&sum, events)
	if pairErr := pair(&sum, events, starts); pairErr != nil {
		return Summary{}, pairErr
	}
	measure(&sum)
	return sum, nil
}

// tally rejects repeated IDs, counts attempts and prompt bytes, and returns the start events in recorded order.
func tally(sum *Summary, events []journeys.Event) ([]journeys.Event, error) {
	type attempt struct{ role, id string }
	seen := make(map[string]bool, len(events))
	attempts := map[attempt]bool{}
	var starts []journeys.Event
	for _, e := range events {
		if e.ID != "" {
			if seen[e.ID] {
				return nil, fmt.Errorf("duplicate event id %q", e.ID)
			}
			seen[e.ID] = true
		}
		if key := (attempt{e.Role, e.Attempt}); e.Role != "" && e.Attempt != "" && !attempts[key] {
			attempts[key] = true
			sum.Attempts[e.Role]++
		}
		if e.Kind == journeys.Prompt && e.Phase == phaseEnd {
			sum.ReplyBytes += e.Bytes
		} else if e.Kind == journeys.Prompt {
			sum.PromptBytes += e.Bytes
		}
		if e.Phase == phaseStart {
			starts = append(starts, e)
		}
	}
	return starts, nil
}

// extents measures the recorder's clock across all events and each Source's driven clock across its own events.
func extents(sum *Summary, events []journeys.Event) {
	type bounds struct{ lo, hi time.Duration }
	clocks := map[string]bounds{}
	var recorder bounds
	for i, e := range events {
		if i == 0 {
			recorder = bounds{e.Elapsed, e.Elapsed}
		}
		recorder = bounds{min(recorder.lo, e.Elapsed), max(recorder.hi, e.Elapsed)}
		if e.Logical == nil {
			continue
		}
		b, ok := clocks[e.Source]
		if !ok {
			b = bounds{*e.Logical, *e.Logical}
		}
		clocks[e.Source] = bounds{min(b.lo, *e.Logical), max(b.hi, *e.Logical)}
	}
	sum.Wall = recorder.hi - recorder.lo
	for source, b := range clocks {
		sum.Logical[source] = b.hi - b.lo
	}
}

// pair opens a span per start and closes each with the end whose Cause names it.
func pair(sum *Summary, events, starts []journeys.Event) error {
	opened := openSpans(sum, starts)
	for _, e := range events {
		if e.Phase != phaseEnd && (e.Kind != journeys.Process || e.Phase != "exit") {
			continue
		}
		i, ok := opened[e.Cause]
		if !ok {
			sum.Unknown = append(sum.Unknown, e.ID)
			continue
		}
		span, begin := &sum.Spans[i], starts[i]
		if span.Wall != nil {
			return fmt.Errorf("span %q ended twice", span.ID)
		}
		wall := e.Elapsed - begin.Elapsed
		if wall < 0 {
			return fmt.Errorf("span %q ends %v before it starts", span.ID, -wall)
		}
		span.Wall, span.Outcome = &wall, e.Outcome
		if e.Source != begin.Source || e.Logical == nil || begin.Logical == nil {
			continue
		}
		logical := *e.Logical - *begin.Logical
		if logical < 0 {
			return fmt.Errorf("span %q ends %v before it starts on its logical clock", span.ID, -logical)
		}
		span.Logical = &logical
	}
	return nil
}

// measure counts interrupted spans and totals completed ones by stage, by union and by concurrency.
func measure(sum *Summary) {
	type edge struct {
		at    time.Duration
		delta int
	}
	edges := make([]edge, 0, 2*len(sum.Spans))
	for _, s := range sum.Spans {
		if s.Wall == nil {
			sum.Interrupted++
			continue
		}
		edges = append(edges, edge{s.Start, 1}, edge{s.Start + *s.Wall, -1})
		if s.Stage != "" {
			sum.Stages[s.Stage] += *s.Wall
		}
	}
	slices.SortFunc(edges, func(a, b edge) int { return cmp.Compare(a.at, b.at) })
	active := 0
	for i, e := range edges {
		if i > 0 && active > 0 {
			gap := e.at - edges[i-1].at
			sum.Busy += gap
			if active > 1 {
				sum.Overlap += gap
			}
		}
		active += e.delta
	}
}

// stage names the delivery stage a span measures, or nothing when its name is not one.
func stage(name string) string {
	switch name {
	case "queue", "work", "script", "proof", "recovery", "setup", "teardown":
		return name
	}
	return ""
}

func openSpans(sum *Summary, starts []journeys.Event) map[string]int {
	sum.Spans = make([]Span, 0, len(starts))
	opened := make(map[string]int, len(starts))
	// The executable registers before it receives the model in its first request.
	type identity struct{ model, role string }
	first := map[string]identity{}
	for _, e := range starts {
		if _, known := first[e.Attempt]; e.Kind == journeys.Prompt && e.Source == "peer" && e.Attempt != "" && !known {
			first[e.Attempt] = identity{e.Model, e.Role}
		}
	}
	for i, s := range starts {
		if s.Kind == journeys.Process && s.Source == "peer" {
			if s.Model == "" {
				s.Model = first[s.Attempt].model
			}
			if s.Role == "" {
				s.Role = first[s.Attempt].role
			}
		}
		sum.Spans = append(sum.Spans, Span{
			ID: s.ID, Source: s.Source, Kind: s.Kind, Name: s.Name, Stage: stage(s.Name), Attempt: s.Attempt,
			Role: s.Role, Model: s.Model, Harness: s.Harness, Host: s.Host, Start: s.Elapsed,
		})
		if s.ID != "" {
			opened[s.ID] = i
		}
	}
	return opened
}
