package store

import (
	"context"
	"testing"
	"time"
)

// The integrate run a question park parks in the tests of this file, and the reason it parks with.
const (
	parkRetryRunPath = "plan/S1/integrate"
	parkRetryRunPark = "epic/epic moved: at bbb, not the stored base aaa"
)

// branchRunParked starts the integrate run at parkRetryRunPath of a new claimEpic and parks it as a handed-over
// question park, with the reason the integrate node gives when the epic's branch moved. The park opens the epic's park
// question, which names the run.
func branchRunParked(t *testing.T, s *Store) {
	t.Helper()
	branchRunParkedAfter(t, s)
}

// branchRunParkedAfter is branchRunParked with the runs in before started first, so the park opens while they run.
func branchRunParkedAfter(t *testing.T, s *Store, before ...NodeRun) {
	t.Helper()
	ctx := context.Background()
	createEpic(t, s, fullEpic(claimEpic))
	runs := append(append([]NodeRun{}, before...),
		NodeRun{Path: parkRetryRunPath, ID: "id-s1", Node: "integrate", Kind: "integrate", Attempt: 1})
	if err := s.StartNodes(ctx, claimEpic, runs, nil, claimedAt()); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
	if err := s.ParkNode(
		ctx, claimEpic, parkRetryRunPath, 1, "failed", parkRetryRunPark, ParkClassHandedOver, parkRetryRunPark,
		claimedAt(),
	); err != nil {
		t.Fatalf("ParkNode: %v", err)
	}
}

// runAtPath returns the node run of claimEpic at path as the store reads it back. It fails the test when there is none.
func runAtPath(t *testing.T, s *Store, path string) NodeRun {
	t.Helper()
	runs, err := s.NodeRuns(context.Background(), claimEpic)
	if err != nil {
		t.Fatalf("NodeRuns: %v", err)
	}
	for _, run := range runs {
		if run.Path == path {
			return run
		}
	}
	t.Fatalf("no node run at %s", path)
	return NodeRun{}
}

// TestParkRetryRerunAnswerRetryRerunsTheParkedRunOfItsQuestion checks that answering retry to the park question reruns
// the parked run the question names, at its next attempt, and ends the epic's park.
func TestParkRetryRerunAnswerRetryRerunsTheParkedRunOfItsQuestion(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	branchRunParked(t, s)

	if _, err := s.AnswerQuestion(
		context.Background(),
		claimEpic,
		"D3",
		"",
		1,
		ChoiceRetry,
		Maker{},
		claimedAt(),
	); err != nil {
		t.Fatalf("AnswerQuestion retry: %v", err)
	}
	run := runAtPath(t, s, parkRetryRunPath)
	if run.State != NodeRunning || run.Attempt != 2 || run.Outcome != "" || run.Output != "" {
		t.Errorf("run after retry = %+v, want running at attempt 2 with its outcome and output cleared", run)
	}
	if _, parked := epicFlags(t, s); parked != "" {
		t.Errorf("parked after the retry answer = %q, want empty", parked)
	}
}

// TestParkRetryRerunLeavesAnotherParkedRunOfTheSameNodeParked checks that the retry of a park question reruns only the run
// its question names, and leaves another parked run of the same node id, under another path, parked.
func TestParkRetryRerunLeavesAnotherParkedRunOfTheSameNodeParked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const other = "plan/S2/integrate"
	s := openEpicStore(t)
	branchRunParked(t, s)
	runs := []NodeRun{{Path: other, ID: "id-s2", Node: "integrate", Kind: "integrate", Attempt: 1}}
	if err := s.StartNodes(ctx, claimEpic, runs, nil, claimedAt()); err != nil {
		t.Fatalf("StartNodes of %s: %v", other, err)
	}
	const park = "workflow node plan/S2/integrate failed: boom"
	if err := s.ParkNode(ctx, claimEpic, other, 1, "failed", "boom", ParkClassNode, park, claimedAt()); err != nil {
		t.Fatalf("ParkNode of %s: %v", other, err)
	}

	if _, err := s.AnswerQuestion(ctx, claimEpic, "D3", "", 1, ChoiceRetry, Maker{}, claimedAt()); err != nil {
		t.Fatalf("AnswerQuestion retry: %v", err)
	}
	if run := runAtPath(t, s, parkRetryRunPath); run.State != NodeRunning || run.Attempt != 2 {
		t.Errorf("run %s after retry = %+v, want running at attempt 2", parkRetryRunPath, run)
	}
	if run := runAtPath(t, s, other); run.State != NodeParked || run.Attempt != 1 {
		t.Errorf("run %s after retry = %+v, want parked at attempt 1", other, run)
	}
}

// TestParkRetryRerunOtherAnswerRerunsNothing checks that answering a park question with a choice other than retry leaves
// the run it names parked, while the epic's park ends as it does for any answer to a park question. The epic holds a
// running plan run when the park opens, so the question offers other.
func TestParkRetryRerunOtherAnswerRerunsNothing(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	branchRunParkedAfter(t, s, NodeRun{Path: "plan", ID: "id-plan", Node: "plan", Kind: "plan", Attempt: 1})

	if _, err := s.AnswerQuestion(
		context.Background(), claimEpic, "D3", "Keep the run parked", 1, ChoiceOther, Maker{},
		claimedAt()); err != nil {
		t.Fatalf("AnswerQuestion other: %v", err)
	}
	if run := runAtPath(t, s, parkRetryRunPath); run.State != NodeParked || run.Attempt != 1 {
		t.Errorf("run after other = %+v, want parked at attempt 1", run)
	}
	if _, parked := epicFlags(t, s); parked != "" {
		t.Errorf("parked after the other answer = %q, want empty", parked)
	}
}

// TestParkRetryRerunRetryEpicRerunsTheParkedRunOfItsOpenQuestion checks that RetryEpic ending a park reruns the parked run
// its open park question names, at its next attempt, as it answers the question retry.
func TestParkRetryRerunRetryEpicRerunsTheParkedRunOfItsOpenQuestion(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	branchRunParked(t, s)

	if err := s.RetryEpic(
		context.Background(),
		claimEpic,
		Maker{By: MakerOwner},
		time.Unix(1700000000, 0),
	); err != nil {
		t.Fatalf("RetryEpic: %v", err)
	}
	if run := runAtPath(t, s, parkRetryRunPath); run.State != NodeRunning || run.Attempt != 2 {
		t.Errorf("run after RetryEpic = %+v, want running at attempt 2", run)
	}
	if _, parked := epicFlags(t, s); parked != "" {
		t.Errorf("parked after RetryEpic = %q, want empty", parked)
	}
}
