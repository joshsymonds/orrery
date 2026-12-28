package main

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// What a recovery decision can ask for.
const (
	actionVerify  = "verify"
	actionResume  = "resume"
	actionRestore = "restore"
	// actionSettle decides an uncertain switch from a reading of the host, and writes nothing.
	actionSettle = "settle"
)

// decision answers a stopped operation. It works without the controller: whoever can run it on the host has decided.
type decision struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	// Deadline is the new end of a verification, a settlement or a resumed switch, in Unix milliseconds.
	Deadline int64 `json:"deadline,omitempty"`
	// Permit authorizes a resumed switch.
	Permit  *permit      `json:"permit,omitempty"`
	Restore *restoration `json:"restore,omitempty"`
}

// recover continues an operation whose supervisor is gone, and applies a decision about a settled one once.
func (h *host) recover(ctx context.Context, id string, d *decision) (any, error) {
	lock, err := h.exclusive(ctx)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	r, err := h.receipt(id)
	if err != nil {
		return nil, err
	}
	if r.Joint != "" {
		return nil, refuse("joint operation requires the coordinator")
	}
	if checkErr := h.noJoint(); checkErr != nil {
		return nil, checkErr
	}
	if d == nil || slices.ContainsFunc(r.Decisions, func(known decision) bool { return known.ID == d.ID }) {
		return h.resume(ctx, r)
	}
	if r.Outcome == outcomeRunning {
		return nil, refuse("operation %s has no outcome yet. Recover it without a decision", id)
	}
	window := r.nextWindow()
	if d.Action == actionSettle {
		var now observation
		if now, err = h.observe(ctx); err != nil {
			return nil, err
		}
		err = r.settle(now, *d)
	} else {
		err = r.decide(*d)
	}
	if err != nil {
		return nil, err
	}
	r.Decisions = append(r.Decisions, *d)
	r.active().Window = window
	err = h.store(r)
	if err != nil {
		return nil, err
	}
	return h.resume(ctx, r)
}

func (r *receipt) decide(d decision) error {
	if !identifier.MatchString(d.ID) {
		return refuse("a decision needs an ID")
	}
	t := r.active()
	before := *t
	if d.Action != actionRestore && d.Deadline <= time.Now().UnixMilli() {
		return refuse("the decision %s needs a deadline in the future", d.ID)
	}
	switch d.Action {
	case actionVerify:
		if !t.Published {
			return refuse("the switch is not confirmed, so there is nothing to verify")
		}
		// The new look replaces the activation's own complaint, which stays in the output.
		t.confirm()
		t.Exit = nil
	case actionResume:
		if err := t.again(d.Permit); err != nil {
			return err
		}
	case actionRestore:
		return r.goBack(d.Restore)
	case actionSettle:
		return refuse("a settlement is decided from a reading of the host, which only the host can give")
	default:
		return refuse("the action %q is not verify, resume, restore or settle", d.Action)
	}
	r.Earlier = append(r.Earlier, &before)
	t.verdict, t.Health, t.Checks, t.Settled, t.Deadline = verdict{}, "", nil, 0, d.Deadline
	return nil
}

// settle decides an uncertain switch from what the host runs now. It writes nothing and needs no permit, because it
// trusts no record: the host must run the new system with its profile, and then the probes decide as after a verify,
// or it must run the previous system with its profile, and then the switch is refused. A healthy replacement settles as superseded.
// An inconsistent profile still needs intervention.
func (r *receipt) settle(now observation, d decision) error {
	if !identifier.MatchString(d.ID) {
		return refuse("a decision needs an ID")
	}
	t := r.active()
	if t.Outcome != outcomeUncertain {
		return refuse("the switch is %s, not uncertain, so there is nothing to settle from the host", t.Outcome)
	}
	if d.Deadline <= time.Now().UnixMilli() {
		return refuse("the decision %s needs a deadline in the future", d.ID)
	}
	before := *t
	switch {
	case now.at(t.To):
		// The new system is in place, so a look at it starts from now, as a verify does.
		t.confirm()
		t.Reconciled = true
		r.Earlier = append(r.Earlier, &before)
		t.verdict, t.Health, t.Checks, t.Settled, t.Deadline = verdict{}, "", nil, 0, d.Deadline
	case now.at(t.From):
		// The profile never changed, so nothing was written and nothing runs that the switch began.
		r.Earlier = append(r.Earlier, &before)
		t.settle(outcomeRefused, fmt.Sprintf(
			"settled from the host: it still has the profile %s and runs %s, so nothing was written",
			now.Profile, now.System))
	case now.System != "" && now.at(now.System) && now.Healthy && now.Package != "":
		// The owner explicitly settled the outstanding operation against a
		// third, coherent system. Neither requested effect is confirmed.
		r.Earlier = append(r.Earlier, &before)
		t.Published = false
		t.settle(outcomeFailed, fmt.Sprintf("superseded by %s running %s", now.System, now.Package))
	default:
		return refuse(
			"the host has the profile %s and runs %s, which is neither system, so only resume or restore can go on",
			now.Profile, now.System)
	}
	return nil
}

// again lets a switch that failed or stopped halfway run once more.
func (t *transition) again(p *permit) error {
	if t.Outcome == outcomeHealthy || t.Outcome == outcomeRefused {
		return refuse("the switch is %s, so there is nothing to finish", t.Outcome)
	}
	if p == nil {
		return refuse("a resumed switch needs a permit")
	}
	if err := p.check(); err != nil {
		return err
	}
	t.Phase, t.Exit, t.Permit, t.Decided, t.Partial, t.Resumed = phaseAccepted, nil, *p, true, true, true
	return nil
}

func (r *receipt) goBack(d *restoration) error {
	if d == nil {
		return refuse("a restoration needs its permit, both systems and the schemas that the earlier one opens")
	}
	if err := d.check(r.Operation); err != nil {
		return err
	}
	if r.active() == r.Restoration || r.Switch.Outcome == outcomeRefused {
		return refuse("the failed system is not in place, so there is nothing to restore")
	}
	r.restore(*d, r.Switch.Outcome == outcomeUncertain)
	return nil
}
