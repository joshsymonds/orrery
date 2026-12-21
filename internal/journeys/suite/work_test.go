package suite

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/journeys/peer"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// A process reports itself before reading any input. A resumed process and an
// additional turn on the same process therefore have different costs.
func (rt *runtime) instrument(rec journeys.Recorder, play script) script {
	return func(ctx context.Context, t *turn) (string, error) {
		role := "director"
		// The executable starts before the thread declares its model. A world with
		// several native participants can identify the role only at the first prompt.
		if t.Harness == "codex" {
			switch named := rt.nativeByModel[t.Model]; {
			case named != "":
				role = named
			case rt.nativeByModel != nil && t.Model == "":
				role = ""
			case rt.nativeStepRole != "":
				role = rt.nativeStepRole
			}
		}
		if i := slices.Index(t.Args, "--agent"); i >= 0 && i+1 < len(t.Args) {
			role = t.Args[i+1]
		}
		short := peer.ShortRole(t.Args)
		if short != "" {
			role = short
		}
		t.rec = rec
		t.role = role
		e := journeys.Event{
			Source:  "peer",
			Name:    "model",
			Kind:    journeys.Process,
			Phase:   "start",
			Attempt: t.Attempt,
			Role:    role,
			Harness: t.Harness,
			Model:   t.Model,
			Host:    t.Host,
		}
		if t.Start {
			rec.Emit(e)
			return "", nil
		}
		if t.Attempt == "" {
			return "", errors.New("missing peer launch identity")
		}
		e.Name, e.Kind, e.Bytes, e.Data = "turn", journeys.Prompt, len(t.Prompt), []byte(t.Prompt)
		if short != "" {
			e.Name = "metadata"
		}
		start := rec.Emit(e)
		var text string
		var err error
		if short == "" {
			text, err = play(ctx, t)
		}
		e.Cause, e.Phase, e.Outcome, e.Bytes, e.Data = start.ID, "end", "ok", len(text), nil
		if err != nil {
			e.Outcome = "failed"
		}
		rec.Emit(e)
		return text, err
	}
}

func (t *turn) command(argv []string) func(bool, int) {
	if t.rec == nil {
		return func(bool, int) {}
	}
	e := journeys.Event{
		Source:  "peer",
		Kind:    journeys.Command,
		Name:    filepath.Base(argv[0]),
		Attempt: t.Attempt,
		Role:    t.role, Host: t.Host,
		Phase: "start",
	}
	if t.role == "verifier" || t.role == "integrator" || (t.role == "implementer" && t.Harness == "codex") {
		// Private verdict input. Event.Data is excluded from the report.
		e.Data = []byte(strings.Join(argv, "\x00"))
	}
	start := t.rec.Emit(e)
	return func(failed bool, size int) {
		e.Bytes = size
		e.Cause, e.Phase, e.Outcome = start.ID, "end", "ok"
		if failed {
			e.Outcome = "failed"
		}
		t.rec.Emit(e)
	}
}

func runtimeBudget(events []journeys.Event, harness string) bool {
	var attempts, turns int
	starts := map[string]string{}
	prompts := map[string]bool{}
	var identity string
	var commands []string
	for _, e := range events {
		if e.Kind == journeys.Ruling || e.Kind == journeys.Intervention || e.Kind == journeys.Proof ||
			e.Kind == journeys.Recovery {
			return false
		}
		if e.Source != "peer" || e.Phase != "start" {
			continue
		}
		if e.Role == "title" || e.Role == "headline" || e.Role == "closure" {
			if e.Harness != "claude" || e.Attempt == "" {
				return false
			}
			switch e.Kind {
			case journeys.Process:
				if starts[e.Role] != "" {
					return false
				}
				starts[e.Role] = e.Attempt
			case journeys.Prompt:
				if starts[e.Role] != e.Attempt || prompts[e.Role] || e.Bytes == 0 {
					return false
				}
				prompts[e.Role] = true
			default:
				return false
			}
			continue
		}
		switch e.Kind {
		case journeys.Process:
			attempts++
			identity = e.Attempt
			if identity == "" || e.Role != "director" || e.Harness != harness {
				return false
			}
		case journeys.Prompt:
			turns++
			if e.Harness != harness || e.Attempt != identity {
				return false
			}
		case journeys.Command:
			if e.Attempt != identity {
				return false
			}
			commands = append(commands, e.Name)
		case journeys.Tool:
			if e.Name != "step-list" {
				return false
			}
		default:
			return false
		}
	}
	return len(prompts) == 3 && attempts == 1 && turns == 1 &&
		slices.Equal(commands, []string{"orrery", "tee", "git", "git"})
}
