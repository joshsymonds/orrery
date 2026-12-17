package enginehost

import (
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const (
	r4Pass = fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED
	r4Stop = fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED
	r4Fail = fleetv1.FleetOutcome_FLEET_OUTCOME_FAILED
)

func r4Check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func r4Measured() *fleetv1.FleetReadings {
	return &fleetv1.FleetReadings{
		WallUsec:       proto.Int64(200),
		CpuUsec:        proto.Int64(300),
		DeviceIds:      []string{"private-device", "private-device", "another"},
		GpuUtilization: proto.Float64(.25),
		Actual:         &fleetv1.FleetDimensions{RamBytes: proto.Int64(900), VramBytes: proto.Int64(500)},
	}
}

func r4Course(t *testing.T, st *store.Store, kind grants.Kind, ref, grant string) *gateCourse {
	t.Helper()
	course := &gateCourse{
		req: grants.Request{Ref: ref, Kind: kind, Project: "paper", Command: []string{"/bin/tool"}},
		run: gateRun{Ledger: gateLedger{ledger: st, now: commandStartTime}},
	}
	r4Check(t, course.prepareSignals(t.Context(), grant))
	if course.run.signals == nil {
		t.Fatal("submission lost")
	}
	return course
}

func r4Record(t *testing.T, course *gateCourse) *fleetv1.FleetFeedback {
	t.Helper()
	ctx := t.Context()
	signals := course.run.signals
	exit := hostexec.Exit{
		Code:   0,
		Reason: hostexec.ReasonExited,
		Cost:   &holder.GateCost{CPUUsec: 9999, PeakBytes: 9999, Execution: r4Measured()},
	}
	result := gateExitResult(grants.Grant{ID: signals.key.GrantID}, gatePlan{started: commandStartTime()}, exit)
	_, err := course.end(ctx, result, nil)
	r4Check(t, err)
	key, pair, err := signals.ledger.LastAttempt(ctx, signals.request.RequestId)
	r4Check(t, err)
	if key != signals.key || pair.GetOutcome() != r4Pass || pair.GetActual().GetCpuCores() != 1.5 ||
		pair.Actual.GetRamBytes() != 900 ||
		pair.Actual.GetGpuCount() != 2 ||
		pair.Actual.GetVramBytes() != 500 ||
		pair.Readings.GetGpuUtilization() != .25 {
		t.Fatalf("execution lost: %v", pair)
	}
	t.Logf(
		"attempt %s grant %s CPU 300 usec / execution wall 200 usec; GPU utilization 0.25 distinct from count; %s",
		key.AttemptID,
		key.GrantID,
		fleet.PairText(pair),
	)
	return pair
}

func TestFleetR4_AttemptFeedback(t *testing.T) {
	ctx := t.Context()
	f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
	start := func(d *fleetv1.FleetDimensions) *v1.RunCommandResponse {
		request := connect.NewRequest(
			&v1.RunCommandRequest{Argv: []string{"/bin/tool"}, Limit: 5, Dir: f.dir, Estimate: d},
		)
		request.Header().Set(protocol.HeaderSession, commandStartStep)
		service := commandService{runs: f.runs}
		reply, err := service.RunCommand(ctx, request)
		r4Check(t, err)
		<-f.launched
		return reply.Msg
	}
	d := &fleetv1.FleetDimensions{
		CpuCores:  proto.Float64(2.5),
		RamBytes:  proto.Int64(500),
		GpuCount:  proto.Int64(0),
		VramBytes: proto.Int64(800),
	}
	cold := start(d)
	if len(cold.Prior) != 0 || cold.RequestId != "c1" {
		t.Fatal(cold)
	}
	course := r4Course(t, f.store, grants.KindCommand, cold.Id, "")
	if !proto.Equal(course.req.Submitted, d) || course.req.Provenance.Session != commandStartStep ||
		course.req.Provenance.Role != "implementer" ||
		course.req.Provenance.SizingSources["cpu_cores"] != "requester" {
		t.Fatalf("cold command provenance %v", course.req.Provenance)
	}
	held := grants.Grant{ID: "reused"}
	r4Check(t, course.run.signals.begin(ctx, held, commandStartTime()))
	_, ended, err := course.rule(
		ctx,
		gateStop{grant: held, record: &hostexec.Exit{Cost: &holder.GateCost{Execution: r4Measured()}}},
	)
	r4Check(t, err)
	if ended {
		t.Fatal("stop should requeue")
	}
	first, stopped, err := f.store.LastAttempt(ctx, cold.Id)
	r4Check(t, err)
	if stopped.GetOutcome() != r4Stop || stopped.Estimate != nil || stopped.Actual == nil {
		t.Fatal(stopped)
	}
	t.Log("cold command stopped and excluded from successful history", fleet.PairText(stopped))
	r4Check(t, course.run.signals.begin(ctx, held, commandStartTime()))
	second := course.run.signals.key
	if second.Ordinal != 2 || first.AttemptID == second.AttemptID {
		t.Fatal(second)
	}
	course = r4Course(t, f.store, grants.KindCommand, cold.Id, held.ID)
	if course.run.signals.key != second {
		t.Fatal("restart lost attempt")
	}
	pair := r4Record(t, course)
	service := commandService{runs: f.runs}
	result, err := service.ReadCommand(ctx, commandRead(cold.Id, commandStartStep, false))
	r4Check(t, err)
	attempts := result.Msg.GetAccounting().GetAttempts()
	if len(attempts) != 2 || attempts[0].AttemptId != first.AttemptID || attempts[1].AttemptId != second.AttemptID ||
		attempts[0].CompletedUs == nil || attempts[1].Outcome != pair.Outcome || attempts[0].Machine != "" {
		t.Fatalf("physical attempts after restart: %v", attempts)
	}
	want := &fleetv1.FleetDimensions{
		CpuCores:  proto.Float64(-1),
		RamBytes:  proto.Int64(400),
		GpuCount:  proto.Int64(2),
		VramBytes: proto.Int64(-300),
	}
	if !proto.Equal(pair.SignedError, want) || pair.ReadingsId != "" || pair.ResultId != "" {
		t.Fatal(pair)
	}
	r4Check(t, f.store.Complete(ctx, second, pair))
	conflict := proto.CloneOf(pair)
	conflict.Outcome = r4Fail
	if f.store.Complete(ctx, second, conflict) == nil {
		t.Fatal("overwrote completed attempt")
	}
	t.Log(
		"restart kept second ordinal on same grant; identical replay idempotent, conflicting replay refused, no synthetic R1 links",
	)
	r4Check(t, f.store.RecordCommandEnd(ctx, 1, store.CommandEnd{State: commandExited, Ended: commandStartTime()}))
	var replay *fleetv1.FleetFeedback
	r4Check(t, f.runs.Watch(ctx, cold.Id, CommandOffsets{}, func(event CommandEvent) error {
		if event.Ended != nil {
			replay = event.Ended.Feedback
		}
		return nil
	}))
	if !proto.Equal(replay.GetSignedError(), want) || len(replay.Readings.DeviceIds) > 0 {
		t.Fatal("unsafe or missing replay")
	}
	for i, estimate := range []*fleetv1.FleetDimensions{nil, {CpuCores: proto.Float64(0)}} {
		next := start(estimate)
		if len(next.Prior) != i+1 || !proto.Equal(next.Prior[i].SignedError, want) ||
			next.Prior[0].Provenance.Session != "" {
			t.Fatal(next)
		}
		after := r4Course(t, f.store, grants.KindCommand, next.Id, "")
		if !proto.Equal(after.req.Submitted, estimate) ||
			after.req.Provenance.SizingSources["cpu_cores"] != "history" ||
			after.req.Provenance.Sizing.GetCpuCores() != 1.5 {
			t.Fatal(after.req.Provenance)
		}
		r4Check(t, after.run.signals.begin(ctx, grants.Grant{ID: next.Id}, commandStartTime()))
		nextPair := r4Record(t, after)
		if estimate == nil && nextPair.SignedError != nil ||
			estimate != nil && (nextPair.SignedError.GetCpuCores() != 1.5 || nextPair.SignedError.RamBytes != nil) {
			t.Fatal(nextPair)
		}
		t.Log("next command: omitted vs partial zero preserved with corrected prior", fleet.PairText(next.Prior[i]))
	}
	r4AbandonedCheck(t, f.store)
	r4Capture(t)
	r4Profile(t)
	r4Journal(t, f.store)
}

func r4AbandonedCheck(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := t.Context()
	course := &gateCourse{
		req: grants.Request{Kind: grants.KindNodeCheck, Ref: "ref", Repository: "paper", Command: []string{"check"},
			Submitted: &fleetv1.FleetDimensions{CpuCores: proto.Float64(.5)}, Starting: grants.Requirement{Cores: 2}},
		run: gateRun{Gate: "check", Ledger: gateLedger{ledger: st, now: commandStartTime}},
	}
	r4Check(t, course.prepareSignals(ctx, ""))
	r4Check(t, course.run.signals.begin(ctx, grants.Grant{ID: "gone"}, commandStartTime()))
	r4Check(t, finishAbandoned(ctx, st, "check:ref", commandStartTime(), false))
	_, pair, err := st.LastAttempt(ctx, "check:ref")
	r4Check(t, err)
	if pair.GetOutcome() != fleetv1.FleetOutcome_FLEET_OUTCOME_LOST || pair.Actual != nil || pair.SignedError != nil ||
		pair.Submitted.GetCpuCores() != .5 ||
		pair.Provenance.Sizing.GetCpuCores() != 2 {
		t.Fatal(pair)
	}
	t.Log("node check lost at recovery, Starting 2 cores retained, no synthetic actuals", fleet.PairText(pair))
}

func r4Capture(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "capture.db")
	st := openTestStore(t, path)
	captureStore := captureTestStore{Store: st}
	briefs := captureTestSeed(t, captureStore, "paper", "base", 10)
	captureTestSession(t, captureStore, captureTestStep)
	captures := Captures{
		store: st,
		steps: captureTestSteps{captureTestStep: {ID: captureTestStep, Epic: captureTestEpic}},
	}
	row := store.Capture{
		ID:         "sample",
		Epic:       captureTestEpic,
		Repository: "paper",
		Step:       captureTestStep,
		Role:       captureRoleGatherer,
		Commit:     "base",
		Runner:     "local",
		Argv:       []string{"/bin/tool"},
		Briefs:     briefs,
		Created:    commandStartTime(),
	}
	var err error
	row.Signal, err = captures.captureSignal(ctx, row, &fleetv1.FleetDimensions{RamBytes: proto.Int64(1500)})
	r4Check(t, err)
	r4Check(t, st.AddCapture(ctx, row))
	course := r4Course(t, st, grants.KindCapture, row.ID, "")
	granted := proto.CloneOf(course.req.Provenance)
	granted.Sizing.CpuCores = proto.Float64(2)
	granted.SizingSources["cpu_cores"] = "history"
	r4Check(t, course.run.signals.begin(ctx, grants.Grant{ID: "held", Provenance: granted}, row.Created))
	reopened, err := store.Open(ctx, path, storetest.NoSync())
	r4Check(t, err)
	t.Cleanup(func() { r4Check(t, reopened.Close()) })
	course = r4Course(t, reopened, grants.KindCapture, row.ID, "held")
	pair := r4Record(t, course)
	if !proto.Equal(pair.Provenance, granted) || pair.SignedError.GetRamBytes() != -600 ||
		pair.SignedError.CpuCores != nil ||
		pair.Provenance.Role != captureRoleGatherer ||
		pair.Provenance.Session != captureTestStep {
		t.Fatal(pair)
	}
	r4Check(t, reopened.RecordCaptureEnd(ctx, row.ID, store.EvidenceCapture{At: row.Created}))
	block, err := CaptureWorkKind(
		reopened,
		t.TempDir(),
	).EndBlock(ctx, store.PendingWork{Work: row.ID, Session: row.Step})
	r4Check(t, err)
	if !strings.Contains(block, "-600 RAM bytes") || strings.Contains(block, "private-device") {
		t.Fatal(block)
	}
	next, err := captures.captureSignal(ctx, row, nil)
	r4Check(t, err)
	if len(next.Prior) != 1 || next.Prior[0].SignedError.GetRamBytes() != -600 ||
		next.Provenance.SizingSources["ram_bytes"] != "history" {
		t.Fatal(next)
	}
	t.Log(
		"reopened store: evidence gatherer capture_end overestimate -600 RAM bytes; next omitted submission learns from history",
	)
	row.ID = "under"
	under, err := captures.captureSignal(
		ctx,
		row,
		&fleetv1.FleetDimensions{RamBytes: proto.Int64(500), GpuCount: proto.Int64(0)},
	)
	r4Check(t, err)
	r4Check(t, st.Submit(ctx, under))
	retry := r4Course(t, st, grants.KindCapture, row.ID, "")
	r4Check(t, retry.run.signals.begin(ctx, grants.Grant{ID: "second"}, row.Created))
	partial := &fleetv1.FleetReadings{
		Actual:         &fleetv1.FleetDimensions{RamBytes: proto.Int64(900)},
		GpuUtilization: proto.Float64(.75),
		CpuUsec:        proto.Int64(300),
	}
	r4Check(t, retry.run.signals.finish(ctx, partial, r4Pass, row.Created))
	_, corrected, err := st.LastAttempt(ctx, under.RequestId)
	r4Check(t, err)
	if corrected.GetSignedError().GetRamBytes() != 400 || corrected.Actual.CpuCores != nil ||
		corrected.Actual.GpuCount != nil ||
		corrected.SignedError.GpuCount != nil ||
		corrected.Provenance.Sizing.GetRamBytes() != 900 {
		t.Fatal(corrected)
	}
	t.Log(
		"capture underestimate; missing wall time and GPU count remain unknown despite utilization",
		fleet.PairText(corrected),
	)
}

func r4Profile(t *testing.T) {
	t.Helper()
	request := &fleetv1.FleetRequest{
		Submitted:  &fleetv1.FleetDimensions{CpuCores: proto.Float64(0)},
		Provenance: new(fleetv1.FleetProvenance),
		Estimate:   &fleetv1.FleetDimensions{RamBytes: proto.Int64(99)},
		Minimum:    &fleetv1.FleetDimensions{CpuCores: proto.Float64(2)},
	}
	fleet.Size(request)
	p := request.Provenance
	if p.Sizing.GetCpuCores() != 2 || p.SizingSources["cpu_cores"] != "minimum" || p.Sizing.GetRamBytes() != 99 ||
		p.SizingSources["ram_bytes"] != "profile" {
		t.Fatal(p)
	}
	input := FleetInputs{Submitted: request.Submitted}
	_, err := input.Gate(
		"gate",
		commandStartTime(),
		store.EpicGate{Name: "check", Argv: []string{"/bin/test"}, Limit: 10, GPU: 1.5},
	)
	if err == nil || !strings.Contains(err.Error(), "GPU count") {
		t.Fatalf("hard device floor lost: %v", err)
	}
	t.Logf("hard constraint refusal: %v despite zero hint; profile RAM 99 bytes, CPU minimum 2 cores retained", err)
}

func TestFleetR4_EstimatePages(t *testing.T) {
	ctx := t.Context()
	st := openTestStore(t, filepath.Join(t.TempDir(), "pages.db"))
	now := commandStartTime()
	captureTestSeed(t, captureTestStore{Store: st}, "paper", "base")
	for _, session := range []string{"writer", "gatherer"} {
		r4Check(
			t,
			st.ApplyEngine(
				ctx,
				[]store.EngineOp{store.StepAdd{ID: session, Agent: session, Prompt: "do it", Epic: captureTestEpic}},
				now,
			),
		)
	}
	add := func(id, session, project, env string, outcome fleetv1.FleetOutcome) {
		request := signalSubmission(
			session,
			session,
			project,
			env,
			[]string{"/bin/tool"},
			now,
			&fleetv1.FleetDimensions{CpuCores: proto.Float64(1)},
		)
		request.RequestId = id
		fleet.Size(request)
		r4Check(t, st.Submit(ctx, request))
		signals := gateSignals{request: request, ledger: st}
		r4Check(t, signals.begin(ctx, grants.Grant{ID: "g" + id}, now))
		r4Check(t, signals.finish(ctx, r4Measured(), outcome, now))
	}
	add("a", "writer", "paper", "linux", r4Pass)
	add("b", "writer", "paper", "linux", r4Stop)
	add("c", "writer", "paper", "linux", r4Fail)
	add("d", "gatherer", "paper", "linux", r4Pass)
	add("e", "gatherer", "paper", "other", r4Pass)
	add("foreign", "stranger", "elsewhere", "linux", r4Pass)
	service := machineService{reader: &MachineReads{}, signals: EstimateAccess(st, commandStartTime)}
	read := func(session string, q *v1.RunEstimatesRequest, code connect.Code) *v1.RunEstimatesResponse {
		req := connect.NewRequest(q)
		req.Header().Set(protocol.HeaderSession, session)
		answer, err := service.RunEstimates(ctx, req)
		if code != 0 {
			if connect.CodeOf(err) != code || answer != nil {
				t.Fatalf("expected %v refusal: %v %v", code, answer, err)
			}
			return nil
		}
		r4Check(t, err)
		return answer.Msg
	}
	q := &v1.RunEstimatesRequest{Scope: "self", Page: &v1.SignalPage{Limit: 2}}
	first := read("writer", q, 0)
	if first.Page.Total != 3 || first.Page.Omitted != 1 || len(first.Attempts) != 2 ||
		first.Attempts[0].Outcome != r4Fail ||
		first.Attempts[1].Outcome != r4Stop {
		t.Fatal(first)
	}
	t.Log("self page 1 total 3: failed, interrupted; excluded other requester and foreign project")
	add("z", "writer", "paper", "linux", r4Pass)
	q.Page.Snapshot, q.Page.Cursor = first.Page.Snapshot, first.Page.NextCursor
	read("gatherer", q, connect.CodeFailedPrecondition)
	q.Grant = "ga"
	read("writer", q, connect.CodeFailedPrecondition)
	q.Grant = ""
	second := read("writer", q, 0)
	if len(second.Attempts) != 1 || second.Attempts[0].RequestId != "a" || second.Page.NextCursor != "" ||
		second.Attempts[0].SignedError.GetCpuCores() != .5 {
		t.Fatal(second)
	}
	t.Log(
		"stable self page 2 after insertion: a only; changed caller and selector refused",
		fleet.PairText(second.Attempts[0]),
	)
	q = &v1.RunEstimatesRequest{
		Scope:       "project",
		Project:     "paper",
		Environment: "linux",
		Workload:    signalIdentity("/bin/tool"),
	}
	project := read("gatherer", q, 0)
	if project.Page.Total != 5 || strings.Contains(project.String(), "private-device") {
		t.Fatal(project)
	}
	for _, pair := range project.Attempts {
		if pair.Provenance.Session != "" || pair.Provenance.Role != "" || pair.GrantId != "" || pair.RequestId != "" ||
			pair.Provenance.Environment != "linux" {
			t.Fatal(pair)
		}
	}
	prior, err := st.PriorEstimates(ctx, project.Attempts[0].Provenance)
	r4Check(t, err)
	if len(prior) != 2 || prior[0].Outcome != r4Pass || prior[1].Outcome != r4Pass {
		t.Fatal(prior)
	}
	read("", q, connect.CodePermissionDenied)
	read("unknown", q, connect.CodePermissionDenied)
	q.Project = "elsewhere"
	read("writer", q, connect.CodePermissionDenied)
	q.Project = "paper"
	q.Environment = ""
	read("writer", q, connect.CodePermissionDenied)
	t.Log(
		"project comparison: 5 attempts across writer and gatherer, requester/device IDs redacted; 2 successful priors; foreign, anonymous, incomplete and incomparable excluded",
	)
}

// Bind the actual gate profile, then append a journal chain. The indexed
// feedback must use the linked sample and result, not an unverified summary.
func r4Journal(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := t.Context()
	repo := stepGitTestRepo(t)
	commit := stepGitTestCommit(
		t,
		repo,
		map[string]string{fleet.DeclarationPath: paperProfile, "paper.lock": "pinned", "check.sh": "true"},
	)
	input := FleetInputs{
		Selection: fleet.Selection{Repository: repo, CommonDir: filepath.Join(repo, ".git"), CodeCommit: commit},
		RequestID: "journal",
		Origin:    &fleetv1.FleetMachine{MachineId: "origin", Incarnation: "boot"},
		Runner: paperComponent(
			"runner",
		),
		Capabilities: paperComponent("capabilities"),
		Policy:       paperComponent("policy"),
		Submitted:    &fleetv1.FleetDimensions{RamBytes: proto.Int64(0)},
		Provenance: &fleetv1.FleetProvenance{
			Project:     "paper",
			Role:        "check",
			Workload:    "check",
			Environment: "pinned",
		},
	}
	binding, err := input.Gate(
		"run",
		commandStartTime(),
		store.EpicGate{Name: "check", Argv: []string{"/bin/sh", "check.sh"}, Limit: 10},
	)
	r4Check(t, err)
	request := bindPaper(t, binding)
	p := request.Provenance
	if p.Sizing.GetCpuCores() != 1.25 || p.SizingSources["cpu_cores"] != "profile" || p.Sizing.GetRamBytes() != 4096 ||
		p.SizingSources["ram_bytes"] != "minimum" {
		t.Fatal(p)
	}
	r4Check(t, st.SaveFleetRequest(ctx, request))
	batch := r4JournalEntries(request)
	r4Check(t, st.AppendFleetRecords(ctx, batch))
	key, pair, err := st.LastAttempt(ctx, request.RequestId)
	r4Check(t, err)
	if key.GrantID != "grant" || pair.GetReadingsId() != "sample" || pair.ResultId != "result" ||
		pair.SignedError.GetRamBytes() != 900 ||
		pair.Outcome != r4Pass ||
		!proto.Equal(pair.Provenance, p) {
		t.Fatal(key, pair)
	}
	t.Log(
		"journal gate: linked attempt, grant, readings, result and feedback; profile CPU 1.25, minimum RAM 4096;",
		fleet.PairText(pair),
	)
}

func r4JournalEntries(request *fleetv1.FleetRequest) fleet.Append {
	machine := request.Origin
	measured := r4Measured()
	measured.AttemptId, measured.Machine = "attempt", machine
	board := &fleetv1.FleetBoard{Generation: 1, RequestIds: []string{request.RequestId}}
	ruling := &fleetv1.FleetRuling{
		BoardId:         "board",
		BoardGeneration: 1,
		Decision:        fleetv1.FleetDecision_FLEET_DECISION_GRANT,
	}
	lease := &fleetv1.FleetLease{RulingId: "ruling", HolderId: "worker", GrantId: "grant", Machine: machine}
	attempt := &fleetv1.FleetAttempt{LeaseId: "lease", HolderId: "worker", GrantId: "grant", Machine: machine}
	result := &fleetv1.FleetResult{AttemptId: "attempt", LeaseId: "lease", Machine: machine, Outcome: r4Pass}
	link := &fleetv1.FleetFeedback{AttemptId: "attempt", ReadingsId: "sample", ResultId: "result"}
	entries := []*fleetv1.FleetRecord{
		{RecordId: "board", Body: &fleetv1.FleetRecord_Board{Board: board}},
		{RecordId: "ruling", Body: &fleetv1.FleetRecord_Ruling{Ruling: ruling}},
		{RecordId: "lease", Body: &fleetv1.FleetRecord_Lease{Lease: lease}},
		{RecordId: "attempt", Body: &fleetv1.FleetRecord_Attempt{Attempt: attempt}},
		{RecordId: "sample", Body: &fleetv1.FleetRecord_Readings{Readings: measured}},
		{RecordId: "result", Body: &fleetv1.FleetRecord_Result{Result: result}},
		{RecordId: "feedback", Body: &fleetv1.FleetRecord_Feedback{Feedback: link}},
	}
	for _, record := range entries {
		record.RequestId, record.Recorded = request.RequestId, timestamppb.New(commandStartTime())
	}
	return fleet.Append{RequestID: request.RequestId, Records: entries}
}

func TestReviewedCommandJournal(t *testing.T) {
	ctx := t.Context()
	f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
	submit := func(id, dir, revision, base, recipe string) *gateCourse {
		t.Helper()
		exchange := &projectExchange{}
		exchange.recipe.ID = recipe
		exchange.req.Pin.Base = base
		exchange.req.DeclarationSHA256 = "declaration"
		check := &physicalCheck{exchangeDir: dir}
		check.spec.exchange = exchange
		argv := append(recipePrefix(dir), "/bin/tool", recipe, "private-argument")
		course := &gateCourse{
			req: grants.Request{Kind: grants.KindCapture, Project: "paper", Ref: id, Command: argv},
			run: gateRun{
				Ledger: gateLedger{ledger: f.store, now: commandStartTime},
				work:   managedWork{proof: check},
				Run:    store.ProcessRun{Revision: revision},
			},
		}
		r4Check(t, course.prepareSignals(ctx, ""))
		if course.req.Command[4] != dir {
			t.Fatal("changed launch directory")
		}
		return course
	}
	first := submit("one", "/tmp/proof-run-1", "a", "base", "go-whole")
	r4Check(t, first.run.signals.begin(ctx, grants.Grant{ID: "grant-one"}, commandStartTime()))
	r4Record(t, first)
	next := submit("two", "/tmp/proof-run-2", "b", "base", "go-whole")
	saved, err := f.store.SignalRequest(ctx, next.req.SignalID)
	r4Check(t, err)
	if first.req.SignalID == next.req.SignalID || len(saved.Prior) != 1 ||
		saved.Provenance.Sizing.GetCpuCores() != 1.5 ||
		!strings.Contains(saved.Provenance.Workload, "go-whole") ||
		strings.Contains(saved.Provenance.Workload, "private-argument") {
		t.Errorf("missing isolated recipe cost history: %v", saved)
	}
	for _, other := range []*gateCourse{submit("three", "/tmp/3", "b", "base", "go-selected"), submit("four", "/tmp/4", "b", "other", "go-whole")} {
		if len(other.req.Prior) > 0 {
			t.Fatal("different recipe or reporter inherited cost")
		}
	}
}

func TestWardenCommandJournal(t *testing.T) {
	cut := &grants.SignalSnapshot{
		Machines: []grants.FleetBoardMachine{{Name: "worker"}},
		Samples: map[string]*fleetv1.FleetSample{
			"worker": {Io: &fleetv1.FleetPressure{SomeAvg10: proto.Float64(2), SomeAvg60: proto.Float64(44)}},
		},
		Running:  []grants.BoardRun{{Grant: "g", Machine: "worker"}},
		Attempts: map[string]fleet.AttemptKey{"g": {RequestID: "r"}},
		Requests: map[string]*fleetv1.FleetRequest{
			"r": {
				Provenance: &fleetv1.FleetProvenance{Workload: "recipe/whole/abc"},
				Argv: []string{
					"bash",
					"sensitive-arg",
				},
				Prior: []*fleetv1.FleetFeedback{{Outcome: r4Pass, Readings: r4Measured()}},
			},
		},
	}
	var start StepStart
	err := memberStep(
		&start,
		FleetWardenPromptInput{
			Preview: judgeCut(t.Context(), cut, "", "", nil),
			Members: []grants.MemberOffer{{Token: "offer"}},
		},
	)
	r4Check(t, err)
	for _, want := range []string{"recipe/whole", "wall_us=200", "cpu_us=300", "some60", "io=44"} {
		if !strings.Contains(start.Prompt, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(start.Prompt, "sensitive-arg") {
		t.Error("leaked raw argument")
	}
}
