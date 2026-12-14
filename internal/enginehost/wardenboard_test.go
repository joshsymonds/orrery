package enginehost

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

type retryBroker struct {
	machineNowBroker
	cut grants.SignalSnapshot
}

func (b *retryBroker) SignalSnapshot(ctx context.Context) (grants.SignalSnapshot, error) {
	return b.cut, ctx.Err()
}

func TestFleetR5_ReusedGrant(t *testing.T) {
	ctx, at := t.Context(), commandStartTime()
	st := epicTestStore(t)
	scope := SignalScope{Session: "writer", Project: "paper"}
	argv := []string{"/bin/tool"}
	req := signalSubmission(scope.Session, "writer", scope.Project, "linux", argv, at,
		&fleetv1.FleetDimensions{CpuCores: proto.Float64(1)})
	req.RequestId, req.Argv = "retry", argv
	fleet.Size(req)
	r4Check(t, st.Submit(ctx, req))
	course := r4Course(t, st, grants.KindCommand, req.RequestId, "")
	held := grants.Grant{ID: "reused"}
	signals := course.run.signals
	r4Check(t, signals.begin(ctx, held, at))
	firstReadings := r4Measured()
	firstReadings.CpuUsec = proto.Int64(100)
	_, ended, err := course.rule(ctx, gateStop{
		grant: held, record: &hostexec.Exit{Cost: &holder.GateCost{Execution: firstReadings}},
	})
	r4Check(t, err)
	first, stopped, err := st.LastAttempt(ctx, req.RequestId)
	r4Check(t, err)
	if ended || stopped.GetOutcome() != r4Stop || stopped.GetReadings().GetCpuUsec() != 100 {
		t.Fatalf("expected interrupted attempt and requeue: %v", stopped)
	}
	r4Check(t, signals.begin(ctx, held, at))
	second := signals.key
	broker := &retryBroker{cut: grants.SignalSnapshot{
		At:      at,
		Waiting: []grants.BoardWait{{Request: "other", Project: scope.Project, Since: at}},
		Running: []grants.BoardRun{
			{Grant: held.ID, Project: scope.Project, Command: argv, Machine: "worker", Since: at},
		},
		Requests: map[string]*fleetv1.FleetRequest{req.RequestId: req},
		Attempts: map[string]fleet.AttemptKey{held.ID: {GrantID: held.ID, RequestID: req.RequestId}},
	}}
	reads := &MachineReads{Store: st, Broker: broker, Now: commandStartTime}
	access := reads.SignalAccess(st)
	checkRetryLive(t, access, scope, stopped, second)
	broker.cut.Attempts[held.ID] = second
	checkRetryLive(t, access, scope, stopped, second)
	for _, mismatch := range []fleet.AttemptKey{
		{GrantID: held.ID, RequestID: "conflict"},
		{GrantID: held.ID, RequestID: req.RequestId, AttemptID: "unrelated"},
	} {
		broker.cut.Attempts[held.ID] = mismatch
		denied, readErr := access.Board(ctx, scope, &v1.WardenBoardRequest{Grant: held.ID})
		if denied != nil || connect.CodeOf(readErr) != connect.CodePermissionDenied {
			t.Fatalf("mismatched broker identity: %v %v", denied, readErr)
		}
		t.Logf("mismatched identity %+v denied: %v", mismatch, readErr)
	}

	passed := r4Record(t, course)
	broker.cut.Running, broker.cut.Attempts, broker.cut.Requests = nil, nil, nil
	overview, err := access.Board(ctx, scope, &v1.WardenBoardRequest{})
	r4Check(t, err)
	if overview.Page.Total != 1 || len(overview.Entries) != 1 || overview.Entries[0].Request != "other" {
		t.Fatalf("completed retries changed unrelated overview: %v", overview)
	}
	if first.AttemptID == second.AttemptID || first.GrantID != held.ID || second.GrantID != held.ID {
		t.Fatalf("expected distinct attempts on one grant: %v %v", first, second)
	}
	t.Logf("grant %s: %s %s, %s %s", held.ID, first.AttemptID, stopped.Outcome, second.AttemptID, passed.Outcome)
	want := map[string]*fleetv1.FleetFeedback{first.AttemptID: stopped, second.AttemptID: passed}
	for _, q := range []*v1.WardenBoardRequest{{Request: req.RequestId}, {Grant: held.ID}} {
		checkRetryPages(t, access, scope, q, want)
	}
	metrics, err := access.Metrics(ctx, scope, &v1.CommandMetricsRequest{Grant: held.ID})
	r4Check(t, err)
	if len(metrics.Runs) != 1 || metrics.Runs[0].Request != req.RequestId || metrics.Runs[0].Attempt != "" ||
		metrics.Runs[0].Feedback != nil {
		t.Fatalf("grant-only process cannot identify an attempt: %v", metrics)
	}
}

func checkRetryLive(
	t *testing.T,
	access SignalAccess,
	scope SignalScope,
	stopped *fleetv1.FleetFeedback,
	live fleet.AttemptKey,
) {
	t.Helper()
	ctx := t.Context()
	overview, err := access.Board(ctx, scope, &v1.WardenBoardRequest{})
	r4Check(t, err)
	if overview.Page.Total != 2 || len(overview.Entries) != 2 ||
		overview.Counts[waitingState] != 1 || overview.Counts[runningState] != 1 ||
		overview.Entries[0].Request != "other" || overview.Entries[1].Attempt != live.AttemptID {
		t.Fatalf("active overview: %v", overview)
	}
	board, err := access.Board(ctx, scope, &v1.WardenBoardRequest{Grant: live.GrantID})
	r4Check(t, err)
	if len(board.Entries) != 2 || board.Counts[completedState] != 1 || board.Counts[runningState] != 1 {
		t.Fatal(board)
	}
	for _, entry := range board.Entries {
		if entry.State == runningState {
			if entry.Attempt != live.AttemptID || entry.Machine != "worker" || entry.Feedback.GetReadings() != nil ||
				entry.Feedback.GetAttemptId() != live.AttemptID {
				t.Fatalf("wrong live binding: %v", entry)
			}
		} else if entry.Machine != "" || entry.Attempt != stopped.AttemptId || !proto.Equal(entry.Feedback, stopped) {
			t.Fatalf("live data on interrupted attempt: %v", entry)
		}
	}
	metrics, err := access.Metrics(ctx, scope, &v1.CommandMetricsRequest{Grant: live.GrantID})
	r4Check(t, err)
	if len(metrics.Runs) != 1 || metrics.Runs[0].Attempt != live.AttemptID {
		t.Fatalf("grant lookup lost live attempt: %v", metrics)
	}
}

func checkRetryPages(t *testing.T, access SignalAccess, scope SignalScope, q *v1.WardenBoardRequest,
	want map[string]*fleetv1.FleetFeedback) {
	t.Helper()
	ctx := t.Context()
	q.Page = &v1.SignalPage{Limit: 1}
	link := new(v1.RunEstimatesRequest)
	seen := map[string]bool{}
	for page := range 2 {
		board, err := access.Board(ctx, scope, q)
		r4Check(t, err)
		if board.Page.Total != 2 || board.Counts[completedState] != 2 || len(board.Entries) != 1 ||
			(board.Page.NextCursor == "") != (page == 1) {
			t.Fatalf("board page %d: %v", page, board)
		}
		entry := board.Entries[0]
		if seen[entry.Attempt] || want[entry.Attempt] == nil || !proto.Equal(entry.Feedback, want[entry.Attempt]) {
			t.Fatalf("duplicate or wrong board feedback: %v", entry)
		}
		seen[entry.Attempt] = true
		q.Page.Snapshot, q.Page.Cursor = board.Page.Snapshot, board.Page.NextCursor
		link.Reset()
		for _, detail := range board.Details {
			if detail.Source == "run_estimates" {
				r4Check(t, protojson.Unmarshal([]byte(detail.Text), link))
			}
		}
		if link.Request != entry.Request || link.Grant != entry.Grant ||
			link.GetPage().GetSnapshot() != q.Page.Snapshot {
			t.Fatalf("missing or unbound estimate link: %v", link)
		}
	}
	boardTotal := len(seen)
	link.Page.Limit = 1
	clear(seen)
	for page := range 2 {
		estimates, err := access.Estimates(ctx, scope, link)
		r4Check(t, err)
		if estimates.Page.Total != 2 || len(estimates.Attempts) != 1 || estimates.Page.Snapshot != q.Page.Snapshot ||
			(estimates.Page.NextCursor == "") != (page == 1) {
			t.Fatalf("estimate page %d: %v", page, estimates)
		}
		pair := estimates.Attempts[0]
		if seen[pair.AttemptId] || !proto.Equal(pair, want[pair.AttemptId]) {
			t.Fatalf("duplicate or wrong estimate feedback: %v", pair)
		}
		seen[pair.AttemptId] = true
		link.Page.Cursor = estimates.Page.NextCursor
	}
	t.Logf("request=%q grant=%q: board total %d, linked run_estimates total %d, one attempt per page",
		q.Request, q.Grant, boardTotal, len(seen))
}
