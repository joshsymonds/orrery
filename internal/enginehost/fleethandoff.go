package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// WatchdogPriorities applies to both process judges, even without a fleet port.
const WatchdogPriorities = `
Owner (2026-12-12): “The work should always go to warden: warden should rule whether something is in or out.”
Owner (2026-12-11): “Keeping prompts and context sizes small, with querying tools if the model wants to dig in further.”
Compare process progress with congestion; rerun and move still require fresh admission.
`

// OfferFleet pins the attempt before the step runs. A due look alone isn't a mark.
// Command and release runs keep their restricted choices.
func (ex *ExceptionalRun) OfferFleet(ctx context.Context, port fleet.Watchdog, at time.Time) {
	ex.Process = nil
	run := ex.Run
	if port == nil || run.Grant == "" || (run.Mark == "" && !run.Stalled) ||
		run.Kind == grants.KindCommand || releaseStepArgv(run.Command) || !slices.Contains(ex.Choices, ExceptionalLetRun) ||
		!slices.ContainsFunc(ex.Woken, func(w grants.WokenRun) bool {
			return w.Grant == run.Grant && (w.For != grants.WakeForStall || run.Stalled)
		}) {
		return
	}
	attempt, err := port.CurrentAttempt(ctx, run.Grant)
	if err != nil || !completeAttempt(attempt, run.Grant) {
		return
	}
	attempt.Machine = proto.CloneOf(attempt.Machine)
	ex.Process = ex.processEvidence(attempt, at)
	choice := ExceptionalRecovery
	if run.Task != "" {
		choice = ExceptionalHandoff
	}
	ex.Choices = append(slices.Clone(ex.Choices), choice)
}

func completeAttempt(attempt fleet.AttemptFence, grant string) bool {
	return attempt.GrantID == grant && attempt.RequestID != "" && attempt.AttemptID != "" && attempt.LeaseID != "" &&
		attempt.HolderID != "" && attempt.Machine.GetMachineId() != "" && attempt.Machine.GetIncarnation() != ""
}

func (ex *ExceptionalRun) processEvidence(attempt fleet.AttemptFence, at time.Time) *fleet.ProcessEvidence {
	run := ex.Run
	evidence := &fleet.ProcessEvidence{
		Attempt:  attempt,
		Observed: at,
		Progress: "pulse unavailable",
		Stall:    fmt.Sprintf("marked=%t last reported=%s", run.Stalled, run.Stall),
	}
	if pulse := ex.Pulse; pulse != nil {
		evidence.Progress = fmt.Sprintf(
			"last minute: CPU %dµs, IO %d bytes; sampled %s",
			pulse.CPUMinuteUsec,
			pulse.IOMinuteBytes,
			pulse.SampledAt.UTC().Format(time.RFC3339),
		)
		evidence.Stall += fmt.Sprintf("; pulse %dµs", pulse.StallUsec)
		if !pulse.SampledAt.IsZero() {
			evidence.LastProgress = pulse.SampledAt.Add(-time.Duration(pulse.StallUsec) * time.Microsecond)
		}
	}
	load := fmt.Sprintf("load %.1f%% memory %.1f%%", ex.Load.LoadPercent, ex.Load.MemoryPercent)
	if ex.LoadErr != "" {
		load = "load unavailable"
	}
	evidence.Progress += fmt.Sprintf("; host %s %s", ex.Host, load)
	return evidence
}

// FleetContext links observations to the query tools without copying inventories.
func (ex *ExceptionalRun) FleetContext() string {
	if ex.Process == nil {
		return ""
	}
	action := "fleet_recovery: name run to raise distress directly, not a new admission or task"
	if ex.Run.Task != "" {
		action = "handoff: ask fleet Warden for relief"
	}
	attempt := ex.Process.Attempt
	return fmt.Sprintf(
		"  %s while continuing; give reason and positive nextCheckSeconds. Attempt %q, command_metrics grant %q, machine_now destination %q (%q).\n",
		action,
		attempt.AttemptID,
		attempt.GrantID,
		attempt.Machine.GetMachineId(),
		attempt.Machine.GetIncarnation(),
	)
}

func sameAttempt(attempt, other fleet.AttemptFence) bool {
	return attempt.GrantID == other.GrantID && attempt.RequestID == other.RequestID &&
		attempt.AttemptID == other.AttemptID &&
		attempt.HolderID == other.HolderID &&
		attempt.LeaseID == other.LeaseID &&
		proto.Equal(attempt.Machine, other.Machine)
}

// DeliverFleet rechecks the snapshot and arms the ordinary process watch before
// notifying fleet. The step ID is stable across delivery retries. Only the fleet
// port can commit against the fence; a stale answer never authorizes a retry.
func (ex *ExceptionalRun) DeliverFleet(
	ctx context.Context,
	port fleet.Watchdog,
	control RunControl,
	step string,
	ruling store.RunRuling,
) (store.RunRuling, error) {
	if ex.Process == nil || port == nil || step == "" || ruling.Grant != ex.Process.Attempt.GrantID {
		return ruling, fleet.ErrRulingsUnavailable
	}
	id := "watchdog:" + step
	ruling.Woke += "; " + id + " attempt " + ex.Process.Attempt.AttemptID
	attempt, err := port.CurrentAttempt(ctx, ruling.Grant)
	if err == nil && !sameAttempt(attempt, ex.Process.Attempt) {
		err = fleet.ErrStaleRuling
	}
	if err == nil {
		err = control.LookAgain(ruling.Grant, ruling.NextLook.Sub(ruling.At))
	}
	if err == nil {
		handoff := fleet.Handoff{RulingID: id, Process: *ex.Process, Reason: ruling.Reason, NextLook: ruling.NextLook}
		if ex.Run.Task != "" {
			err = port.Handoff(ctx, handoff)
		} else {
			err = port.Raise(
				ctx,
				fleet.Reason{
					ID:          id,
					IncidentID:  "watchdog:" + attempt.AttemptID,
					Lane:        fleet.Distress,
					Raised:      ruling.At,
					Due:         ruling.At,
					Cause:       "process watchdog",
					Explanation: ruling.Reason,
					Handoff:     &handoff,
				},
			)
		}
	} else {
		ruling.NextLook = time.Time{}
	}
	if errors.Is(err, grants.ErrNotRunning) || errors.Is(err, fleet.ErrStaleRuling) {
		ruling.NextLook = time.Time{}
		ruling.Reason = "completion race: attempt ended or changed before fleet delivery; " + ruling.Reason
		return ruling, nil
	}
	if err != nil {
		ruling.Reason = "fleet delivery unconfirmed; " + ruling.Reason
		return ruling, fmt.Errorf("deliver %s: %w", id, err)
	}
	return ruling, nil
}

func recoveryOffers(runs []ExceptionalRun) map[string]ExceptionalRun {
	offers := make(map[string]ExceptionalRun)
	for _, ex := range runs {
		if ex.Run.Task == "" && ex.Process != nil {
			offers[ex.Run.Grant] = ex
		}
	}
	return offers
}

func recoverySchema(offers map[string]ExceptionalRun) string {
	if len(offers) == 0 {
		return wardenSchema
	}
	return strings.Replace(wardenSchema, `"let_run"`, `"let_run","fleet_recovery"`, 1)
}

func validRecovery(offers map[string]ExceptionalRun, ret WardenReturn) bool {
	_, ok := offers[ret.Run]
	return ok && strings.TrimSpace(ret.Reason) != "" && ret.NextCheckSeconds > 0 &&
		ret.NextCheckSeconds <= wardenMaxCheckSeconds
}

// takeOffers consumes only the step's own snapshot, never a later board. A
// duplicate or an adopted step without its fence cannot target a replacement.
func (w *Warden) takeOffers(step string) map[string]ExceptionalRun {
	w.mu.Lock()
	defer w.mu.Unlock()
	offers := w.offers[step]
	delete(w.offers, step)
	return offers
}

func (w *Warden) recoverFleet(ctx context.Context, host, step string, ret WardenReturn, ex ExceptionalRun) string {
	at := w.cfg.Now()
	record := wardenRuling(
		ex.Run,
		grants.WardenWake{Runs: ex.Woken},
		ret,
		at,
		at.Add(time.Duration(ret.NextCheckSeconds)*time.Second),
	)
	run, ok := runOnBoard(w.cfg.Broker.Board(host), ret.Run)
	var err error
	if !ok || run.Task != "" || !run.Since.Equal(ex.Run.Since) {
		record.NextLook = time.Time{}
		record.Reason = "completion race: run ended or changed before fleet delivery; " + record.Reason
	} else {
		record, err = ex.DeliverFleet(ctx, w.cfg.Fleet, w.cfg.Broker, step, record)
	}
	w.recordWardenRuling(ctx, host, record)
	if err != nil {
		return "fleet_recovery: " + err.Error()
	}
	return "fleet_recovery: " + ret.Run + ": " + record.Reason
}
