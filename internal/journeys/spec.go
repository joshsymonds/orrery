// Package journeys defines the boundary between an isolated test, its actors and
// the verdict. Only the fixture can start processes. Verdicts consume observations
// and never receive a handle to the running system.
package journeys

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Kind distinguishes requests from effects. One model launch may see multiple prompts.
type Kind string

// Event kinds emitted at the process, model and public API boundaries.
const (
	Process      Kind = "process"
	Prompt       Kind = "prompt"
	Tool         Kind = "tool"
	Protocol     Kind = "protocol"
	Command      Kind = "command"
	Proof        Kind = "proof"
	Ruling       Kind = "ruling"
	Intervention Kind = "intervention"
	Recovery     Kind = "recovery"
	Barrier      Kind = "barrier"
	Cleanup      Kind = "cleanup"
)

// Event describes one observed edge. Record starts immediately so a failed or
// interrupted attempt cannot disappear. Sequence numbers are local to Source.
// ID and Cause connect different sources without comparing their clocks.
// Labels are synthetic identifiers, never free-form text. Data is private to
// the isolated process, for example a captured output for an exact assertion.
type Event struct {
	ID, Cause, Attempt         string
	Source                     string
	Seq                        uint64
	Kind                       Kind
	Name, Phase, Outcome       string
	Role, Model, Harness, Host string
	Elapsed                    time.Duration
	Logical                    *time.Duration
	Bytes                      int
	Data                       []byte `json:"-"`
}

// Recorder owns a run's clock and ordered event stream. Emit and Snapshot
// must copy mutable fields. Await also considers previously recorded events.
type Recorder interface {
	Emit(Event) Event
	Snapshot() []Event
	Await(context.Context, func(Event) bool) (Event, error)
}

// Check names the independently observed result of one mandatory assertion.
type Check struct {
	Name string
	Pass bool
}

// Verify rejects missing, duplicated, unexpected and failed assertions. A case
// with no required assertions cannot establish anything.
func Verify(required []string, observed []Check) error {
	if len(required) == 0 {
		return errors.New("journey declares no checks")
	}
	pending := make(map[string]bool, len(required))
	for _, name := range required {
		if name == "" || pending[name] {
			return fmt.Errorf("invalid or repeated check %q", name)
		}
		pending[name] = true
	}
	for _, c := range observed {
		if !pending[c.Name] {
			return fmt.Errorf("unexpected or repeated check %q", c.Name)
		}
		if !c.Pass {
			return fmt.Errorf("failed check %q", c.Name)
		}
		delete(pending, c.Name)
	}
	for _, name := range required {
		if pending[name] {
			return fmt.Errorf("missing check %q", name)
		}
	}
	return nil
}

// Scenario runs inside a private world. Each case binds its own setup and actor
// to the concrete fixture. Setup does not create delivery progress.
type Scenario struct {
	Name     string
	Smoke    bool
	Sad      bool
	Groups   []string
	Inputs   []string
	Required []string
	Setup    func(context.Context, Recorder) error
	Actor    func(context.Context, Recorder) error
	Verdict  func([]Event) []Check
	Cleanup  func(context.Context) error
}

// Result is the report boundary. Never include raw transcripts or error text.
// Failure identifies the stage and last safe observation on incomplete runs.
type Result struct {
	Version                 int
	Name, Revision, Failure string
	Passed                  bool
	Events                  []Event
	Checks                  []Check
}
