package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"time"
)

const (
	jointCancel   = "joint-cancel"
	jointReturn   = "joint-return"
	jointReserve  = "joint-reserve"
	jointCheck    = "joint-check"
	jointActivate = "joint-activate"
	jointHandback = "joint-handback"
	jointCommit   = "joint-commit"
	jointFinish   = "joint-finish"
	jointStatus   = "joint-status"

	jointCancelled  = "cancelled"
	jointReverted   = "reverted"
	jointAbsent     = "absent"
	jointReserved   = "reserved"
	jointActivating = "activating"
	jointActivated  = "activated"
	jointReturning  = "returning"
	jointReturned   = "returned"
	jointCommitted  = "committed"
	jointFinished   = "finished"
)

type jointAnswer struct {
	verdict
	Operation operation `json:"operation"`
	Phase     string    `json:"phase"`
}

func (h *host) reserveJoint(ctx context.Context, o operation) (any, error) {
	if !identifier.MatchString(o.ID) || o.Host != h.name || o.Restore != nil || o.Supervised != "" ||
		o.Previous == o.Desired {
		return nil, refuse("expected a distinct prepared system for this host without restoration or supervision")
	}
	return h.joint(ctx, jointReserve, o.ID, o)
}

// The commands lock serializes changes to the receipt. The host lock survives
// the caller in both activation children. Between calls the receipt excludes
// ordinary switches, including decisions and directly invoked supervisors.
func (h *host) joint(ctx context.Context, verb, id string, o operation) (any, error) {
	if len(h.JointGuard) == 0 {
		return nil, refuse("no joint site guard installed")
	}
	// Status reads the last atomic receipt even while activation owns the lock.
	if verb == jointStatus {
		r, err := h.jointReceipt(ctx, verb, id, o)
		if err != nil {
			return nil, err
		}
		return jointAnswer{verdict{Outcome: outcomeReady}, r.Operation, r.Joint}, nil
	}
	commands, err := h.exclusive(ctx)
	if err != nil {
		return nil, err
	}
	defer commands.Close()
	// An unrelated activation cannot create this reservation under the commands lock.
	if verb == jointCancel {
		if _, statErr := os.Lstat(h.record(operations, id)); os.IsNotExist(statErr) {
			return jointAnswer{verdict{Outcome: outcomeReady}, operation{ID: id}, jointAbsent}, nil
		}
	}
	lock, err := claim(h.lockPath(systemd, h.name))
	if err != nil {
		return nil, err
	}
	if lock == nil {
		return verdict{outcomeRunning, "host activation in progress"}, nil
	}
	defer lock.Close()
	r, err := h.jointReceipt(ctx, verb, id, o)
	if err != nil {
		return nil, err
	}
	if checkErr := h.advanceJoint(ctx, r, verb, lock); checkErr != nil {
		return nil, checkErr
	}
	return jointAnswer{verdict{Outcome: outcomeReady}, r.Operation, r.Joint}, nil
}

func (h *host) jointReceipt(ctx context.Context, verb, id string, o operation) (*receipt, error) {
	r := new(receipt)
	found, err := load(h.record(operations, id), r)
	if err != nil {
		return nil, err
	}
	if found {
		sum, e := digest(r.Operation)
		if e != nil || sum != r.Digest || r.Operation.ID != id || r.Operation.Host != h.name || r.Joint == "" ||
			r.Switch == nil {
			return nil, refuse("no matching joint operation %s", id)
		}
		if verb == jointReserve {
			want, encodeErr := digest(o)
			if encodeErr != nil || want != sum {
				return nil, refuse("different request for joint operation %s", id)
			}
		}
		return r, nil
	}
	if verb != jointReserve {
		return nil, refuse("no joint operation %s", id)
	}
	p, err := h.checkRequest(ctx, o)
	if err != nil {
		return nil, err
	}
	sum, err := digest(o)
	if err != nil {
		return nil, err
	}
	return &receipt{
		Operation:       o,
		Digest:          sum,
		PreviousPackage: p.PreviousPackage,
		Switch: &transition{
			Phase:    phaseAccepted,
			From:     o.Previous,
			To:       o.Desired,
			Package:  o.Package.Path,
			Deadline: o.Deadline,
			Permit:   o.Permit,
		},
	}, nil
}

func (r *receipt) allowsJoint(verb string) bool {
	switch verb {
	case jointReserve:
		return r.Joint == ""
	case jointCancel:
		return r.Joint == jointReserved
	case jointReturn:
		return r.Joint == jointReverted
	case jointCheck:
		return slices.Contains([]string{jointReserved, jointActivated, jointCommitted, jointReverted}, r.Joint)
	case jointActivate:
		return r.Joint == jointReserved || r.Joint == jointActivated
	case jointHandback:
		return r.Joint == jointReserved || r.Joint == jointActivating || r.Joint == jointActivated ||
			r.Joint == jointReturning
	case jointCommit:
		return r.Joint == jointActivated || r.Joint == jointCommitted
	case jointFinish:
		return r.Joint == jointCommitted
	}
	return false
}

func (h *host) advanceJoint(ctx context.Context, r *receipt, verb string, lock *os.File) error {
	if r.jointReplay(verb) {
		return nil
	}
	if !r.allowsJoint(verb) {
		return refuse("cannot run %s in phase %s", verb, r.Joint)
	}
	if err := h.guardJoint(ctx, r, verb); err != nil {
		return err
	}
	switch verb {
	case jointReserve:
		r.Joint = jointReserved
	case jointCancel:
		r.Switch.settle(outcomeRefused, "reservation cancelled before activation")
		r.Joint = jointCancelled
	case jointReturn:
		if r.Restoration != nil {
			r.Restoration.settle(outcomeHealthy, "previous services running")
		} else {
			r.Switch.settle(outcomeRestored, "previous services running without activation")
		}
		r.Joint = jointReturned
	case jointActivate:
		if r.Joint == jointReserved {
			return h.writeJoint(ctx, r, lock, false)
		}
	case jointHandback:
		if r.Joint != jointReserved {
			return h.writeJoint(ctx, r, lock, true)
		}
		r.Joint = jointReverted
	case jointCommit:
		// The independent coordinator has verified the endpoint. It must
		// commit every host before enabling any writer, even on recovery.
		r.Joint = jointCommitted
	case jointFinish:
		r.Switch.settle(outcomeHealthy, "joint verification passed")
		r.Joint = jointFinished
	}
	return h.store(r)
}

// The installed guard reads the exact operation on stdin. Exit zero attests
// the approved plan and live independent recovery, including the start fence
// for activation, uninterrupted exclusion of writes and safe database for
// handback, verified endpoint for commit and coordinated health for finish.
func (h *host) guardJoint(ctx context.Context, r *receipt, verb string) error {
	o := r.Operation
	// Canceling writes no system state. The site must still prove the
	// exact reservation is unfenced, even after expiry or a hold.
	if verb == jointCancel {
		return h.siteGuard(ctx, o, verb)
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(o.Deadline))
	defer cancel()
	if err := h.startable(r.Switch); err != nil {
		return err
	}
	if err := h.checkOthers(o.ID, true); err != nil {
		return err
	}
	if err := h.permitted(ctx, r); err != nil {
		return err
	}
	if err := h.jointPeers(ctx, r, verb); err != nil {
		return err
	}
	if err := h.watched(ctx, o); err != nil {
		return err
	}
	now, err := h.observe(ctx)
	if err != nil {
		return err
	}
	if checkErr := r.jointSystem(now, verb); checkErr != nil {
		return checkErr
	}
	if guardErr := h.siteGuard(ctx, o, verb); guardErr != nil {
		return guardErr
	}
	return h.startable(r.Switch)
}

func (h *host) siteGuard(ctx context.Context, o operation, verb string) error {
	data, err := json.Marshal(o)
	if err != nil {
		return fmt.Errorf("encode guard operation: %w", err)
	}
	proof := do(ctx, call{argv: join(h.JointGuard, verb), stdin: data})
	if proof.code != 0 {
		return refuse("joint site guard refused %s: %s", verb, brief(proof.both()))
	}
	return nil
}

func (h *host) writeJoint(ctx context.Context, r *receipt, lock *os.File, back bool) error {
	o := r.Operation
	t := r.Switch
	verb := jointActivate
	if back {
		verb = jointHandback
		if r.Restoration == nil {
			t.settle(outcomeFailed, "coordinator requested fenced handback")
			r.Restoration = &transition{
				From:     o.Desired,
				To:       o.Previous,
				Package:  r.PreviousPackage,
				Permit:   o.Permit,
				Deadline: o.Deadline,
			}
		}
		t = r.Restoration
		r.Joint = jointReturning
	} else {
		r.Joint = jointActivating
	}
	if _, err := os.Stat(activation(t.To)); err != nil {
		return refuse("activation unavailable: %s", err)
	}
	t.Phase = phaseIntent
	if checkErr := h.store(r); checkErr != nil {
		return checkErr
	}
	// A lost activation result never establishes success. Only an explicitly
	// guarded return to the pinned previous system remains available.
	if err := h.guardJoint(ctx, r, verb); err != nil {
		return err
	}
	t.Activations++
	h.switchSystem(ctx, t, lock)
	now, err := h.observe(ctx)
	if err != nil {
		return err
	}
	if *t.Exit != 0 || !now.at(t.To) {
		if checkErr := h.store(r); checkErr != nil {
			return checkErr
		}
		return refuse("activation of %s unconfirmed", t.To)
	}
	t.confirm()
	r.Joint = jointActivated
	if back {
		r.Joint = jointReverted
	}
	return h.store(r)
}

// Fenced peers cannot pass ordinary promotion. Read their actual profile,
// system and matching joint receipt without claiming service health.
func (h *host) jointPeers(ctx context.Context, r *receipt, verb string) error {
	o := r.Operation
	if h.Controller && r.Joint == jointReverted && len(o.After) == 0 {
		return refuse("controller handback requires a joint predecessor")
	}
	r.Switch.After = nil
	for _, ref := range o.After {
		var peer receipt
		if ref.Host == h.name || !identifier.MatchString(ref.Operation) {
			return refuse("invalid joint predecessor")
		}
		if err := h.ask(ctx, ref.Host, &peer, "status", ref.Operation); err != nil {
			return refuse("joint predecessor: %s", err)
		}
		p := peer.Operation
		if p.ID != ref.Operation || p.Host != ref.Host || p.Rollout != o.Rollout || p.Package != o.Package ||
			peer.Now == nil ||
			peer.Switch == nil {
			return refuse("wrong joint predecessor on %s", ref.Host)
		}
		if !jointPrecedes(&peer, verb, r.Joint) {
			return refuse("predecessor %s is %s", ref.Host, peer.Joint)
		}
		r.Switch.After = append(r.Switch.After, evidence{ref, peer.Joint, peer.Switch.Settled, time.Now().UnixMilli()})
	}
	return nil
}

func jointPrecedes(peer *receipt, verb, phase string) bool {
	if verb == jointFinish {
		return peer.jointHealthy()
	}
	if verb == jointReturn {
		return peer.Joint == jointReturned && peer.Outcome == outcomeRestored && peer.Now.Healthy &&
			peer.Now.at(peer.Operation.Previous) && peer.Now.runs(peer.PreviousPackage)
	}
	if peer.Outcome != outcomeRunning {
		return false
	}
	if phase == jointReverted {
		return peer.Joint == jointReverted && peer.Now.at(peer.Operation.Previous)
	}
	return fencedPrecedes(peer, verb, phase)
}

func fencedPrecedes(peer *receipt, verb, phase string) bool {
	if verb == jointHandback && phase == jointReserved && peer.Joint == jointActivating {
		// A predecessor can have stopped halfway before this host even began.
		return peer.jointSystem(*peer.Now, verb) == nil
	}
	if peer.Joint == jointReserved {
		return (verb == jointReserve || verb == jointHandback || verb == jointCheck && phase == jointReserved) &&
			peer.Now.at(peer.Operation.Previous)
	}
	if verb == jointReserve || !peer.Now.at(peer.Operation.Desired) {
		return false
	}
	return committedPrecedes(peer, verb, phase)
}

func committedPrecedes(peer *receipt, verb, phase string) bool {
	if verb == jointCommit || phase == jointCommitted {
		return peer.Joint == jointCommitted
	}
	// A replacement coordinator checks both fenced hosts before replaying
	// commit. It may have lost the node's reply before committing the controller.
	if verb == jointCheck && phase == jointActivated && peer.Joint == jointCommitted {
		return true
	}
	return peer.Joint == jointActivated
}

func (r *receipt) jointSystem(now observation, verb string) error {
	o := r.Operation
	switch r.Joint {
	case "", jointReserved, jointReverted:
		if !now.at(o.Previous) ||
			slices.Contains([]string{jointReserve, jointReturn}, verb) && !now.runs(r.PreviousPackage) {
			return refuse("previous system changed")
		}
	case jointActivating, jointReturning:
		known := func(s string) bool { return s == o.Previous || s == o.Desired }
		if verb == jointActivate && !now.at(o.Previous) {
			return refuse("previous system changed before activation")
		}
		if !known(now.System) || !known(now.Profile) {
			return refuse("unexpected system during interrupted activation")
		}
	default:
		if !now.at(o.Desired) ||
			verb == jointFinish && (!now.runs(o.Package.Path) || now.Revision != o.Package.Revision) {
			return refuse("desired system or package not observed")
		}
	}
	return nil
}

func (r *receipt) jointReplay(verb string) bool {
	return verb == jointReserve && r.Joint != "" || verb == jointCancel && r.Joint == jointCancelled ||
		verb == jointHandback && (r.Joint == jointReverted || r.Joint == jointReturned) ||
		verb == jointReturn && r.Joint == jointReturned ||
		verb == jointFinish && r.Joint == jointFinished
}

func (r *receipt) jointHealthy() bool {
	return r.Joint == jointFinished && r.Outcome == outcomeHealthy && r.Now.Healthy &&
		r.jointSystem(*r.Now, jointFinish) == nil
}
