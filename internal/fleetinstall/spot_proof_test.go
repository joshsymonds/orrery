package fleetinstall

import (
	"context"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// proofLink is a synthetic authenticated controller: Peer reports the pinned
// controller while up, and Exchange is never used by the proof intent.
type proofLink struct {
	peer fleet.Authority
	up   bool
}

func (l *proofLink) Peer() (fleet.Authority, bool) { return l.peer, l.up }

func (l *proofLink) Exchange(context.Context) (fleettransport.EvidenceStream, error) {
	return nil, errSpot
}

// proofRig is a synthetic authenticated spot worker. Its evidence source
// returns the exact fence of the binding and the proof currently set on it.
type proofRig struct {
	w     WorkerInstallation
	auth  fleettransport.DestinationAuthority
	link  *proofLink
	host  fleet.Authority
	ctrl  fleet.Authority
	fence *wire.Fence
	proof *fleettransport.ActivityProof
	// onRead runs inside each evidence read, before the read is returned.
	onRead func()
}

func newProofRig() *proofRig {
	r := &proofRig{
		host: fleet.Authority{
			Name: "worker", Mapping: "mapping", BootID: "boot", Worker: true,
			Machine: &fv.FleetMachine{MachineId: "machine", Incarnation: "incarnation"},
		},
		ctrl: fleet.Authority{
			Name: "controller", Mapping: "mapping", BootID: "controller-boot", Controller: true,
			Machine: &fv.FleetMachine{MachineId: "controller-machine", Incarnation: "controller-incarnation"},
		},
		fence: &wire.Fence{RequestId: "request", AttemptId: "attempt"},
		proof: &fleettransport.ActivityProof{ExerciseID: "exercise", OperationID: "operation"},
	}
	r.link = &proofLink{peer: r.ctrl, up: true}
	r.w = WorkerInstallation{
		spot:       &fleettransport.SpotBinding{Fence: r.fence, Worker: r.host},
		Controller: r.link,
		Installed: func(context.Context) (fleet.Authority, fleet.ExecutionPins, error) {
			return r.host, fleet.ExecutionPins{}, nil
		},
	}
	r.auth = fleettransport.DestinationAuthority{
		Site: spotSite{},
		Evidence: func(context.Context, fleettransport.Key) (fleettransport.OwnerEvidence, error) {
			if r.onRead != nil {
				r.onRead()
			}
			return fleettransport.OwnerEvidence{
				Intent: fleettransport.Intent{Plan: fleettransport.Plan{Fence: r.fence}},
				Proof:  r.proof,
			}, nil
		},
	}
	return r
}

// proofKey is the attempt the rig's fence names.
func proofKey() fleettransport.Key {
	return fleettransport.Key{RequestID: "request", AttemptID: "attempt"}
}

// intent is the proof the destination passes to StartOwner for this rig.
func (r *proofRig) intent(ctx context.Context) fleettransport.ProofIntent {
	return r.w.activityProof(ctx, r.ctrl, r.host, r.auth)
}

// A synthetic authenticated spot worker gets an intent that reads the complete
// proof of its own attempt, from the checked evidence, under one controller.
func TestSpotProofPositiveReadsCompleteProof(t *testing.T) {
	r := newProofRig()
	proof := r.intent(t.Context())
	if proof == nil {
		t.Fatal("authenticated spot worker offered no proof intent")
	}
	got, err := proof(t.Context(), proofKey())
	if err != nil {
		t.Fatalf("complete proof refused: %v", err)
	}
	if got != *r.proof {
		t.Fatalf("proof = %+v, want %+v", got, *r.proof)
	}
}

// Fixed workers, ordinary sites, missing authority and a binding for another
// host get no intent at all, so exclusion stays closed for them.
func TestSpotProofClosedForNonSpotAndMissingAuthority(t *testing.T) {
	cases := map[string]func(*proofRig){
		"fixed-worker-no-binding": func(r *proofRig) { r.w.spot = nil },
		"ordinary-site":           func(r *proofRig) { r.auth.Site = Site{} },
		"missing-evidence":        func(r *proofRig) { r.auth.Evidence = nil },
		"binding-for-other-host":  func(r *proofRig) { r.w.spot.Worker.BootID = "other-boot" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r := newProofRig()
			mutate(r)
			if intent := r.intent(t.Context()); intent != nil {
				t.Fatal("closed worker offered a proof intent")
			}
		})
	}
}

func withProof(p *fleettransport.ActivityProof) func(*proofRig) {
	return func(r *proofRig) { r.proof = p }
}

// Every refusal yields ErrActivityRefused, never a proof. Each case changes
// exactly one thing about the otherwise authenticated spot worker.
func TestSpotProofRefusesIncompleteChangedOrUnboundProof(t *testing.T) {
	cases := map[string]struct {
		mutate func(*proofRig)
		key    fleettransport.Key
	}{
		"nil-proof":         {mutate: withProof(nil)},
		"missing-operation": {mutate: withProof(&fleettransport.ActivityProof{ExerciseID: "exercise"})},
		"missing-exercise":  {mutate: withProof(&fleettransport.ActivityProof{OperationID: "operation"})},
		"evidence-error":    {mutate: func(r *proofRig) { r.auth.Evidence = failingEvidence }},
		"fence-changed": {mutate: func(r *proofRig) {
			r.fence = &wire.Fence{RequestId: "request", AttemptId: "other"}
		}},
		"key-other-attempt":   {key: fleettransport.Key{RequestID: "request", AttemptID: "other"}},
		"controller-down":     {mutate: func(r *proofRig) { r.link.up = false }},
		"controller-replaced": {mutate: func(r *proofRig) { r.link.peer.Name = "other-controller" }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := newProofRig()
			if tc.mutate != nil {
				tc.mutate(r)
			}
			intent := r.intent(t.Context())
			if intent == nil {
				t.Fatal("authenticated spot worker offered no intent to refuse through")
			}
			key := proofKey()
			if tc.key != (fleettransport.Key{}) {
				key = tc.key
			}
			got, err := intent(t.Context(), key)
			if !errors.Is(err, fleettransport.ErrActivityRefused) {
				t.Fatalf("refusal = %+v, %v; want ErrActivityRefused", got, err)
			}
		})
	}
}

// A proof that changes between two reads of the same attempt is refused on the
// second read, and the first accepted reading is not replaced.
func TestSpotProofRefusesChangedProofForSameAttempt(t *testing.T) {
	r := newProofRig()
	intent := r.intent(t.Context())
	if _, err := intent(t.Context(), proofKey()); err != nil {
		t.Fatalf("first complete proof refused: %v", err)
	}
	r.proof = &fleettransport.ActivityProof{ExerciseID: "exercise", OperationID: "changed"}
	got, err := intent(t.Context(), proofKey())
	if !errors.Is(err, fleettransport.ErrActivityRefused) {
		t.Fatalf("changed proof = %+v, %v; want ErrActivityRefused", got, err)
	}
	r.proof = &fleettransport.ActivityProof{ExerciseID: "exercise", OperationID: "operation"}
	if got, err = intent(t.Context(), proofKey()); err != nil || got != *r.proof {
		t.Fatalf("original proof after refusal = %+v, %v; want it still accepted", got, err)
	}
}

// Losing the controller during the read, or the host's identity, refuses the
// proof that was just read, because the continuity check follows the read.
func TestSpotProofRefusesChangeDuringRead(t *testing.T) {
	cases := map[string]func(*proofRig){
		"controller-lost-during-read": func(r *proofRig) { r.onRead = func() { r.link.up = false } },
		"identity-changed-during-read": func(r *proofRig) {
			r.onRead = func() { r.host.BootID = "rebooted" }
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r := newProofRig()
			mutate(r)
			intent := r.intent(t.Context())
			if got, err := intent(t.Context(), proofKey()); !errors.Is(err, fleettransport.ErrActivityRefused) {
				t.Fatalf("read across change = %+v, %v; want ErrActivityRefused", got, err)
			}
		})
	}
}

// failingEvidence is a read the controller refuses.
func failingEvidence(context.Context, fleettransport.Key) (fleettransport.OwnerEvidence, error) {
	return fleettransport.OwnerEvidence{}, errSpot
}
