package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
)

// ordinaryEpic is the epic the ordinary evidence tests deliver.
const ordinaryEpic = "orrery-1a2b3c4/epic-ordinary"

// ordinaryCandidate is the commit the ordinary evidence tests' implementer made on buildBase.
const ordinaryCandidate = "c0ffee24e4bfc11691be94b7acdce4340bce6cac"

// ordinaryCapture is the capture of the ordinary evidence tests' task.
func ordinaryCapture() []string {
	return []string{"/usr/bin/env", "go", "test", "-count=1", "-v", "-run", "^TestGreeting$", "."}
}

// ordinaryAt returns the second offset seconds after the ordinary evidence tests' base time.
func ordinaryAt(offset int64) time.Time {
	return time.Unix(1700000900+offset, 0)
}

// plannedOrdinaryEpic stores ordinaryEpic accepted and plans its one capture task, which proves R1.
func plannedOrdinaryEpic(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s := openEpicStore(t)
	row := fullEpic(ordinaryEpic)
	row.Base = "main"
	createEpic(t, s, row)
	if _, err := s.ClaimTurn(ctx, ordinaryEpic, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	plan := PlannerTurnResult{
		Decisions: []string{"The engine runs each capture"},
		Tasks: []EpicTaskInput{{
			Title: "Greet from the CLI", Deliverable: "The CLI prints the greeting", Files: []string{"greeting.go"},
			Requirements: []string{"R1"}, Gate: "check",
			Evidence: evidence.Item{
				Capture: ordinaryCapture(), Limit: 600, Artifacts: []string{"out/greeting.txt"},
				Conclusion: "TestGreeting passes", Judge: "read the output",
			},
		}},
		Outline: "Greet",
		Outcome: "work",
	}
	if err := s.CompleteTurn(ctx, ordinaryEpic, 1, plan, completedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	return s
}

// endedOrdinaryCheck stores a check of task 1 of ordinaryEpic in phase at revision, ended with exit and stdout.
func endedOrdinaryCheck(t *testing.T, s *Store, id, phase, revision string, exit int, stdout string, at int64) {
	t.Helper()
	ctx := context.Background()
	check := NodeCheck{
		ID: id, Epic: ordinaryEpic, Path: OrdinaryReceiptPath(1, 0, phase, 0), Revision: revision,
		Argv: ordinaryCapture(), Limit: 600,
	}
	if err := s.AddNodeCheck(ctx, check, ordinaryAt(at)); err != nil {
		t.Fatalf("AddNodeCheck %s: %v", id, err)
	}
	if err := s.EndNodeCheck(ctx, id, NodeCheckEnd{Exit: exit, Stdout: stdout}, ordinaryAt(at+5)); err != nil {
		t.Fatalf("EndNodeCheck %s: %v", id, err)
	}
}

// deliverOrdinaryTask moves task 1 of ordinaryEpic from red through green to done, unreviewed, at ordinaryCandidate.
func deliverOrdinaryTask(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	red := TaskBuild{Stage: "red", Base: buildBase}
	green := TaskBuild{Stage: "green", Base: buildBase, Attempt: 1, Revision: ordinaryCandidate}
	review := green
	review.Stage = "review"
	steps := []TaskBuild{{}, red, green, review}
	for i := 1; i < len(steps); i++ {
		if err := s.SetTaskBuild(ctx, ordinaryEpic, 1, steps[i-1], steps[i]); err != nil {
			t.Fatalf("SetTaskBuild to %s: %v", steps[i].Stage, err)
		}
	}
	if err := s.AcceptTask(ctx, ordinaryEpic, 1, review, "unreviewed"); err != nil {
		t.Fatalf("AcceptTask: %v", err)
	}
}

const (
	ordinaryRedID   = "0123456789abcdef0123456789abcd01"
	ordinaryGreenID = "0123456789abcdef0123456789abcd02"
	ordinaryFailOut = "=== RUN   TestGreeting\n--- FAIL: TestGreeting (0.00s)\nFAIL\n"
	ordinaryPassOut = "=== RUN   TestGreeting\n--- PASS: TestGreeting (0.00s)\nPASS\n"
)

// TestOrdinaryEvidence checks that a delivered task's engine-run red and green receipts read back as one text with
// the task's claim, its requirement, its command, its base and candidate, and each receipt's id, revision, exit and
// output, and with no word of the implementer's own summary.
func TestOrdinaryEvidence(t *testing.T) {
	t.Parallel()
	s := plannedOrdinaryEpic(t)
	endedOrdinaryCheck(t, s, ordinaryRedID, evidence.PhaseRed, buildBase, 1, ordinaryFailOut, 0)
	endedOrdinaryCheck(t, s, ordinaryGreenID, evidence.PhaseGreen, ordinaryCandidate, 0, ordinaryPassOut, 10)
	deliverOrdinaryTask(t, s)

	text, err := ordinarySnapshot(t, s).OrdinaryEvidence()
	if err != nil {
		t.Fatalf("OrdinaryEvidence: %v", err)
	}
	for _, want := range []string{
		"T1 Greet from the CLI",
		"R1 Stored as ordered rows",
		"Claim: TestGreeting passes",
		`Command: ["/usr/bin/env","go","test","-count=1","-v","-run","^TestGreeting$","."]`,
		"base " + buildBase,
		"candidate " + ordinaryCandidate,
		"red receipt " + ordinaryRedID + " at " + buildBase + ": exit 1",
		"--- FAIL: TestGreeting",
		"green receipt " + ordinaryGreenID + " at " + ordinaryCandidate + ": exit 0",
		"--- PASS: TestGreeting",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("OrdinaryEvidence text lacks %q:\n%s", want, text)
		}
	}
}

// TestOrdinaryEvidenceRefusesMissingReceipts checks that a delivered task without a passing green receipt at its
// candidate, or without a red receipt at its base, and a task still open, each fail the read with what is missing.
func TestOrdinaryEvidenceRefusesMissingReceipts(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(t *testing.T, s *Store)
		want  string
	}{
		{
			name: "no green receipt",
			setup: func(t *testing.T, s *Store) {
				t.Helper()
				endedOrdinaryCheck(t, s, ordinaryRedID, evidence.PhaseRed, buildBase, 1, ordinaryFailOut, 0)
				deliverOrdinaryTask(t, s)
			},
			want: "T1 has no passing green receipt at " + ordinaryCandidate,
		},
		{
			name: "a failing green receipt",
			setup: func(t *testing.T, s *Store) {
				t.Helper()
				endedOrdinaryCheck(t, s, ordinaryRedID, evidence.PhaseRed, buildBase, 1, ordinaryFailOut, 0)
				endedOrdinaryCheck(
					t,
					s,
					ordinaryGreenID,
					evidence.PhaseGreen,
					ordinaryCandidate,
					1,
					ordinaryFailOut,
					10,
				)
				deliverOrdinaryTask(t, s)
			},
			want: "T1 has no passing green receipt at " + ordinaryCandidate,
		},
		{
			name: "a green receipt at another commit",
			setup: func(t *testing.T, s *Store) {
				t.Helper()
				endedOrdinaryCheck(t, s, ordinaryRedID, evidence.PhaseRed, buildBase, 1, ordinaryFailOut, 0)
				endedOrdinaryCheck(t, s, ordinaryGreenID, evidence.PhaseGreen, buildBase, 0, ordinaryPassOut, 10)
				deliverOrdinaryTask(t, s)
			},
			want: "T1 has no passing green receipt at " + ordinaryCandidate,
		},
		{
			name: "no red receipt",
			setup: func(t *testing.T, s *Store) {
				t.Helper()
				endedOrdinaryCheck(
					t,
					s,
					ordinaryGreenID,
					evidence.PhaseGreen,
					ordinaryCandidate,
					0,
					ordinaryPassOut,
					10,
				)
				deliverOrdinaryTask(t, s)
			},
			want: "T1 has no red receipt at " + buildBase,
		},
		{
			name:  "an open task",
			setup: func(*testing.T, *Store) {},
			want:  "T1 is still open",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := plannedOrdinaryEpic(t)
			tc.setup(t, s)
			text, err := ordinarySnapshot(t, s).OrdinaryEvidence()
			if err == nil {
				t.Fatalf("OrdinaryEvidence = %q with no error, want one naming %q", text, tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("OrdinaryEvidence error = %v, want it to name %q", err, tc.want)
			}
		})
	}
}

// TestOrdinaryReceiptsPickTheNewestRanCheck checks that the baseline of a task is its newest red check at its base
// under its path and capture that ran: a check that did not run, one that exited store.EnvironmentExit, one at another
// revision and one of another capture are passed over.
func TestOrdinaryReceiptsPickTheNewestRanCheck(t *testing.T) {
	t.Parallel()
	task := ChangeTask{Seq: 1, Evidence: evidence.Item{Capture: ordinaryCapture()}, Build: TaskBuild{Base: buildBase}}
	path := OrdinaryReceiptPath(1, 0, evidence.PhaseRed, 0)
	ran := func(id string, exit int) NodeCheck {
		return NodeCheck{ID: id, Path: path, Revision: buildBase, Argv: ordinaryCapture(), State: NodeEnded, Exit: exit}
	}
	notRun := ran("not-run", 0)
	notRun.NotRun = "no slot"
	elsewhere := ran("elsewhere", 1)
	elsewhere.Revision = ordinaryCandidate
	other := ran("other-capture", 1)
	other.Argv = []string{"make", "check"}
	running := ran("running", 0)
	running.State = NodeRunning
	checks := []NodeCheck{
		ran("first", 1), ran("newest", 1), notRun, ran("environment", EnvironmentExit), elsewhere, other, running,
	}
	got := OrdinaryBaseline(checks, task)
	if len(got) != 1 || got[0].ID != "newest" {
		t.Errorf("OrdinaryBaseline = %+v, want the check newest alone", got)
	}
}

func TestOrdinaryCandidateCannotHideALaterFailure(t *testing.T) {
	t.Parallel()
	task := ChangeTask{
		Seq:      1,
		Evidence: evidence.Item{Capture: ordinaryCapture()},
		Build:    TaskBuild{Revision: ordinaryCandidate},
	}
	pass := NodeCheck{
		ID:       "pass",
		Path:     OrdinaryReceiptPath(1, 0, evidence.PhaseGreen, 0),
		Revision: ordinaryCandidate,
		Argv:     ordinaryCapture(),
		State:    NodeEnded,
	}
	failed := pass
	failed.ID, failed.Exit = "fail", 1
	timed := pass
	timed.ID, timed.TimedOut = "timeout", true
	for _, later := range []NodeCheck{failed, timed} {
		if got := OrdinaryCandidate([]NodeCheck{pass, later}, task)[0]; got.ID != "" {
			t.Errorf("used %q after %s", got.ID, later.ID)
		}
		if got := OrdinaryCandidate([]NodeCheck{later, pass}, task)[0]; got.ID != pass.ID {
			t.Errorf("lost later passing run after %s", later.ID)
		}
	}
}

func TestOrdinaryReceiptOrderWithinSecond(t *testing.T) {
	st := plannedOrdinaryEpic(t)
	endedOrdinaryCheck(t, st, ordinaryRedID, evidence.PhaseRed, buildBase, 1, ordinaryFailOut, 0)
	// IDs sort opposite to the two executions at the same timestamp.
	endedOrdinaryCheck(t, st, "z-pass", evidence.PhaseGreen, ordinaryCandidate, 0, ordinaryPassOut, 10)
	endedOrdinaryCheck(t, st, "a-fail", evidence.PhaseGreen, ordinaryCandidate, 1, ordinaryFailOut, 10)
	deliverOrdinaryTask(t, st)
	if text, err := ordinarySnapshot(t, st).OrdinaryEvidence(); err == nil ||
		!strings.Contains(err.Error(), "no passing green receipt") {
		t.Fatalf("later failure lost to ID ordering: %q, %v", text, err)
	}
}

func TestOrdinaryReceiptsRequireThePlannedCommand(t *testing.T) {
	t.Parallel()
	task := ChangeTask{
		Seq:      1,
		Evidence: evidence.Item{Capture: ordinaryCapture(), Limit: 60},
		Build:    TaskBuild{Base: buildBase},
	}
	for name, alter := range map[string]func(*NodeCheck){
		"limit":        func(c *NodeCheck) { c.Limit++ },
		"writer step":  func(c *NodeCheck) { c.Step = "writer" },
		"gate":         func(c *NodeCheck) { c.Gate = "check" },
		"stopped":      func(c *NodeCheck) { c.Stopped = "cancelled" },
		"other sample": func(c *NodeCheck) { c.Sample = "another" },
		"controller":   func(c *NodeCheck) { c.OnController = true },
	} {
		check := NodeCheck{
			ID:       "red",
			Path:     OrdinaryReceiptPath(1, 0, evidence.PhaseRed, 0),
			Revision: buildBase,
			Argv:     ordinaryCapture(),
			Limit:    60,
			State:    NodeEnded,
			Exit:     1,
		}
		alter(&check)
		if got := OrdinaryBaseline([]NodeCheck{check}, task); got[0].ID != "" {
			t.Errorf("accepted %s: %+v", name, got[0])
		}
	}
}

// The builder needs one handoff, even on a Change with a long history.
// Include additional proofs and every sample, ordered as NodeChecks orders
// them. The receipt matcher still checks the command and limit.
func TestOrdinaryChecksScope(t *testing.T) {
	t.Parallel()
	s := plannedOrdinaryEpic(t)
	const green = evidence.PhaseGreen
	task := ChangeTask{Seq: 1, AdditionalEvidence: []evidence.Item{{Capture: ordinaryCapture()}}}
	endedOrdinaryCheck(t, s, "other-base", green, buildBase, 1, "former", 10)
	endedOrdinaryCheck(t, s, "other-phase", evidence.PhaseRed, ordinaryCandidate, 1, "baseline", 20)
	endedOrdinaryCheck(t, s, "z", green, ordinaryCandidate, 1, "failure", 30)
	endedOrdinaryCheck(t, s, "a", green, ordinaryCandidate, 0, "passed", 40)
	for i, path := range []string{
		OrdinaryReceiptPath(2, 0, green, 0), OrdinaryReceiptPath(1, 1, green, 0),
		OrdinaryReceiptPath(1, 0, green, 1), OrdinaryReceiptPath(1, 0, green, 2),
	} {
		check := NodeCheck{
			ID: path, Epic: ordinaryEpic, Path: path, Revision: ordinaryCandidate, Argv: ordinaryCapture(), Limit: 600,
		}
		if err := s.AddNodeCheck(t.Context(), check, ordinaryAt(50+int64(i))); err != nil {
			t.Fatal(err)
		}
		if err := s.EndNodeCheck(t.Context(), check.ID, NodeCheckEnd{}, ordinaryAt(60)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.OrdinaryChecks(t.Context(), ordinaryEpic, task, green, ordinaryCandidate)
	if err != nil || len(got) != 3 || got[0].ID != "z" || got[1].ID != "a" ||
		got[2].Path != OrdinaryReceiptPath(1, 0, green, 1) {
		t.Fatalf("handoff receipts = %+v, err=%v", got, err)
	}
}

func ordinarySnapshot(t *testing.T, s *Store) *EpicFlow {
	t.Helper()
	flow, err := s.EpicFlow(t.Context(), ordinaryEpic)
	if err != nil {
		t.Fatal(err)
	}
	return &flow
}
