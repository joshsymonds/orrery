package enginehost

import (
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// verifyingJudgeReason is the judge's reason the verifying tests give: the running system has not yet done what the
// check reads.
const verifyingJudgeReason = "the running system has not yet pushed the tag the check reads"

// verifyingRelease holds the release of the epic id, which is at repo and based at releaseTestBase, verifying: both
// release steps passed at attempt 1, and the epic's after-release check recorded undetermined, so VerifyRelease moves the
// epic from releasing to verifying at time at.
func verifyingRelease(t *testing.T, st *store.Store, id, repo string, at time.Time) {
	t.Helper()
	ctx := t.Context()
	if err := st.CreateEpic(ctx, store.ChangeRow{
		ID: id, Repository: repo, Base: releaseTestBase, Title: "Synthetic due epic", Intent: "Synthetic intent.",
		Care: "serious", Phase: store.PhaseClean, Created: at, Changed: at, ReleaseSteps: releaseTestSteps(),
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", id, err)
	}
	if err := st.StartRelease(ctx, id, at); err != nil {
		t.Fatalf("StartRelease: %v", err)
	}
	run := store.NodeRun{Path: "release", ID: "id-release", Node: "release", Kind: "release", Attempt: 1}
	if err := st.StartNodes(ctx, id, []store.NodeRun{run}, nil, at); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
	records := []store.ReleaseRun{
		{
			Part: store.ReleasePartStep, Position: 1, Attempt: 1, Step: "push tag", Evidence: "run-push",
			Passed: true, At: at,
		},
		{
			Part: store.ReleasePartStep, Position: 2, Attempt: 1, Step: "publish", Evidence: "run-publish",
			Passed: true, At: at,
		},
		{
			Part: store.ReleasePartAfterRelease, Position: 1, Attempt: 1, Step: "R1", Evidence: "run-r1",
			End: store.ReleaseEndUndetermined, Reason: verifyingJudgeReason, At: at,
		},
	}
	for _, release := range records {
		if err := st.RecordRelease(ctx, id, release); err != nil {
			t.Fatalf("RecordRelease %s %d: %v", release.Part, release.Position, err)
		}
	}
	if err := st.VerifyRelease(ctx, id, 1, verifyingJudgeReason, at); err != nil {
		t.Fatalf("VerifyRelease: %v", err)
	}
}

// TestAfterReleaseVerifyingWaitNoDeadline: a planner's wait on a verifying epic asks the owner nothing at its deadline.
// The deadline passes while the epic verifies, and the wait starts a new period of its max: it stands with no deadline
// question on the epic, and the epic stays verifying.
func TestAfterReleaseVerifyingWaitNoDeadline(t *testing.T) {
	t.Parallel()
	st, _ := openStore(t)
	start := time.Unix(duePassStamp, 0)
	verifyingRelease(t, st, duePassEpic, duePassRepo, start)
	planWait(t, st, start.Add(time.Minute), waitActionOf(waitCheckEvery))
	carryOut(t, st, pendingOf(t, st)[0], start.Add(time.Minute))
	wait := standingWaitOf(t, st)

	passAt(t, st, wait.Deadline)
	if questions := deadlineQuestions(t, st); len(questions) != 0 {
		t.Fatalf("deadline questions = %+v, want none while the epic verifies", questions)
	}
	restarted := standingWaitOf(t, st)
	if want := wait.Deadline.Add(waitCheckMax); !restarted.Deadline.Equal(want) {
		t.Errorf("deadline = %v, want a new period of the max from the deadline, %v", restarted.Deadline, want)
	}
	row, err := st.Epic(t.Context(), duePassEpic)
	if err != nil {
		t.Fatalf("Epic %s: %v", duePassEpic, err)
	}
	if row.Phase != store.PhaseVerifying {
		t.Errorf("phase = %q after the deadline, want verifying", row.Phase)
	}
}

// TestAfterReleaseVerifyingResumeAccepted: ReleaseEpic, the owner's resume, is accepted for a verifying epic. It reads the
// checks again: the reply shows the epic releasing, and the release run runs again at its next attempt.
func TestAfterReleaseVerifyingResumeAccepted(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	verifyingRelease(t, st, epicServiceID, releaseTestRepo, time.Unix(turnStarted, 0))
	client := newEpicsClient(t, startEpicServer(t, st))

	released, err := client.ReleaseEpic(ctx, connect.NewRequest(&v1.ReleaseEpicRequest{Id: epicServiceID}))
	if err != nil {
		t.Fatalf("ReleaseEpic of a verifying epic: %v", err)
	}
	if phase := released.Msg.GetEpic().GetPhase(); phase != store.PhaseReleasing {
		t.Fatalf("phase = %q in the ReleaseEpic reply, want %s", phase, store.PhaseReleasing)
	}
	if got := getEpicOK(t, client); !proto.Equal(got, released.Msg.GetEpic()) {
		t.Fatalf("GetEpic = %v, want the resumed epic %v", got, released.Msg.GetEpic())
	}
	flow, err := st.EpicFlow(ctx, epicServiceID)
	if err != nil {
		t.Fatalf("EpicFlow: %v", err)
	}
	runs := slices.DeleteFunc(slices.Clone(flow.Runs), func(run store.NodeRun) bool {
		return run.Kind != "release"
	})
	if len(runs) != 1 || runs[0].State != store.NodeRunning || runs[0].Attempt != 2 {
		t.Errorf("release runs = %+v, want the one release run running at attempt 2, the next attempt the checks "+
			"are read at", runs)
	}
}
