package suite

import (
	"context"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
)

func blueprintEngineer() journeys.Scenario {
	d := newDelivery()
	terminalProject(d, "hello")
	d.propose = func(ctx context.Context, call director.Call, repo, host string, when time.Time) error {
		return director.CommissionTerminal(ctx, call, repo, host, when, *d.initial.Load())
	}
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		if t.role != "implementer" {
			return d.terminalTurn(ctx, t)
		}
		if _, err := d.terminalReference(t); err != nil {
			return "", err
		}
		if _, err := ordinaryWrite(ctx, t, t.call); err != nil {
			return "", err
		}
		t.Structured = []byte(
			`{"status":"done","declared_files":[{"path":"greeting.go","reason":"The greeting function supplies the displayed line."},{"path":"greeting_test.go","reason":"Exercise the CLI in the agreed example."}]}`,
		)
		return string(t.Structured), observeParticipant(t, string(t.Structured))
	}
	sc := assignedProposal(d, blueprintCommands)
	sc.Name, sc.Smoke = "blueprint-engineer", false
	return sc
}
