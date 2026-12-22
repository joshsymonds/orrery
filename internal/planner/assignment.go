package planner

import (
	"context"
	"errors"
	"fmt"
	"strings"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// assign consumes only the initial creation trigger. An owner intervention,
// a repair or changed circumstances need a decision with the new inputs.
func (r *Runner) assign(ctx context.Context, turn store.EpicTurn) bool {
	if turn.Seq != 1 {
		return false
	}
	a, err := r.store.Assignment(ctx, turn.Epic)
	if errors.Is(err, store.ErrNoAssignment) {
		return false
	}
	if err == nil {
		var triggers []store.EpicTrigger
		triggers, err = r.store.TurnTriggers(ctx, turn.Epic, turn.Seq)
		if err == nil && (len(triggers) != 1 || triggers[0].ID != "created") {
			return false
		}
	}
	if err == nil {
		err = r.recordAssignment(ctx, turn, a)
	}
	if errors.Is(err, store.ErrChangePaused) {
		r.release(ctx, turn.Epic, turn.Seq, store.TurnFree{Reason: stepStopped})
	} else if err != nil && ctx.Err() == nil {
		r.release(ctx, turn.Epic, turn.Seq, store.TurnFree{Reason: err.Error(), Park: err.Error()})
	}
	return true
}

func (r *Runner) recordAssignment(ctx context.Context, turn store.EpicTurn, a *enginev1.EngineerAssignment) error {
	row, err := r.store.Epic(ctx, turn.Epic)
	if err != nil {
		return fmt.Errorf("read assignment: %w", err)
	}
	stopped, err := r.store.TurnStopped(ctx, turn.Epic, turn.Seq)
	if err != nil {
		return fmt.Errorf("check assignment hold: %w", err)
	}
	if row.Paused || stopped {
		return store.ErrChangePaused
	}
	if len(row.Requirements) == 0 {
		return errors.New("assignment needs a Requirement")
	}
	task := Task{Title: row.Title, Deliverable: row.Intent + "\n" + row.Approach,
		Writer: a.GetWriter(), WriterReason: a.GetWriterReason(), Files: a.GetFiles(), TestChanges: a.GetTestChanges(),
		Gate: a.GetGate(), Evidence: row.Requirements[0].Item}
	if candidate := a.GetCandidate(); candidate != "" {
		task.Deliverable += "\nOffered commit " + candidate + " against " + row.Base +
			". Inspect this work. Fast-forward your private branch to it with git merge --ff-only before any corrections. Return the unchanged commit if sound. Report any blockage. The baseline is a reconstructed comparison."
	}
	for i, req := range row.Requirements {
		task.Requirements = append(task.Requirements, req.ID)
		if i > 0 {
			task.AdditionalEvidence = append(task.AdditionalEvidence, req.Item)
		}
	}
	for _, item := range a.GetAdditionalEvidence() {
		task.AdditionalEvidence = append(task.AdditionalEvidence, store.EvidenceItemOf(item))
	}
	ret := Return{
		Outcome: store.PlanOutcomeAssigned,
		Outline: "Director assigned " + row.Title + " to " + task.Writer,
		Tasks:   []Task{task},
	}
	refusals := Check(ret, task.Requirements, nil,
		func(name string) error { return r.resolve.Gate(ctx, row, name) },
		func(name string) error { return r.resolve.Judge(ctx, row, name) })
	refusals = append(refusals, writerRefusals(ret, r.resolve)...)
	if len(refusals) > 0 {
		return fmt.Errorf("director assignment: %s", strings.Join(refusals, "\n"))
	}
	if err = r.store.CompleteTurn(ctx, turn.Epic, turn.Seq, planOf(ret), r.now()); err != nil {
		return fmt.Errorf("record assignment: %w", err)
	}
	return nil
}
