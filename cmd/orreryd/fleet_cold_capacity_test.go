package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The journal below is the real store. Only the provider is synthetic: its
// observations are the ones these commits carry, and its Pin and Origin count
// every remote read so a held slot can be shown to make none.
const (
	coldR9Slot     = fleet.CapacitySlot("cold-r9-slot")
	coldR9Class    = "gates"
	coldR9Launcher = "private-launcher"
	coldR9Name     = "lab-spot"
	coldR9Region   = "us-east-1"
)

func coldR9Epoch() time.Time { return time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC) }

// coldR9Now is after every recorded observation and before its validity ends,
// so a fresh reading is usable at this instant.
func coldR9Now() time.Time { return coldR9Epoch().Add(10 * time.Minute) }

// coldR9Measurable is a launcher and origin that agree with the present guest:
// the pin names its operation, region, instance and name, and origin reports
// the same instance.
func coldR9Measurable() *coldR9Remote {
	return &coldR9Remote{
		pin: fleetinstall.LaunchPin{
			Operation: "op-launch-1", Region: coldR9Region, Instance: "i-0abc", Name: coldR9Name, Key: "pin-key",
		},
		origin: coldOrigin{Machine: "m-0abc", KernelBoot: "boot-1", Incarnation: coldR9Region + "/i-0abc"},
	}
}

// coldR9ResolveEmpty settles a pending launch with affirmative covered absence
// and no provider instance. The store then zeroes the target, as it does for an
// empty launch in production.
func coldR9ResolveEmpty(c *fleet.CapacityCommit) {
	head := &c.Entry.After
	prevTarget := head.Target
	obs := coldR9Facts(*c, prevTarget, fleet.CapacityAbsent)
	head.Pending = nil
	head.Target = fleet.CapacityIdentity{}
	head.Observation = obs
}

// coldR9DeriveHold derives the hold of a single head with one fact changed. The
// history holds only that head, so the derivation sees nothing else.
func coldR9DeriveHold(
	t *testing.T,
	head fleet.CapacitySnapshot,
	occupancy fleet.CapacityOccupancy,
) (coldJournalState, error) {
	t.Helper()
	binding := coldBinding{Slot: coldR9Slot, Class: coldR9Class, Launcher: coldR9Launcher}
	history := fleet.CapacityHistory{
		Slot: coldR9Slot, Entries: []fleet.CapacityEntry{{After: head}}, Occupancy: occupancy,
	}
	return binding.derive(history)
}

type coldR9Remote struct {
	pins, origins int
	pin           fleetinstall.LaunchPin
	origin        coldOrigin
}

func (r *coldR9Remote) remote() coldRemote {
	return coldRemote{
		Pin: func(context.Context, fleetinstall.PremeasureIdentity) (fleetinstall.LaunchPin, error) {
			r.pins++
			return r.pin, nil
		},
		Origin: func(
			_ context.Context,
			_ fleetinstall.PremeasureIdentity,
			_ fleetinstall.LaunchPin,
		) (coldOrigin, error) {
			r.origins++
			return r.origin, nil
		},
	}
}

func (r *coldR9Remote) calls() int { return r.pins + r.origins }

type coldR9Events struct{ stages, settles, notifies int }

func (e *coldR9Events) handoff() coldHandoff {
	return coldHandoff{
		Stage:  func(context.Context, fleetinstall.PremeasureObservation) error { e.stages++; return nil },
		Settle: func(context.Context, fleetinstall.PremeasureObservation) error { e.settles++; return nil },
		Notify: func(context.Context, fleetinstall.PremeasureObservation) error { e.notifies++; return nil },
	}
}

func (e *coldR9Events) total() int { return e.stages + e.settles + e.notifies }

// coldR9Commit appends one real journal revision. It follows the shape the
// store accepts for a launch, a present observation, a drain and a retire.
func coldR9Commit(t *testing.T, st *store.Store, id string, step func(*fleet.CapacityCommit)) {
	t.Helper()
	coldCommitOn(t, st, coldR9Slot, coldR9Class, coldR9Launcher, id, step)
}

// coldCommitOn is coldR9Commit for any slot, class and launcher. The first
// revision takes its identity from the arguments; later revisions from the journal.
func coldCommitOn(t *testing.T, st *store.Store, slot fleet.CapacitySlot, class, launcher, id string,
	step func(*fleet.CapacityCommit),
) {
	t.Helper()
	history, err := st.ReadCapacity(t.Context(), slot)
	if err != nil {
		t.Fatalf("read journal before %s: %v", id, err)
	}
	head := fleet.CapacitySnapshot{Slot: slot, Class: class, Launcher: launcher}
	if n := len(history.Entries); n > 0 {
		head = history.Entries[n-1].After
	}
	barrier := &fleet.CapacityBarrierState{
		Slot: head.Slot, Revision: head.Revision, Target: head.Target, Closed: true,
		Occupancy: fleet.CapacityOccupancy{Complete: true},
	}
	after := head
	after.Revision++
	commit := fleet.CapacityCommit{
		ExpectedRevision: head.Revision,
		Barrier:          barrier,
		Occupancy:        history.Occupancy,
		Entry: fleet.CapacityEntry{
			EntryID:  id,
			Recorded: coldR9Epoch().Add(time.Duration(after.Revision) * time.Minute),
			After:    after,
		},
	}
	step(&commit)
	got, err := st.CommitCapacity(t.Context(), commit)
	if err != nil || !got.Inserted {
		t.Fatalf("commit %s: inserted=%t: %v", id, got.Inserted, err)
	}
}

func coldR9Rule(c *fleet.CapacityCommit, action fleet.CapacityAction) {
	head := &c.Entry.After
	id := c.Entry.EntryID
	head.BoardID = "board-" + id
	head.BoardGeneration++
	head.Action = action
	head.RulingID = "rule-" + id
	head.NextLook = &fleet.CapacityLook{
		LookID: "look-" + id, RulingID: head.RulingID, Due: c.Entry.Recorded.Add(time.Minute), Reason: "check",
	}
	c.Entry.Ruling = &fleet.CapacityRuling{
		Board: fleet.CapacityBoard{
			Slot: head.Slot, BoardID: head.BoardID, Generation: head.BoardGeneration, Revision: c.ExpectedRevision,
		},
		Action: action, Target: c.Barrier.Target, RulingID: head.RulingID, NextLook: head.NextLook, Reason: "cold",
	}
}

// coldR9Facts is the provider observation a commit carries. It is authenticated
// at the commit's own recorded time, so the store's corroboration accepts it.
func coldR9Facts(
	c fleet.CapacityCommit,
	target fleet.CapacityIdentity,
	presence fleet.CapacityPresence,
) *fleet.CapacityObservation {
	head := c.Entry.After
	budget := 5.0
	obs := &fleet.CapacityObservation{
		Slot: head.Slot, Target: target, ThroughRevision: c.ExpectedRevision, Presence: presence,
		Permission: fleet.CapacityAuthorized, SerializedGuard: true,
		AuthorizedActions: []fleet.CapacityAction{fleet.CapacityLaunch, fleet.CapacityRetire},
		Provider: fleet.Provider{
			Class: head.Class, Launcher: head.Launcher, BudgetRemaining: &budget,
			Freshness: fleet.Freshness{
				ObservedAt: c.Entry.Recorded, ValidUntil: c.Entry.Recorded.Add(time.Hour), Authenticated: true,
			},
		},
	}
	if head.Pending != nil {
		obs.CoveredOperation = head.Pending.OperationID
	}
	return obs
}

func coldR9Launch(c *fleet.CapacityCommit) {
	coldR9Rule(c, fleet.CapacityLaunch)
	head := &c.Entry.After
	head.Observation = coldR9Facts(*c, fleet.CapacityIdentity{}, fleet.CapacityAbsent)
	head.Target = fleet.CapacityIdentity{Generation: head.Revision, LaunchID: "op-" + c.Entry.EntryID, Name: coldR9Name}
	head.PlacementOpen = false
	head.Pending = &fleet.CapacityOperation{
		Slot: head.Slot, Class: head.Class, Launcher: head.Launcher, OperationID: "op-" + c.Entry.EntryID,
		RulingID: head.RulingID, HolderID: "holder-op-" + c.Entry.EntryID, SessionID: "session-op-" + c.Entry.EntryID,
		Revision: head.Revision, Action: fleet.CapacityLaunch, Target: head.Target,
	}
	c.Entry.Intent = head.Pending
}

// coldR9Present settles the launch with one verified guest on the provider.
func coldR9Present(c *fleet.CapacityCommit) {
	head := &c.Entry.After
	target := head.Target
	target.Region = coldR9Region
	target.ProviderID = "i-0abc"
	target.Machine = &fleetv1.FleetMachine{MachineId: "m-0abc", Incarnation: "boot-1"}
	obs := coldR9Facts(*c, target, fleet.CapacityPresent)
	obs.OwnershipVerified = true
	obs.CoveredOperation = head.Pending.OperationID
	obs.Provider.Instances = []fleet.Instance{{ID: target.ProviderID, Machine: target.Machine, Spot: true}}
	head.Target, head.Pending, head.Observation = target, nil, obs
}

// coldR9Seen records what the launcher event and provider show before any
// machine is measured: the launch operation's ready token resolves to one
// running spot instance, so the observation names its region and instance. No
// worker inventory names it, so ownership and the journal machine stay empty.
// The store accepts this only on the observation: the journal target and the
// launch stay pending until a verified presence.
func coldR9Seen(c *fleet.CapacityCommit) {
	head := &c.Entry.After
	target := head.Target
	target.Region = coldR9Region
	target.ProviderID = "i-0abc"
	obs := coldR9Facts(*c, target, fleet.CapacityPresent)
	obs.CoveredOperation = head.Pending.OperationID
	obs.Provider.Instances = []fleet.Instance{{ID: target.ProviderID, Spot: true}}
	head.Observation = obs
}

// coldR9WantSeen is the identity of a launcher-verified guest that the journal
// target does not yet name: its region and instance come from the observation.
func coldR9WantSeen(head fleet.CapacitySnapshot) fleetinstall.PremeasureIdentity {
	want := coldR9Want(head)
	want.Region, want.Instance = coldR9Region, "i-0abc"
	return want
}

// coldR9Want is the identity the caller holds for the head. It is computed
// from the snapshot directly, not from the code under test.
func coldR9Want(head fleet.CapacitySnapshot) fleetinstall.PremeasureIdentity {
	return fleetinstall.PremeasureIdentity{
		Slot: string(head.Slot), Class: head.Class, Launcher: head.Launcher, JournalRevision: head.Revision,
		Generation: head.Target.Generation, LaunchOperation: head.Target.LaunchID, Region: head.Target.Region,
		Instance: head.Target.ProviderID, Name: head.Target.Name,
	}
}

func coldR9Head(t *testing.T, st *store.Store) fleet.CapacitySnapshot {
	t.Helper()
	history, err := st.ReadCapacity(t.Context(), coldR9Slot)
	if err != nil || len(history.Entries) == 0 {
		t.Fatalf("read head: %d entries: %v", len(history.Entries), err)
	}
	return history.Entries[len(history.Entries)-1].After
}

func coldR9Ports(t *testing.T, st *store.Store, remote *coldR9Remote, ev *coldR9Events) coldPorts {
	t.Helper()
	binding := coldBinding{Slot: coldR9Slot, Class: coldR9Class, Launcher: coldR9Launcher}
	ports, err := newColdCapacityPorts(st, binding, remote.remote(), coldR9Now, ev.handoff())
	if err != nil {
		t.Fatalf("construct cold ports: %v", err)
	}
	return ports
}

// assertHeld checks the protection that every held state must show: protected,
// no remote read, and no installation handoff.
func assertHeld(
	t *testing.T,
	ports coldPorts,
	want fleetinstall.PremeasureIdentity,
	remote *coldR9Remote,
	ev *coldR9Events,
) {
	t.Helper()
	reading, err := ports.Measure(t.Context(), want)
	if err != nil || reading.Disposition != coldProtected {
		t.Fatalf("held slot not protected: disposition %v err %v", reading.Disposition, err)
	}
	if remote.calls() != 0 {
		t.Fatalf("held slot read remotely: pins %d origins %d", remote.pins, remote.origins)
	}
	if ports.Deliver(t.Context(), reading) == nil || ev.total() != 0 {
		t.Fatal("held slot delivered to installation")
	}
}

func TestFleetR9_ColdCapacity(t *testing.T) {
	t.Parallel()
	open := func(t *testing.T) *store.Store {
		t.Helper()
		st := openPaneStore(t, filepath.Join(t.TempDir(), "fleet.db"))
		t.Cleanup(func() {
			if err := st.Close(); err != nil {
				t.Errorf("close journal: %v", err)
			}
		})
		return st
	}

	t.Run("empty-journal-refused", func(t *testing.T) {
		t.Parallel()
		st := open(t)
		remote := &coldR9Remote{}
		ev := &coldR9Events{}
		ports := coldR9Ports(t, st, remote, ev)
		want := fleetinstall.PremeasureIdentity{Slot: string(coldR9Slot), Class: coldR9Class, Launcher: coldR9Launcher}
		if _, err := ports.Measure(t.Context(), want); !errors.Is(err, errColdIncomplete) {
			t.Fatalf("slot without a journal entry was bound: %v", err)
		}
		if remote.calls() != 0 || ev.total() != 0 {
			t.Fatal("unbound slot reached remote or installation")
		}
	})

	t.Run("pending-launch-without-identity-refused", func(t *testing.T) {
		t.Parallel()
		st := open(t)
		coldR9Commit(t, st, "launch-1", coldR9Launch)
		remote := &coldR9Remote{}
		ev := &coldR9Events{}
		ports := coldR9Ports(t, st, remote, ev)
		want := coldR9Want(coldR9Head(t, st))
		if _, err := ports.Measure(t.Context(), want); !errors.Is(err, errColdIncomplete) {
			t.Fatalf("pending launch without launcher identity was bound: %v", err)
		}
		if remote.calls() != 0 || ev.total() != 0 {
			t.Fatal("pending launch reached remote or installation")
		}
	})

	t.Run("verified-guest-measured", func(t *testing.T) {
		t.Parallel()
		st := open(t)
		coldR9Commit(t, st, "launch-1", coldR9Launch)
		coldR9Commit(t, st, "present-1", coldR9Present)
		head := coldR9Head(t, st)
		if head.Target.Machine == nil || head.Pending != nil {
			t.Fatalf("fixture did not reach a present guest: %+v", head.Target)
		}
		remote := coldR9Measurable()
		ev := &coldR9Events{}
		ports := coldR9Ports(t, st, remote, ev)
		reading, err := ports.Measure(t.Context(), coldR9Want(head))
		if err != nil || reading.Disposition != coldUsable {
			t.Fatalf("verified guest not measured: disposition %v err %v", reading.Disposition, err)
		}
		if remote.pins != 1 || remote.origins != 1 {
			t.Fatalf("measurement read pins %d origins %d, want one each", remote.pins, remote.origins)
		}
		if err := ports.Deliver(t.Context(), reading); err != nil {
			t.Fatalf("deliver usable reading: %v", err)
		}
		if ev.stages != 1 || ev.settles != 1 || ev.notifies != 1 {
			t.Fatalf("handoff stages %d settles %d notifies %d, want one each", ev.stages, ev.settles, ev.notifies)
		}
	})

	t.Run("launcher-verified-pending-launch-measured", func(t *testing.T) {
		t.Parallel()
		// The launch operation's launcher event is the evidence. Its pending
		// occupancy stays on the head: measurement neither clears nor commits it.
		st := open(t)
		coldR9Commit(t, st, "launch-1", coldR9Launch)
		coldR9Commit(t, st, "seen-1", coldR9Seen)
		head := coldR9Head(t, st)
		if head.Pending == nil || head.Target.Machine != nil || head.Target.ProviderID != "" ||
			head.Observation.Target.ProviderID == "" {
			t.Fatalf("fixture is not an unmeasured pending launch: %+v", head)
		}
		remote := coldR9Measurable()
		ev := &coldR9Events{}
		ports := coldR9Ports(t, st, remote, ev)
		reading, err := ports.Measure(t.Context(), coldR9WantSeen(head))
		if err != nil || reading.Disposition != coldUsable {
			t.Fatalf("launcher-verified guest not measured: disposition %v err %v", reading.Disposition, err)
		}
		if remote.pins != 1 || remote.origins != 1 {
			t.Fatalf("measurement read pins %d origins %d, want one each", remote.pins, remote.origins)
		}
		if after := coldR9Head(t, st); after.Revision != head.Revision || after.Pending == nil {
			t.Fatal("measurement changed the pending occupancy before a conditional commit")
		}
		if err := ports.Deliver(t.Context(), reading); err != nil {
			t.Fatalf("deliver usable reading: %v", err)
		}
		if ev.total() != 3 {
			t.Fatalf("handoff ran %d stages, want one each", ev.total())
		}
	})

	t.Run("bound-machine-mismatch-refused", func(t *testing.T) {
		t.Parallel()
		st := open(t)
		coldR9Commit(t, st, "launch-1", coldR9Launch)
		coldR9Commit(t, st, "present-1", coldR9Present)
		head := coldR9Head(t, st)
		remote := coldR9Measurable()
		remote.origin.Machine = "m-other"
		ev := &coldR9Events{}
		reading, err := coldR9Ports(t, st, remote, ev).Measure(t.Context(), coldR9Want(head))
		if err == nil || reading.Disposition == coldUsable {
			t.Fatalf("machine differing from the journal was usable: %v %v", reading.Disposition, err)
		}
	})

	t.Run("reconnect-boot-change-refused", func(t *testing.T) {
		t.Parallel()
		st := open(t)
		coldR9Commit(t, st, "launch-1", coldR9Launch)
		coldR9Commit(t, st, "seen-1", coldR9Seen)
		head := coldR9Head(t, st)
		remote := coldR9Measurable()
		ev := &coldR9Events{}
		ports := coldR9Ports(t, st, remote, ev)
		first, err := ports.Measure(t.Context(), coldR9WantSeen(head))
		if err != nil || first.Disposition != coldUsable {
			t.Fatalf("first reading not usable: %v %v", first.Disposition, err)
		}
		remote.origin.KernelBoot = "boot-2"
		second, err := ports.Measure(t.Context(), coldR9WantSeen(head))
		if err == nil || second.Disposition == coldUsable {
			t.Fatalf("reconnect with a new boot was usable: %v %v", second.Disposition, err)
		}
		if ports.Deliver(t.Context(), first) == nil || ev.total() != 0 {
			t.Fatal("reading from before the boot change reached installation")
		}
	})

	t.Run("settlement-rechecks-journal", func(t *testing.T) {
		t.Parallel()
		st := open(t)
		coldR9Commit(t, st, "launch-1", coldR9Launch)
		coldR9Commit(t, st, "seen-1", coldR9Seen)
		head := coldR9Head(t, st)
		remote := coldR9Measurable()
		ev := &coldR9Events{}
		ports := coldR9Ports(t, st, remote, ev)
		reading, err := ports.Measure(t.Context(), coldR9WantSeen(head))
		if err != nil || reading.Disposition != coldUsable {
			t.Fatalf("reading not usable: %v %v", reading.Disposition, err)
		}
		coldR9Commit(t, st, "resolve-1", coldR9ResolveEmpty)
		if ports.Deliver(t.Context(), reading) == nil || ev.total() != 0 {
			t.Fatal("reading settled after the journal moved past its identity")
		}
	})

	t.Run("guest-doubts-stay-protected", func(t *testing.T) {
		t.Parallel()
		st := open(t)
		coldR9Commit(t, st, "launch-1", coldR9Launch)
		coldR9Commit(t, st, "present-1", coldR9Present)
		base := coldR9Head(t, st)
		if d, err := coldR9DeriveHold(
			t,
			base,
			fleet.CapacityOccupancy{Complete: true},
		); err != nil ||
			d.head.Hold != coldNoHold {
			t.Fatalf("fixture not measurable: hold %v err %v", d.head.Hold, err)
		}
		doubts := map[string]func(*fleet.CapacitySnapshot, *fleet.CapacityOccupancy){
			"draining":         func(h *fleet.CapacitySnapshot, _ *fleet.CapacityOccupancy) { h.Draining = true },
			"placement-open":   func(h *fleet.CapacitySnapshot, _ *fleet.CapacityOccupancy) { h.PlacementOpen = true },
			"uncertain-effect": func(h *fleet.CapacitySnapshot, _ *fleet.CapacityOccupancy) { h.EffectUncertain = true },
			"intervention":     func(h *fleet.CapacitySnapshot, _ *fleet.CapacityOccupancy) { h.Intervention = "claim" },
			"fenced": func(h *fleet.CapacitySnapshot, _ *fleet.CapacityOccupancy) {
				h.Fenced = []fleet.CapacityIdentity{h.Target}
			},
			"pending-operation": func(h *fleet.CapacitySnapshot, _ *fleet.CapacityOccupancy) {
				h.Pending = &fleet.CapacityOperation{OperationID: "op-x"}
			},
			"other-operation": func(h *fleet.CapacitySnapshot, _ *fleet.CapacityOccupancy) {
				h.Observation.CoveredOperation = "op-other"
			},
			"unowned":  func(h *fleet.CapacitySnapshot, _ *fleet.CapacityOccupancy) { h.Observation.OwnershipVerified = false },
			"shutdown": func(h *fleet.CapacitySnapshot, _ *fleet.CapacityOccupancy) { h.Observation.SafetyShutdown = true },
			"unauthenticated": func(h *fleet.CapacitySnapshot, _ *fleet.CapacityOccupancy) {
				h.Observation.Provider.Freshness.Authenticated = false
			},
			"list-failed": func(h *fleet.CapacitySnapshot, _ *fleet.CapacityOccupancy) { h.Observation.Provider.ListFailed = true },
			"second-instance": func(h *fleet.CapacitySnapshot, _ *fleet.CapacityOccupancy) {
				inst := h.Observation.Provider.Instances[0]
				inst.ID = "i-other"
				h.Observation.Provider.Instances = []fleet.Instance{h.Observation.Provider.Instances[0], inst}
			},
			"foreign-occupant": func(h *fleet.CapacitySnapshot, _ *fleet.CapacityOccupancy) {
				h.Observation.Occupants = []string{"i-other"}
			},
			"unresolved-occupancy": func(_ *fleet.CapacitySnapshot, occ *fleet.CapacityOccupancy) {
				occ.Unresolved = []fleet.CapacityReservation{{Class: coldR9Class}}
			},
			"foreign-use": func(_ *fleet.CapacitySnapshot, occ *fleet.CapacityOccupancy) {
				occ.Uses = []fleet.CapacityUse{{Target: fleet.CapacityIdentity{Generation: 9, LaunchID: "op-other"}}}
			},
			"incomplete-inventory": func(_ *fleet.CapacitySnapshot, occ *fleet.CapacityOccupancy) { occ.Complete = false },
		}
		for name, doubt := range doubts {
			h := base
			obs := *base.Observation
			obs.Provider.Instances = append([]fleet.Instance(nil), base.Observation.Provider.Instances...)
			h.Observation = &obs
			occ := fleet.CapacityOccupancy{Complete: true}
			doubt(&h, &occ)
			d, err := coldR9DeriveHold(t, h, occ)
			if err != nil {
				t.Fatalf("%s: derive refused: %v", name, err)
			}
			if d.head.Hold != coldPending {
				t.Fatalf("%s: hold %v, want pending (protected, never measured)", name, d.head.Hold)
			}
		}
	})

	t.Run("resolved-empty-launch-is-vacant", func(t *testing.T) {
		t.Parallel()
		st := open(t)
		coldR9Commit(t, st, "launch-1", coldR9Launch)
		coldR9Commit(t, st, "resolve-1", coldR9ResolveEmpty)
		history, err := st.ReadCapacity(t.Context(), coldR9Slot)
		if err != nil {
			t.Fatal(err)
		}
		binding := coldBinding{Slot: coldR9Slot, Class: coldR9Class, Launcher: coldR9Launcher}
		state, err := binding.derive(history)
		if err != nil {
			t.Fatalf("derive vacant slot without target: %v", err)
		}
		if state.head.Hold != coldVacant {
			t.Fatalf("hold %v, want vacant", state.head.Hold)
		}
		if state.head.Identity.Generation != 0 || state.head.Identity.Instance != "" {
			t.Fatalf("vacant slot carried a guest identity: %+v", state.head.Identity)
		}
		remote := coldR9Measurable()
		ev := &coldR9Events{}
		if reading, err := coldR9Ports(t, st, remote, ev).Measure(t.Context(), state.head.Identity); err == nil ||
			reading.Disposition == coldUsable {
			t.Fatalf("vacant slot measured: %v %v", reading.Disposition, err)
		}
		if remote.calls() != 0 || ev.total() != 0 {
			t.Fatal("vacant slot reached remote or installation")
		}
	})

	t.Run("pending-retire-is-protected", func(t *testing.T) {
		t.Parallel()
		st := open(t)
		coldR9Commit(t, st, "launch-1", coldR9Launch)
		coldR9Commit(t, st, "present-1", coldR9Present)
		coldR9Commit(t, st, "drain-1", func(c *fleet.CapacityCommit) {
			coldR9Rule(c, fleet.CapacityDrain)
			c.Entry.After.Draining = true
		})
		coldR9Commit(t, st, "retire-1", func(c *fleet.CapacityCommit) {
			coldR9Rule(c, fleet.CapacityRetire)
			head := &c.Entry.After
			head.Pending = &fleet.CapacityOperation{
				Slot: head.Slot, Class: head.Class, Launcher: head.Launcher, OperationID: "op-retire-1",
				RulingID: head.RulingID, HolderID: "holder-op-retire-1", SessionID: "session-op-retire-1",
				Revision: head.Revision, Action: fleet.CapacityRetire, Target: head.Target,
			}
			c.Entry.Intent = head.Pending
		})
		head := coldR9Head(t, st)
		if head.Pending == nil {
			t.Fatal("fixture did not reserve a retirement")
		}
		remote := &coldR9Remote{}
		ev := &coldR9Events{}
		assertHeld(t, coldR9Ports(t, st, remote, ev), coldR9Want(head), remote, ev)
	})

	t.Run("exact-ownership", func(t *testing.T) {
		t.Parallel()
		st := open(t)
		coldR9Commit(t, st, "launch-1", coldR9Launch)
		coldR9Commit(t, st, "present-1", coldR9Present)
		head := coldR9Head(t, st)
		remote := &coldR9Remote{}
		ev := &coldR9Events{}
		ports := coldR9Ports(t, st, remote, ev)
		for name, c := range map[string]struct {
			mutate func(*fleetinstall.PremeasureIdentity)
			want   error
		}{
			"other-generation": {func(w *fleetinstall.PremeasureIdentity) { w.Generation++ }, errColdGeneration},
			"other-name":       {func(w *fleetinstall.PremeasureIdentity) { w.Name = "lab-other" }, errColdIdentity},
			"other-instance":   {func(w *fleetinstall.PremeasureIdentity) { w.Instance = "i-other" }, errColdIdentity},
		} {
			want := coldR9Want(head)
			c.mutate(&want)
			if _, err := ports.Measure(t.Context(), want); !errors.Is(err, c.want) {
				t.Fatalf("%s: got %v, want %v", name, err, c.want)
			}
		}
		if remote.calls() != 0 || ev.total() != 0 {
			t.Fatal("mismatched ownership reached remote or installation")
		}
	})

	t.Run("replay-of-stale-revision-refused", func(t *testing.T) {
		t.Parallel()
		st := open(t)
		coldR9Commit(t, st, "launch-1", coldR9Launch)
		coldR9Commit(t, st, "present-1", coldR9Present)
		stale := coldR9Want(coldR9Head(t, st))
		coldR9Commit(t, st, "drain-1", func(c *fleet.CapacityCommit) {
			coldR9Rule(c, fleet.CapacityDrain)
			c.Entry.After.Draining = true
		})
		remote := &coldR9Remote{}
		ev := &coldR9Events{}
		if _, err := coldR9Ports(t, st, remote, ev).Measure(t.Context(), stale); !errors.Is(err, errColdIdentity) {
			t.Fatalf("stale revision replayed: %v", err)
		}
		if remote.calls() != 0 || ev.total() != 0 {
			t.Fatal("stale revision reached remote or installation")
		}
	})

	t.Run("class-binding-refused", func(t *testing.T) {
		t.Parallel()
		st := open(t)
		coldR9Commit(t, st, "launch-1", coldR9Launch)
		coldR9Commit(t, st, "present-1", coldR9Present)
		remote := &coldR9Remote{}
		ev := &coldR9Events{}
		binding := coldBinding{Slot: coldR9Slot, Class: "other-class", Launcher: coldR9Launcher}
		ports, err := newColdCapacityPorts(st, binding, remote.remote(), coldR9Now, ev.handoff())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ports.Measure(t.Context(), coldR9Want(coldR9Head(t, st))); !errors.Is(err, errColdIdentity) {
			t.Fatalf("head bound to another class: %v", err)
		}
		if remote.calls() != 0 {
			t.Fatal("foreign class reached remote")
		}
	})

	t.Run("construction-is-passive", func(t *testing.T) {
		t.Parallel()
		st := open(t)
		coldR9Commit(t, st, "launch-1", coldR9Launch)
		remote := &coldR9Remote{}
		ev := &coldR9Events{}
		_ = coldR9Ports(t, st, remote, ev)
		if remote.calls() != 0 || ev.total() != 0 {
			t.Fatal("construction contacted remote or installation")
		}
	})

	t.Run("absent-seams-refused", func(t *testing.T) {
		t.Parallel()
		st := open(t)
		binding := coldBinding{Slot: coldR9Slot, Class: coldR9Class, Launcher: coldR9Launcher}
		ev := &coldR9Events{}
		remote := &coldR9Remote{}
		if _, err := newColdCapacityPorts(
			nil,
			binding,
			remote.remote(),
			time.Now,
			ev.handoff(),
		); !errors.Is(
			err,
			errColdPort,
		) {
			t.Fatalf("nil journal accepted: %v", err)
		}
		if _, err := newColdCapacityPorts(
			st,
			binding,
			coldRemote{Origin: remote.remote().Origin},
			time.Now,
			ev.handoff(),
		); !errors.Is(
			err,
			errColdPort,
		) {
			t.Fatalf("absent pin accepted: %v", err)
		}
		if _, err := newColdCapacityPorts(
			st,
			coldBinding{Class: coldR9Class},
			remote.remote(),
			time.Now,
			ev.handoff(),
		); !errors.Is(
			err,
			errColdPort,
		) {
			t.Fatalf("unnamed slot accepted: %v", err)
		}
	})

	t.Run("vacancy-needs-proof", func(t *testing.T) {
		t.Parallel()
		// Synthetic head: the store zeroes the target after an affirmatively empty
		// launch, so no real journal state reaches a complete vacant identity yet.
		// This checks the rule itself: each unproven fact keeps the slot occupied.
		st := open(t)
		coldR9Commit(t, st, "launch-1", coldR9Launch)
		coldR9Commit(t, st, "present-1", coldR9Present)
		base := coldR9Head(t, st)
		absent := base
		absent.Target.Machine = nil
		absent.Fenced = nil
		absent.Observation = coldR9Facts(
			fleet.CapacityCommit{
				ExpectedRevision: base.Revision,
				Entry:            fleet.CapacityEntry{Recorded: coldR9Epoch(), After: absent},
			},
			absent.Target,
			fleet.CapacityAbsent,
		)
		history := fleet.CapacityHistory{Slot: coldR9Slot, Occupancy: fleet.CapacityOccupancy{Complete: true}}
		if !coldProvablyVacant(history, absent) {
			t.Fatal("proven empty slot not vacant")
		}
		doubts := map[string]func(*fleet.CapacitySnapshot, *fleet.CapacityHistory){
			"shutdown": func(h *fleet.CapacitySnapshot, _ *fleet.CapacityHistory) { h.Observation.SafetyShutdown = true },
			"occupant": func(h *fleet.CapacitySnapshot, _ *fleet.CapacityHistory) { h.Observation.Occupants = []string{"x"} },
			"unknown-budget": func(h *fleet.CapacitySnapshot, _ *fleet.CapacityHistory) {
				h.Observation.Provider.BudgetRemaining = nil
			},
			"spent-budget": func(h *fleet.CapacitySnapshot, _ *fleet.CapacityHistory) {
				zero := 0.0
				h.Observation.Provider.BudgetRemaining = &zero
			},
			"uncertain-effect": func(h *fleet.CapacitySnapshot, _ *fleet.CapacityHistory) { h.EffectUncertain = true },
			"open-placement":   func(h *fleet.CapacitySnapshot, _ *fleet.CapacityHistory) { h.PlacementOpen = true },
			"unresolved-use": func(_ *fleet.CapacitySnapshot, hist *fleet.CapacityHistory) {
				hist.Occupancy.Unresolved = []fleet.CapacityReservation{{Class: coldR9Class}}
			},
			"incomplete-inventory": func(_ *fleet.CapacitySnapshot, hist *fleet.CapacityHistory) { hist.Occupancy.Complete = false },
		}
		for name, doubt := range doubts {
			h := absent
			obs := *absent.Observation
			h.Observation = &obs
			hist := history
			doubt(&h, &hist)
			if coldProvablyVacant(hist, h) {
				t.Fatalf("%s left the slot vacant", name)
			}
		}
	})
}
