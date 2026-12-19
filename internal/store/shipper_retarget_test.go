package store

import "testing"

// A release upgraded between effects still owns its candidate even
// without a prior shipping decision. It cannot accept a new merge.
func TestShipperDoesNotRegroupPublishedWork(t *testing.T) {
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
	}
	if err := s.RecordRelease(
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
		t.Fatal("new group replaced a partially published candidate")
	}
	d.ID = "resume"
	d.Members = members[:1]
	if err = s.DecideShipping(ctx, "second", queue, d, now); err != nil {
		t.Fatalf("solo continuation refused: %v", err)
	}
}
