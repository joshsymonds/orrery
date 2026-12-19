package store

import "testing"

// A release upgraded between effects still owns its candidate even
// without a prior shipping decision. It cannot accept a new merge.
func TestShipperDoesNotRegroupPublishedWork(t *testing.T) {
	checkSoloContinuation(t, true)
}

func TestShipperDoesNotRegroupPreparedWork(t *testing.T) {
	checkSoloContinuation(t, false)
}

func checkSoloContinuation(t *testing.T, pushed bool) {
	t.Helper()
	ctx := t.Context()
	s := openEpicStore(t)
	now := epicCreated()
	members := []string{"first", "second"}
	for _, id := range members {
		row := fullEpic(id)
		row.Phase = PhaseReleasing
		createEpic(t, s, row)
		n := NodeRun{Path: "release", ID: "node-" + id, Node: "release", Kind: "release", Attempt: 1}
		if err := s.StartNodes(ctx, id, []NodeRun{n}, nil, now); err != nil {
			t.Fatal(err)
		}
		ready := ReleaseRun{Part: ReleasePartShipping, Attempt: 1, Step: "ready-" + id,
			End: ShippingReady, Evidence: `{"id":"ready-` + id + `","state":"ready"}`, At: now}
		if err := s.RecordRelease(ctx, id, ready); err != nil {
			t.Fatal(err)
		}
	}
	if !pushed {
		if err := s.PrepareNode(ctx, "first", "release", 1, "head", ""); err != nil {
			t.Fatal(err)
		}
	} else if err := s.RecordRelease(
		ctx,
		"first",
		ReleaseRun{Part: ReleasePartStep, Position: 1, Attempt: 1, Start: "head", Head: "head", Passed: true, At: now},
	); err != nil {
		t.Fatal(err)
	}
	queue, err := s.ShippingQueue(ctx, "second", now)
	if err != nil || len(queue) != 2 {
		t.Fatalf("queue: %v %v", queue, err)
	}
	d := Shipping{
		ID:      "merge",
		State:   ShippingSelected,
		Reason:  "bundle",
		Members: members,
		Target:  queue[0].Repository,
		Input:   ShippingInput(queue),
	}
	if err = s.DecideShipping(ctx, "second", queue, d, now); err == nil {
		t.Fatal("new group replaced an in-flight candidate")
	}
	d.ID = "resume"
	d.Members = members[:1]
	if err = s.DecideShipping(ctx, "second", queue, d, now); err != nil {
		t.Fatalf("solo continuation refused: %v", err)
	}
}
