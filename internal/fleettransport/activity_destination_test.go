package fleettransport

import (
	"errors"
	"io"
	"os"
	"testing"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// reachReceipt drives the real destination rig through launch and the child's
// exit until the sealed receipt is awaiting collection. Nothing is collected.
func reachReceipt(t *testing.T, r *supervisionRig) *wire.Receipt {
	t.Helper()
	r.stage(t)
	if r.send(t, supervisionLaunch())[0].GetStatus().GetPhase() != wire.Phase_PHASE_PROVISIONING {
		t.Fatal("launch did not start")
	}
	r.watch(t)
	r.await(t, wire.Phase_PHASE_RUNNING)
	r.await(t, "waiting for child")
	if _, err := io.WriteString(r.input, "done\n"); err != nil {
		t.Fatal(err)
	}
	r.await(t, wire.Phase_PHASE_AWAITING_ACK)
	replies := r.send(t, supervisionInspect())
	if replies[1].GetReceipt() == nil {
		t.Fatal("no sealed receipt awaiting collection")
	}
	return replies[1].GetReceipt()
}

func collectFrame(t *testing.T, r *supervisionRig, receipt *wire.Receipt) *wire.Frame {
	t.Helper()
	digest, err := ReceiptSHA256(r.fence, receipt)
	if err != nil {
		t.Fatal(err)
	}
	return &wire.Frame{
		Version: ProtocolVersion, Fence: r.fence,
		Operation: &wire.Frame_Collect{
			Collect: &wire.Collect{ReceiptSha256: digest, Sha256: receipt.Stdout.Sha256, Offset: 0},
		},
	}
}

func ackFrame(t *testing.T, r *supervisionRig, receipt *wire.Receipt) *wire.Frame {
	t.Helper()
	digest, err := ReceiptSHA256(r.fence, receipt)
	if err != nil {
		t.Fatal(err)
	}
	return &wire.Frame{
		Version: ProtocolVersion, Fence: r.fence,
		Operation: &wire.Frame_Acknowledge{Acknowledge: &wire.CollectionAck{
			ReceiptSha256: digest,
			Disposition:   &wire.CollectionAck_CommittedResultId{CommittedResultId: "example-result"},
		}},
	}
}

// refusedUnresolved reports whether replies are exactly one refusal for an unresolved target.
func refusedUnresolved(replies []*wire.Frame) bool {
	return len(replies) == 1 && replies[0].GetRefused().GetReason() == wire.Reason_REASON_UNRESOLVED
}

// An exclusion held in the destination's own root refuses every custody request
// that admits, collects, acknowledges or cleans an attempt. Inspect still answers,
// so an interrupt and its observation are never gated.
func TestFleetR12_DestinationRefusesCustodyUnderExclusion(t *testing.T) {
	r := newSupervision(t)
	receipt := reachReceipt(t, r)
	owner := newActivityOwner(t, r.cfg.PrivateRoot, "boot", 7, &fixedInventory{view: soleView(activityWant())})
	lease, err := owner.Acquire(t.Context(), activityWant())
	checkReturn(t, err)

	gated := map[string]*wire.Frame{
		"collect":     collectFrame(t, r, receipt),
		"acknowledge": ackFrame(t, r, receipt),
		"cleanup":     supervisionCleanup(),
		"launch":      supervisionLaunch(),
	}
	for name, frame := range gated {
		frame.Version, frame.Fence = ProtocolVersion, r.fence
		if !refusedUnresolved(r.send(t, frame)) {
			t.Fatalf("%s admitted under a held exclusion", name)
		}
	}
	if r.load(t).Collection != nil || r.load(t).Cleanup != nil {
		t.Fatal("refused custody changed the attempt")
	}
	inspect := r.send(t, supervisionInspect())
	if inspect[0].GetStatus().GetPhase() != wire.Phase_PHASE_AWAITING_ACK {
		t.Fatal("inspect was gated under an exclusion")
	}
	checkReturn(t, owner.Release(t.Context(), lease))
	if r.send(t, collectFrame(t, r, receipt))[0].GetDownload() == nil {
		t.Fatal("collection refused after the exact release")
	}
}

// The collection race regression, moved from the controller's import to the
// destination: a collection asked while an exclusion is being decided is refused
// and streams nothing, and the same collection succeeds afterwards.
func TestFleetR12_DestinationCollectionCannotStartWhileExclusionIsDecided(t *testing.T) {
	r := newSupervision(t)
	receipt := reachReceipt(t, r)
	var replies []*wire.Frame
	inv := &hookInventory{view: soleView(activityWant())}
	inv.hook = func() {
		checkReturn(t, r.supervisor.Handle(t.Context(), collectFrame(t, r, receipt),
			func(f *wire.Frame) error { replies = append(replies, f); return nil }))
	}
	owner := newActivityOwner(t, r.cfg.PrivateRoot, "boot", 7, inv)
	lease, err := owner.Acquire(t.Context(), activityWant())
	checkReturn(t, err)
	if !refusedUnresolved(replies) {
		t.Fatalf("collection began while an exclusion was being decided: %v", replies)
	}
	checkReturn(t, owner.Release(t.Context(), lease))
}

// Competing admission during the decision is refused: no attempt is created
// while the exclusion is being published, and the same admission is admitted after.
func TestFleetR12_DestinationAdmissionCannotStartWhileExclusionIsDecided(t *testing.T) {
	r := newSupervision(t)
	var replies []*wire.Frame
	inv := &hookInventory{view: soleView(activityWant())}
	inv.hook = func() {
		checkReturn(t, r.supervisor.Handle(t.Context(), r.prepare(),
			func(f *wire.Frame) error { replies = append(replies, f); return nil }))
	}
	owner := newActivityOwner(t, r.cfg.PrivateRoot, "boot", 7, inv)
	lease, err := owner.Acquire(t.Context(), activityWant())
	checkReturn(t, err)
	if !refusedUnresolved(replies) {
		t.Fatalf("admission began while an exclusion was being decided: %v", replies)
	}
	if _, _, err := r.Load(t.Context(), ownerKey(r.fence)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused admission left an attempt: %v", err)
	}
	checkReturn(t, owner.Release(t.Context(), lease))
	if r.send(t, r.prepare())[0].GetStatus().GetPhase() != wire.Phase_PHASE_STAGING {
		t.Fatal("admission refused after the exact release")
	}
}

// Terminal delivery is part of the custody: a competing exclusion asked while the
// acknowledgement's collected reply is being delivered is refused, and it is
// admitted once that delivery has returned.
func TestFleetR12_TerminalDeliveryStaysInsideCustody(t *testing.T) {
	r := newSupervision(t)
	receipt := reachReceipt(t, r)
	inv := &fixedInventory{view: soleView(activityWant())}
	owner := newActivityOwner(t, r.cfg.PrivateRoot, "boot", 7, inv)
	var competing error
	var delivered bool
	err := r.supervisor.Handle(t.Context(), ackFrame(t, r, receipt), func(f *wire.Frame) error {
		if f.GetCollected() == nil {
			return nil
		}
		delivered = true
		_, competing = owner.Acquire(t.Context(), activityWant())
		return nil
	})
	checkReturn(t, err)
	if !delivered {
		t.Fatal("collected reply was not delivered")
	}
	if !errors.Is(competing, ErrActivityRefused) {
		t.Fatalf("exclusion admitted during terminal delivery: %v", competing)
	}
	lease, err := owner.Acquire(t.Context(), activityWant())
	checkReturn(t, err)
	checkReturn(t, owner.Release(t.Context(), lease))
}

// The subscription path shares the destination's gate: a replay of the output
// is refused under an exclusion, and it is not a reason to gate the live follow.
func TestFleetR12_SubscriptionReplayRefusedUnderExclusion(t *testing.T) {
	r := newSupervision(t)
	reachReceipt(t, r)
	owner := newActivityOwner(t, r.cfg.PrivateRoot, "boot", 7, &fixedInventory{view: soleView(activityWant())})
	lease, err := owner.Acquire(t.Context(), activityWant())
	checkReturn(t, err)
	sub := &subscription{Destination: r.supervisor}
	resume := &wire.Frame{Version: ProtocolVersion, Fence: r.fence,
		Operation: &wire.Frame_Resume{Resume: &wire.Cursor{}}}
	var replies []*wire.Frame
	checkReturn(t, sub.Handle(t.Context(), resume, func(f *wire.Frame) error {
		replies = append(replies, f)
		return nil
	}))
	if !refusedUnresolved(replies) {
		t.Fatalf("replay admitted under an exclusion: %v", replies)
	}
	checkReturn(t, owner.Release(t.Context(), lease))
}
