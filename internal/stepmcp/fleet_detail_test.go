package stepmcp

import (
	"context"
	"database/sql"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const signalSecret = "testOnlyCredentialValue"

type detailCut struct {
	*grants.Broker
	cut        grants.SignalSnapshot
	generation atomic.Int32
	version    atomic.Int32
}

func (d *detailCut) SignalSnapshot(ctx context.Context) (grants.SignalSnapshot, error) {
	cut := d.cut
	cut.ID = fmt.Sprint(d.generation.Load())
	return cut, ctx.Err()
}

type detailRig struct {
	*detailCut
	st     *store.Store
	server *httptest.Server
}

func (d *detailRig) peerFor(t *testing.T, id string) *peer {
	t.Helper()
	opt := connect.WithInterceptors(CallerInterceptor(func(name string) string {
		if name == protocol.EnvSession {
			return id
		}
		return ""
	}))
	return stepPeerWith(
		t,
		WithMachines(enginev1connect.NewMachinesClient(d.server.Client(), d.server.URL, opt)),
		WithFailures(enginev1connect.NewFailuresClient(d.server.Client(), d.server.URL, opt)),
	)
}

func newDetailRig(t *testing.T, n int) *detailRig {
	t.Helper()
	ctx := t.Context()
	at := time.Unix(1800000000, 0)
	path := filepath.Join(t.TempDir(), "signals.db")
	storetest.Seed(t, path)
	st, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	if err = st.CreateEpic(
		ctx,
		store.ChangeRow{
			ID:         "change-a",
			Repository: "own",
			Title:      "Synthetic",
			Phase:      "accepted",
			Created:    at,
			Changed:    at,
		},
	); err != nil {
		t.Fatal(err)
	}
	for _, step := range []store.StepAdd{{ID: "judge", Role: "fleet-warden"}, {ID: "other-judge", Role: "warden"}, {ID: "worker", Role: "implementer", Workspace: "own"}, {ID: "outside", Role: "implementer", Workspace: "foreign"}, {ID: "unbound"}} {
		if err = st.ApplyEngine(
			ctx,
			[]store.EngineOp{store.EngineAdd{ID: step.ID, State: "working", Kind: store.KindStep}, step},
			at,
		); err != nil {
			t.Fatal(err)
		}
	}
	cut := grants.SignalSnapshot{
		At:       at,
		Machines: []grants.FleetBoardMachine{{Name: "box", Class: "spot"}},
		Attempts: map[string]fleet.AttemptKey{"g1": {RequestID: "q1", AttemptID: "a1", GrantID: "g1"}},
	}
	for i := 1; i <= n; i++ {
		cut.Waiting = append(
			cut.Waiting,
			grants.BoardWait{
				Request:  fmt.Sprintf("wait-%03d", i),
				Project:  fmt.Sprintf("project-%d", i%11),
				Command:  []string{"sh", "-c", strings.Repeat("build; ", 500) + "token=" + signalSecret},
				Since:    at.Add(-time.Minute),
				Reason:   grants.WaitCores,
				ReasonOn: "box",
			},
		)
	}
	argv := []string{
		"bash",
		"-c",
		"printf 'words here'; TOKEN=" + signalSecret,
		"--password",
		signalSecret,
		"-H",
		"Authorization:",
		"Bearer",
		signalSecret,
		"tail with spaces",
		"--access-token", "=", signalSecret, "curl -u user:" + signalSecret + "; echo done",
		"curl -H 'Authorization: Bearer " + signalSecret + "'; echo next",
	}
	cut.Running = []grants.BoardRun{
		{
			Grant:          "g1",
			Project:        "own",
			Repository:     "own",
			RepositoryHost: "node",
			Machine:        "box",
			Epic:           "change-a",
			Command:        argv,
			Since:          at.Add(-time.Minute),
		},
	}
	seedDetail(t, st, path, &cut, argv)
	seedJournalDetail(t, st, at, cut.Samples["box"].Machine)
	broker := &detailCut{Broker: grants.NewBroker(grants.Config{Now: func() time.Time { return at }}), cut: cut}
	t.Cleanup(broker.Close)
	reads := &enginehost.MachineReads{
		Broker: broker,
		Store:  st,
		Now:    func() time.Time { return at },
		Guidance: func(_ context.Context, source enginehost.GuidanceSource) (*v1.SignalDetail, error) {
			if source.Host != "node" || source.Repository != "own" {
				return nil, fmt.Errorf("invalid source: %s", signalSecret)
			}
			return &v1.SignalDetail{
				Kind:   "guidance",
				Source: fmt.Sprintf("node:own/.orrery/guidance.md@v%d", broker.version.Load()),
				Text:   strings.Repeat("a", 2040) + " token=" + signalSecret + "\nDec 12 owner: inspect the last wait",
			}, nil
		},
	}
	server := httptest.NewServer(
		enginehost.NewHandler(enginehost.ServeConfig{Machines: reads, Signals: reads.SignalAccess(st), Failures: st}),
	)
	t.Cleanup(server.Close)
	return &detailRig{detailCut: broker, st: st, server: server}
}

func seedDetail(t *testing.T, st *store.Store, path string, cut *grants.SignalSnapshot, argv []string) {
	t.Helper()
	ctx := t.Context()
	at := cut.At
	db, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT orrery_internal.begin_write('all')"); err != nil {
		t.Fatal(err)
	}
	q := sqlcgen.New(tx)
	marshal := func(m proto.Message) []byte {
		b, e := proto.Marshal(m)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	project := &fleetv1.FleetProvenance{Session: "worker", Project: "own", Workload: "build", Environment: "linux"}
	request := &fleetv1.FleetRequest{
		RequestId:  "q1",
		Provenance: project,
		Arrived:    timestamppb.New(at),
		Argv:       argv,
		Submitted:  &fleetv1.FleetDimensions{CpuCores: proto.Float64(2)},
	}
	if err = q.InsertSignalRequest(
		ctx,
		sqlcgen.InsertSignalRequestParams{
			RequestID:   "q1",
			Project:     "own",
			Requester:   "worker",
			Workload:    "build",
			Environment: "linux",
			ArrivedUsec: at.UnixMicro(),
			RequestPb:   marshal(request),
		},
	); err != nil {
		t.Fatal(err)
	}
	if err = q.InsertSignalAttempt(
		ctx,
		sqlcgen.InsertSignalAttemptParams{
			RequestID:   "q1",
			GrantID:     sql.NullString{String: "g1", Valid: true},
			AttemptID:   "a1",
			AttemptNo:   1,
			StartedUsec: at.UnixMicro(),
		},
	); err != nil {
		t.Fatal(err)
	}
	feedback := &fleetv1.FleetFeedback{
		RequestId:   "q1",
		GrantId:     "g1",
		AttemptId:   "a1",
		Provenance:  project,
		Submitted:   request.Submitted,
		Actual:      &fleetv1.FleetDimensions{CpuCores: proto.Float64(3)},
		SignedError: &fleetv1.FleetDimensions{CpuCores: proto.Float64(1)},
		Outcome:     fleetv1.FleetOutcome_FLEET_OUTCOME_FAILED,
	}
	if count, completeErr := q.CompleteSignalAttempt(
		ctx,
		sqlcgen.CompleteSignalAttemptParams{
			RequestID:     "q1",
			AttemptID:     "a1",
			CompletedUsec: sql.NullInt64{Int64: at.UnixMicro(), Valid: true},
			FeedbackPb:    marshal(feedback),
		},
	); completeErr != nil ||
		count != 1 {
		t.Fatalf("seed feedback: %v", completeErr)
	}
	for i, value := range []float64{91, 17} {
		when := at.Add(time.Duration(i-1) * time.Second)
		sample := &fleetv1.FleetSample{
			SampleId:  fmt.Sprintf("s%d", i),
			Machine:   &fleetv1.FleetMachine{MachineId: "machine-id", Incarnation: "boot-1"},
			Received:  timestamppb.New(when),
			Source:    "ssh",
			Memory:    &fleetv1.FleetPressure{FullAvg60: proto.Float64(value), SomeAvg10: proto.Float64(99)},
			BusyCores: proto.Float64(8),
		}
		if err = q.InsertSignalSample(
			ctx,
			sqlcgen.InsertSignalSampleParams{
				MachineID:    "machine-id",
				Incarnation:  "boot-1",
				SampleID:     sample.SampleId,
				Source:       "ssh",
				ReceivedUsec: when.UnixMicro(),
				SamplePb:     marshal(sample),
			},
		); err != nil {
			t.Fatal(err)
		}
		cut.Samples = map[string]*fleetv1.FleetSample{"box": sample}
	}
	if _, err = tx.ExecContext(ctx, "SELECT orrery_internal.finish_write()"); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err = st.RecordProcessRun(
		ctx,
		store.ProcessRun{
			Kind:            store.ProcessRunStepGate,
			Repository:      "own",
			Grant:           "g1",
			Epic:            "change-a",
			Argv:            argv,
			MachineInstance: "box",
			Started:         at.Add(-time.Minute),
			Ended:           at,
			Stderr:          "retained stop dump token=" + signalSecret + "\nframe 42",
			StopChoice:      "stop",
		},
	); err != nil {
		t.Fatal(err)
	}
	if _, err = st.AddRunRuling(
		ctx,
		store.RunRuling{
			Grant:  "g1",
			Epic:   "change-a",
			At:     at,
			Who:    "warden",
			Choice: "stop",
			Reason: "stalled token=" + signalSecret,
		},
	); err != nil {
		t.Fatal(err)
	}
	if err = st.RecordFailure(
		ctx,
		store.FailureRecord{
			Epic:     "change-a",
			Source:   "gate:hang",
			Commit:   strings.Repeat("a", 40),
			Ruling:   store.FailureRulingBase,
			KeyLines: "Authorization: Bearer " + signalSecret,
			Identity: store.FailureIdentity{
				Package:     "example",
				Test:        "TestHang",
				File:        "x.go",
				Sign:        "hang",
				Kind:        store.FailureKindHang,
				Description: "hang token=" + signalSecret,
			},
		},
		at,
	); err != nil {
		t.Fatal(err)
	}
}

// An R1 execution has a lease and linked observations, but no legacy process row.
func seedJournalDetail(t *testing.T, st *store.Store, at time.Time, machine *fleetv1.FleetMachine) {
	t.Helper()
	pin := &fleetv1.FleetComponent{Version: "v1", Sha256: "digest"}
	req := &fleetv1.FleetRequest{
		RequestId:  "q2",
		Arrived:    timestamppb.New(at),
		OriginOnly: true,
		Argv:       []string{"make", "test"},
		Keys: []*fleetv1.FleetWorkKey{
			{Repository: "own", Kind: fleetv1.FleetWorkKind_FLEET_WORK_KIND_GATE, WorkId: "gate2"},
		},
		Pins: &fleetv1.FleetPins{
			Source:       fleetv1.FleetSource_FLEET_SOURCE_LEGACY_ORIGIN_ONLY,
			CodeRevision: &fleetv1.FleetRevision{Commit: "rev", Sha256: "digest"},
			Runner:       pin,
			Capabilities: pin,
			Policy:       pin,
		},
	}
	if err := st.SaveFleetRequest(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	records := []*fleetv1.FleetRecord{
		{
			RecordId: "board",
			Body:     &fleetv1.FleetRecord_Board{Board: &fleetv1.FleetBoard{Generation: 1, RequestIds: []string{"q2"}}},
		},
		{
			RecordId: "grant",
			Body: &fleetv1.FleetRecord_Ruling{
				Ruling: &fleetv1.FleetRuling{
					BoardId:         "board",
					BoardGeneration: 1,
					Decision:        fleetv1.FleetDecision_FLEET_DECISION_GRANT,
					Explanation:     "ready",
				},
			},
		},
		{
			RecordId: "lease",
			Body: &fleetv1.FleetRecord_Lease{
				Lease: &fleetv1.FleetLease{Machine: machine, GrantId: "g2", HolderId: "holder", RulingId: "grant"},
			},
		},
		{
			RecordId: "a2",
			Body: &fleetv1.FleetRecord_Attempt{
				Attempt: &fleetv1.FleetAttempt{Machine: machine, GrantId: "g2", HolderId: "holder", LeaseId: "lease"},
			},
		},
		{
			RecordId: "cost",
			Body: &fleetv1.FleetRecord_Readings{
				Readings: &fleetv1.FleetReadings{
					AttemptId: "a2",
					Machine:   machine,
					Actual:    &fleetv1.FleetDimensions{RamBytes: proto.Int64(12345)},
				},
			},
		},
		{
			RecordId: "result",
			Body: &fleetv1.FleetRecord_Result{
				Result: &fleetv1.FleetResult{
					AttemptId:   "a2",
					LeaseId:     "lease",
					Machine:     machine,
					Outcome:     fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED,
					Explanation: "stopped token=" + signalSecret,
				},
			},
		},
		{
			RecordId: "feedback",
			Body: &fleetv1.FleetRecord_Feedback{
				Feedback: &fleetv1.FleetFeedback{AttemptId: "a2", ReadingsId: "cost", ResultId: "result"},
			},
		},
	}
	for _, record := range records {
		record.RequestId = req.RequestId
		record.Recorded = req.Arrived
	}
	if err := st.AppendFleetRecords(t.Context(), fleet.Append{RequestID: req.RequestId, Records: records}); err != nil {
		t.Fatal(err)
	}
}

func detailCall(t *testing.T, p *peer, name string, q, res proto.Message) {
	t.Helper()
	data, err := protojson.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	reply := p.tool(name, string(data))
	if strings.Contains(reply.text, signalSecret) {
		t.Fatalf("%s disclosed credential", name)
	}
	if reply.isError {
		t.Fatalf("%s: %s", name, reply.text)
	}
	if err = protojson.Unmarshal([]byte(reply.text), res); err != nil {
		t.Fatalf("%s invalid response", name)
	}
}

func detailNext(page *v1.SignalPageResult, limit uint32) *v1.SignalPage {
	return &v1.SignalPage{Snapshot: page.GetSnapshot(), Cursor: page.GetNextCursor(), Limit: limit}
}

func TestFleetR5_StepDetail(t *testing.T) {
	t.Parallel()
	for _, n := range []int{40, 400} {
		rig := newDetailRig(t, n)
		p := rig.peerFor(t, "judge")
		req := &v1.WardenBoardRequest{Page: &v1.SignalPage{Limit: 31}}
		got := new(v1.WardenBoardResponse)
		seen := 0
		for pages := 1; ; pages++ {
			detailCall(t, p, "warden_board", req, got)
			if got.GetPage().GetTotal() != uint64(n) || got.Counts["waiting"] != uint64(n) || len(got.Entries) == 0 {
				t.Fatal("incorrect board total")
			}
			for _, e := range got.Entries {
				seen++
				if e.Request != fmt.Sprintf("wait-%03d", seen) || e.Reason != string(grants.WaitCores) {
					t.Fatal("queue order/reason")
				}
			}
			if int(got.Page.Omitted) != n-seen {
				t.Fatal("omitted")
			}
			if got.Page.NextCursor == "" {
				if seen != n {
					t.Fatal("missing tail")
				}
				t.Logf("warden_board total=%d pages=%d last=%s", seen, pages, got.Entries[len(got.Entries)-1].Request)
				break
			}
			req.Page = detailNext(got.Page, 31)
		}
		last := got.Entries[len(got.Entries)-1]
		detailCall(
			t,
			p,
			"warden_board",
			&v1.WardenBoardRequest{
				Request: last.Request,
				Part:    "argv",
				Key:     last.DetailKeys[0],
				Page:    detailNext(got.Page, 1),
			},
			got,
		)
		checkScriptHint(t, p, last, got)
		argv := got.Details[0].Argv
		if len(argv) != 3 || argv[2] != strings.Repeat("build; ", 500)+"token=[redacted]" {
			t.Fatal("last script not exact")
		}
		detailCall(t, p, "warden_board", &v1.WardenBoardRequest{Grant: "g1", Page: detailNext(got.Page, 1)}, got)
		if len(got.Entries) != 1 || got.Entries[0].Request != "q1" || got.Entries[0].Attempt != "a1" {
			t.Fatal("grant identity")
		}
		followDetail(t, p, got)
		detailCall(t, p, "warden_board", &v1.WardenBoardRequest{Request: "q2", Grant: "g2"}, got)
		metrics := new(v1.CommandMetricsRequest)
		link(t, got, "command_metrics", metrics)
		m := new(v1.CommandMetricsResponse)
		detailCall(t, p, "command_metrics", metrics, m)
		if len(m.Runs) != 1 || m.Runs[0].Attempt != "a2" || m.Runs[0].Machine != "box" ||
			m.Runs[0].Feedback.GetActual().GetRamBytes() != 12345 ||
			m.Runs[0].Feedback.GetOutcome() != fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED ||
			len(m.Details) != 1 ||
			m.Details[0].Text != "ready" {
			t.Fatal("journal identity, measurements or ruling")
		}
		t.Log("R1 q2/g2/a2 machine=box interrupted RAM=12345 ruling=ready")
		if rig.cut.Running[0].Command[4] != signalSecret {
			t.Fatal("modified execution argv")
		}
	}
}

func link(t *testing.T, board *v1.WardenBoardResponse, kind string, q proto.Message) {
	t.Helper()
	for _, d := range board.Details {
		if d.Kind == "call" && (strings.HasPrefix(d.Key, kind+":") || d.Key == kind) {
			tool := kind
			if _, boardPart := q.(*v1.WardenBoardRequest); boardPart {
				tool = "warden_board"
			}
			if d.Source != tool {
				t.Fatal("wrong tool target")
			}
			if err := protojson.Unmarshal([]byte(d.Text), q); err != nil {
				t.Fatal("invalid link")
			}
			return
		}
	}
	t.Fatalf("no link for %s", kind)
}

// Follow the actual instruction with one tool call, without a prior detail key.
func checkScriptHint(t *testing.T, p *peer, row *v1.WardenEntry, keyed *v1.WardenBoardResponse) {
	t.Helper()
	board := &v1.WardenBoardResponse{Entries: []*v1.WardenEntry{row}}
	view := enginehost.JudgeView(&enginehost.JudgePreview{Board: board})
	_, hint, found := strings.Cut(view, "Script: warden_board ")
	args, _, end := strings.Cut(hint, "; guidance:")
	if !found || !end {
		t.Fatal("missing script lookup")
	}
	q := new(v1.WardenBoardRequest)
	if err := protojson.Unmarshal([]byte(args), q); err != nil || q.Request != row.Request ||
		q.Grant != row.Grant || q.Part != "argv" || q.Key != "" {
		t.Fatal("script lookup must identify the displayed work in one call")
	}
	direct := new(v1.WardenBoardResponse)
	detailCall(t, p, "warden_board", q, direct)
	if len(keyed.Details) != 1 || len(direct.Details) != 1 || !proto.Equal(direct.Details[0], keyed.Details[0]) {
		t.Fatal("script hint returned different evidence from the keyed lookup")
	}
}

func followDetail(t *testing.T, p *peer, board *v1.WardenBoardResponse) {
	t.Helper()
	q := new(v1.WardenBoardRequest)
	out := new(v1.WardenBoardResponse)
	link(t, board, "argv", q)
	detailCall(t, p, "warden_board", q, out)
	if !slices.Equal(
		out.Details[0].Argv,
		[]string{
			"bash",
			"-c",
			"printf 'words here'; TOKEN=[redacted]",
			"--password",
			"[redacted]",
			"-H",
			"Authorization:",
			"Bearer",
			"[redacted]",
			"tail with spaces",
			"--access-token", "=", "[redacted]", "curl -u [redacted]; echo done",
			"curl -H 'Authorization: [redacted]'; echo next",
		},
	) {
		t.Fatal("argv boundaries/redaction")
	}
	checkScriptHint(t, p, board.Entries[0], out)
	link(t, board, "dump", q)
	detailCall(t, p, "warden_board", q, out)
	dump := out.Details[0]
	if dump.Dump.GetSha256() == "" || !strings.Contains(dump.Text, "frame 42") {
		t.Fatal("retained dump")
	}
	link(t, board, "guidance", q)
	q.Page.Limit = 1
	detailCall(t, p, "warden_board", q, out)
	if out.Page.Total != 2 || out.Page.NextCursor == "" {
		t.Fatal("guidance paging")
	}
	q.Page = detailNext(out.Page, 1)
	detailCall(t, p, "warden_board", q, out)
	if !strings.Contains(out.Details[0].Text, "last wait") || !strings.HasSuffix(out.Details[0].Source, "@v0") {
		t.Fatal("omitted guidance")
	}
	t.Logf(
		"argv:g1 exact redacted script + split password + Bearer, original boundaries; dump=%s frame 42 guidance page 2 source=%s",
		dump.Dump.ArtifactId,
		out.Details[0].Source,
	)
	link(t, board, "ruling", q)
	detailCall(t, p, "warden_board", q, out)
	if out.Details[0].GetRuling().GetChoice() != "stop" {
		t.Fatal("ruling")
	}
	history := new(v1.MachineHistoryRequest)
	link(t, board, "machine_history", history)
	history.Signals = []string{"memory.full_avg60"}
	history.Page.Limit = 1
	h := new(v1.MachineHistoryResponse)
	detailCall(t, p, "machine_history", history, h)
	if h.Details[0].Key != "memory.full_avg60" || h.Details[0].Text != "91" ||
		h.Rows[0].SamplesDetail[0].BusyCores != nil ||
		h.Rows[0].SamplesDetail[0].Memory.SomeAvg10 != nil {
		t.Fatal("selected pressure peak")
	}
	history.Page = detailNext(h.Page, 1)
	detailCall(t, p, "machine_history", history, h)
	if h.Rows[0].SamplesDetail[0].Memory.GetFullAvg60() != 17 {
		t.Fatal("last sample")
	}
	now := new(v1.MachineNowResponse)
	nowQuery := new(v1.MachineNowRequest)
	link(t, board, "machine_now", nowQuery)
	detailCall(t, p, "machine_now", nowQuery, now)
	if now.GetReadings().GetSample().GetSampleId() != "s1" {
		t.Fatal("authenticated now")
	}
	estimates := new(v1.RunEstimatesRequest)
	link(t, board, "run_estimates", estimates)
	a := new(v1.RunEstimatesResponse)
	detailCall(t, p, "run_estimates", estimates, a)
	if len(a.Attempts) != 1 || a.Attempts[0].Submitted.GetCpuCores() != 2 || a.Attempts[0].Actual.GetCpuCores() != 3 ||
		a.Attempts[0].SignedError.GetCpuCores() != 1 {
		t.Fatal("feedback")
	}
	metrics := new(v1.CommandMetricsRequest)
	link(t, board, "command_metrics", metrics)
	m := new(v1.CommandMetricsResponse)
	detailCall(t, p, "command_metrics", metrics, m)
	if len(m.Runs) != 1 || !proto.Equal(m.Runs[0].Feedback, a.Attempts[0]) || m.Rulings[0].Choice != "stop" {
		t.Fatal("command metrics join")
	}
	failure := new(v1.GetFailureRequest)
	link(t, board, "failure_get", failure)
	f := new(v1.GetFailureResponse)
	detailCall(t, p, "failure_get", failure, f)
	if f.GetItem().GetIdentity().GetTest() != "TestHang" || len(f.Occurrences) != 1 {
		t.Fatal("failure")
	}
	t.Logf(
		"machine_now ssh=s1 selected memory.full_avg60 peak=91 last=17 estimate q1/a1=2 actual=3 error=+1 ruling:g1=stop failure_get:%d TestHang",
		failure.Item,
	)
}

func TestFleetR5_StaleAndDenied(t *testing.T) {
	t.Parallel()
	rig := newDetailRig(t, 40)
	p := rig.peerFor(t, "judge")
	out := new(v1.WardenBoardResponse)
	detailCall(t, p, "warden_board", &v1.WardenBoardRequest{Page: &v1.SignalPage{Limit: 2}}, out)
	next := &v1.WardenBoardRequest{Page: detailNext(out.Page, 2)}
	refuse := func(peer *peer, name string, q proto.Message, code string) {
		t.Helper()
		raw, err := protojson.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		reply := peer.tool(name, string(raw))
		if !reply.isError || !strings.Contains(reply.text, code) || strings.Contains(reply.text, signalSecret) {
			t.Fatalf("%s expected %s", name, code)
		}
		t.Logf("%s: %s", name, code)
	}
	const stale = "failed_precondition"
	const denied = "permission_denied"
	refuse(rig.peerFor(t, "other-judge"), "warden_board", next, stale)
	refuse(p, "machine_history", &v1.MachineHistoryRequest{Machine: "box", Page: next.Page}, stale)
	bad := proto.CloneOf(next)
	bad.Page.Cursor += "tampered"
	refuse(p, "warden_board", bad, stale)
	next.Machine = "box"
	refuse(p, "warden_board", next, stale)
	next.Machine = ""
	rig.generation.Add(1)
	refuse(p, "warden_board", next, stale)
	detailCall(t, p, "warden_board", &v1.WardenBoardRequest{Request: "q1"}, out)
	guidance := new(v1.WardenBoardRequest)
	link(t, out, "guidance", guidance)
	rig.version.Add(1)
	refuse(p, "warden_board", guidance, stale)
	refuse(p, "warden_board", &v1.WardenBoardRequest{Grant: "g1", Request: "wait-010"}, denied)
	refuse(p, "warden_board", &v1.WardenBoardRequest{Grant: "g1", Part: "dump", Key: "/etc/passwd"}, denied)
	for _, name := range []string{"warden_board", "failure_get"} {
		reply := p.tool(name, `{"`+signalSecret+`":true}`)
		if !reply.isError || strings.Contains(reply.text, signalSecret) {
			t.Fatal("unsafe argument error")
		}
	}
	refuse(p, "warden_board", &v1.WardenBoardRequest{Request: "q2", Grant: "g1", Part: "argv"}, denied)
	foreign := rig.peerFor(t, "outside")
	refuse(foreign, "warden_board", &v1.WardenBoardRequest{Grant: "g1", Part: "argv"}, denied)
	refuse(foreign, "warden_board", &v1.WardenBoardRequest{Request: "wait-010", Part: "argv"}, denied)
	for _, id := range []string{"", "unknown", "unbound", "outside"} {
		refuse(rig.peerFor(t, id), "warden_board", &v1.WardenBoardRequest{Grant: "g1"}, denied)
	}
	refuse(foreign, "command_metrics", &v1.CommandMetricsRequest{Grant: "g1"}, denied)
	refuse(foreign, "run_estimates", &v1.RunEstimatesRequest{Grant: "g1", Scope: "project"}, denied)
	refuse(foreign, "machine_history", &v1.MachineHistoryRequest{Machine: "box", Grant: "g1"}, denied)
	refuse(foreign, "machine_now", &v1.MachineNowRequest{Machine: "box"}, denied)
	failure := new(v1.GetFailureRequest)
	link(t, out, "failure_get", failure)
	refuse(foreign, "failure_get", failure, denied)
	worker := rig.peerFor(t, "worker")
	detailCall(t, worker, "warden_board", &v1.WardenBoardRequest{}, out)
	if out.Page.Total != 0 {
		t.Fatal("foreign queue disclosed")
	}
	detailCall(t, worker, "warden_board", &v1.WardenBoardRequest{Grant: "g1"}, out)
	if out.Page.Total != 1 {
		t.Fatal("own work denied")
	}
	if err := rig.st.ApplyEngine(
		t.Context(),
		[]store.EngineOp{store.StepEnd{ID: "worker", End: "done", Status: "done"}},
		rig.cut.At,
	); err != nil {
		t.Fatal(err)
	}
	refuse(worker, "warden_board", &v1.WardenBoardRequest{Grant: "g1"}, denied)
	t.Log(
		"stale caller, selection, generation and guidance version; denied absent, unbound, unknown, ended and foreign callers",
	)
}
