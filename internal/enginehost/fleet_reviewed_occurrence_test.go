package enginehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// occurrenceProducer is the synthetic proof producer. It reopens the expected reservation it holds, and it retains the one
// checkpoint it was asked to record. Each callback counts, so a test can show exactly which ones ran.
type occurrenceProducer struct {
	expected    ReviewedSelector
	source      string
	reopens     int
	checkpoints int
	compares    int
	retained    *ReviewedPlacement
}

func (p *occurrenceProducer) ports() ReviewedPorts {
	return ReviewedPorts{
		Reopen: func(context.Context, ReviewedSelector) (ReviewedReservation, error) {
			p.reopens++
			return ReviewedReservation{Selector: p.expected, Source: p.source}, nil
		},
		Compare: func(_ context.Context, _ ReviewedSelector, prior ReviewedPlacement) error {
			p.compares++
			if p.retained == nil || *p.retained != prior {
				return errWrongIdentity
			}
			return nil
		},
		Checkpoint: func(_ context.Context, grant ReviewedGrant) error {
			p.checkpoints++
			placement := grant.Placement
			p.retained = &placement
			return nil
		},
		VerifyReclaim: func(context.Context, ReviewedSelector, ReviewedPlacement) error { return nil },
		Bind: func(_ context.Context, c ReviewedCommit) error {
			_, err := reviewedBinding(c.Selector, c.Imported)
			return err
		},
		Consume: func(context.Context, ReviewedCommit) error { return nil },
	}
}

// occurrenceFixture is one real direct capture in a checkout. The reviewed source is the base commit and the candidate is
// the commit the evidence run was recorded against, so the two are distinct.
type occurrenceFixture struct {
	st        *store.Store
	host      hostexec.Host
	origin    FleetOrigin
	repo      string
	reviewed  string
	candidate string
	argv      []string
	run       store.EvidenceRun
	published []byte
	stateDir  string
	worktree  string
}

func newOccurrenceFixture(t *testing.T) *occurrenceFixture {
	t.Helper()
	repo := stepGitTestRepo(t)
	reviewed := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	argv := []string{"/bin/sh", "check.sh"}
	candidate := stepGitTestCommit(
		t,
		repo,
		map[string]string{fleet.DeclarationPath: paperProfile, "paper.lock": "lock"},
	)
	st := epicTestStore(t)
	gathererTestEpicIn(t, st, repo, reviewed)
	// The artifact is the profile's declared output, so the occurrence binds as the candidate's own captured run.
	created := time.Unix(1700000000, 0)
	if err := st.AddEvidenceRun(t.Context(), store.EvidenceRun{
		ID:       "brief",
		Epic:     gathererTestEpic,
		Item:     "R1",
		Revision: candidate,
		Phase:    evidence.PhaseRed,
		Source:   evidence.SourceCaptured,
		State:    store.RunWaiting,
		Spec: evidence.Item{
			Capture:    argv,
			Limit:      60,
			Artifacts:  []string{"report"},
			Conclusion: "the report says head",
		},
		Created: created,
	}); err != nil {
		t.Fatal(err)
	}
	run, err := st.EvidenceRun(t.Context(), "brief")
	if err != nil {
		t.Fatal(err)
	}
	x := &occurrenceFixture{
		st: st, host: hostexec.NewLocal(), repo: repo, reviewed: reviewed, candidate: candidate, argv: argv, run: run,
		stateDir: t.TempDir(),
	}
	x.origin = bindingOrigin(repo)
	x.origin.Publish = func(ctx context.Context, _ fleet.Binding, req *fleetv1.FleetRequest, original []byte) error {
		x.published = slices.Clone(original)
		return st.SaveFleetRequest(ctx, req)
	}
	return x
}

func (x *occurrenceFixture) installation() FleetInstallation {
	return FleetInstallation{
		Store: x.st, Controller: x.origin.Authority.Name, Hosts: hostexec.Map{x.origin.Authority.Name: x.host},
		StateDir: x.stateDir,
	}
}

// authority is the production work authority, with the reviewed ports supplied through the additive closure.
func (x *occurrenceFixture) authority(ctx context.Context, t *testing.T, ports func() ReviewedPorts) *workAuthority {
	t.Helper()
	factory := FleetWorkFactoryReviewed(ports, func(_ context.Context, name, repo string) (FleetOrigin, error) {
		if name != x.origin.Authority.Name || repo != x.repo {
			return FleetOrigin{}, ErrFleetRoute
		}
		return x.origin, nil
	})
	work, err := factory(ctx, x.installation(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return castTo[*workAuthority](t, work)
}

func (x *occurrenceFixture) invocation(sel *ReviewedSelector) FleetInvocation {
	return FleetInvocation{
		Kind: grants.KindCapture, ID: x.run.ID, Epic: x.run.Epic, Host: x.origin.Authority.Name,
		Workspace: x.repo, Repository: x.repo, Revision: x.candidate, Argv: x.argv, Launch: x.argv, Limit: time.Minute,
		Material: FleetMaterial{Files: slices.Clone(x.run.Spec.Artifacts)}, reviewed: sel,
	}
}

// produce is the producer's own record of the occurrence. Its proof-only facts are its literals. Its observed facts are the
// ones the candidate also observes, taken from resolving the same real occurrence without any reviewed authority.
func (x *occurrenceFixture) produce(t *testing.T) ReviewedSelector {
	t.Helper()
	inv := x.invocation(nil)
	source, err := x.authority(t.Context(), t, nil).Resolve(t.Context(), inv)
	if err != nil {
		t.Fatalf("ordinary resolution: %v", err)
	}
	observed, err := reviewedObserved(inv, source.Inputs, source.Arrived)
	if err != nil {
		t.Fatal(err)
	}
	id := observed.Identity
	id.Work, id.Generation = x.run.ID, 1
	id.Manifest = signalIdentity("manifest", "requested-declaration", "actual-declaration")
	id.Reviewed = x.reviewed
	return ReviewedSelector{Identity: id, Launch: observed.Launch}
}

// ownershipRecords is the board, ruling, lease and attempt the broker wrote for the request, the attempt last.
func (x *occurrenceFixture) ownershipRecords(requestID, attemptID, attemptGrant string) []*fleetv1.FleetRecord {
	machine := &fleetv1.FleetMachine{MachineId: "worker-1", Incarnation: "generation"}
	records := []*fleetv1.FleetRecord{
		{RecordId: "board-1", Body: &fleetv1.FleetRecord_Board{Board: &fleetv1.FleetBoard{
			Generation: 1, RequestIds: []string{requestID},
		}}},
		{RecordId: "ruling-1", Body: &fleetv1.FleetRecord_Ruling{Ruling: &fleetv1.FleetRuling{
			BoardId: "board-1", BoardGeneration: 1, Decision: fleetv1.FleetDecision_FLEET_DECISION_GRANT,
		}}},
		{RecordId: "lease-1", Body: &fleetv1.FleetRecord_Lease{Lease: &fleetv1.FleetLease{
			RulingId: "ruling-1", GrantId: "grant-1", HolderId: "holder-1", Machine: machine,
		}}},
		{RecordId: attemptID, Body: &fleetv1.FleetRecord_Attempt{Attempt: &fleetv1.FleetAttempt{
			LeaseId: "lease-1", GrantId: attemptGrant, HolderId: "holder-1", Machine: machine,
		}}},
	}
	for _, record := range records {
		record.RequestId, record.Recorded = requestID, timestamppb.New(x.run.Created)
	}
	return records
}

func TestFleetR9_ReviewedOccurrence(t *testing.T) {
	x := newOccurrenceFixture(t)
	ctx := t.Context()
	expected := x.produce(t)
	producer := &occurrenceProducer{expected: expected, source: x.reviewed}
	var (
		prov FleetProvenance
		req  *fleetv1.FleetRequest
	)

	t.Run("missing-authority-refused-before-any-callback", func(t *testing.T) {
		withoutConsume := producer.ports()
		withoutConsume.Consume = nil
		for name, ports := range map[string]func() ReviewedPorts{
			"zero":        nil,
			"no-consume":  func() ReviewedPorts { return withoutConsume },
			"zero-struct": func() ReviewedPorts { return ReviewedPorts{} },
		} {
			sel := expected
			_, err := x.authority(ctx, t, ports).Resolve(ctx, x.invocation(&sel))
			if !errors.Is(err, ErrReviewedAuthority) || producer.reopens != 0 || producer.checkpoints != 0 {
				t.Fatalf("%s: err=%v reopens=%d checkpoints=%d", name, err, producer.reopens, producer.checkpoints)
			}
		}
	})

	t.Run("resolved-before-physical-insertion", func(t *testing.T) {
		sel := expected
		authorized, err := x.authority(ctx, t, producer.ports).Resolve(ctx, x.invocation(&sel))
		if err != nil || producer.reopens != 1 || producer.checkpoints != 0 || authorized.reviewed == nil ||
			!authorized.reviewed.authorized() || authorized.reviewed.Identity != expected.Identity {
			t.Fatalf("resolve: err=%v reopens=%d checkpoints=%d", err, producer.reopens, producer.checkpoints)
		}
		prov = authorized
	})

	t.Run("substituted-selector-refused", func(t *testing.T) {
		tampered := expected
		tampered.Identity.Environment = "another-environment"
		_, err := x.authority(ctx, t, producer.ports).Resolve(ctx, x.invocation(&tampered))
		if !errors.Is(err, ErrReviewedSubstitution) || producer.checkpoints != 0 {
			t.Fatalf("tampered selector: err=%v checkpoints=%d", err, producer.checkpoints)
		}
		// A producer that retains a stale selection passes Open, so the candidate's own observation must refuse it.
		stale := &occurrenceProducer{expected: expected, source: x.reviewed}
		stale.expected.Identity.Selection = "stale-selection"
		staleSel := stale.expected
		_, err = x.authority(ctx, t, stale.ports).Resolve(ctx, x.invocation(&staleSel))
		if !errors.Is(err, ErrReviewedSubstitution) || stale.reopens != 1 || stale.checkpoints != 0 {
			t.Fatalf("stale producer: err=%v reopens=%d", err, stale.reopens)
		}
	})

	t.Run("publication-carries-only-the-selector", func(t *testing.T) {
		work := x.authority(ctx, t, producer.ports)
		binding, err := prov.Inputs.Evidence(x.run)
		if err != nil {
			t.Fatal(err)
		}
		req, err = work.Bind(ctx, binding)
		if err != nil {
			t.Fatal(err)
		}
		if err = prov.Publish(ctx, &binding, req); err != nil {
			t.Fatalf("publish: %v", err)
		}
		want, err := json.Marshal(expected)
		if err != nil || !bytes.Equal(x.published, want) || bytes.Contains(x.published, []byte(`"kind"`)) {
			t.Fatalf("published original %s, want %s: %v", x.published, want, err)
		}
	})

	t.Run("placement-checkpointed-before-start", func(t *testing.T) {
		placement := ReviewedPlacement{Generation: 1, Grant: "grant-1", Host: "worker-1", Attempt: "attempt-1"}
		if err := producer.ports().Record(ctx, *prov.reviewed, placement); err != nil {
			t.Fatalf("record placement: %v", err)
		}
		if producer.checkpoints != 1 || producer.retained == nil || *producer.retained != placement {
			t.Fatalf("checkpoints=%d retained=%v", producer.checkpoints, producer.retained)
		}
		if err := x.st.AppendFleetRecords(ctx, fleet.Append{
			RequestID: req.RequestId,
			Records:   x.ownershipRecords(req.RequestId, "attempt-1", "grant-1"),
		}); err != nil {
			t.Fatalf("append ownership: %v", err)
		}
	})

	t.Run("restart-compares-retained-placement", func(t *testing.T) {
		history, err := x.st.ReadFleetHistory(ctx, req.RequestId)
		if err != nil {
			t.Fatal(err)
		}
		compares, reopens := producer.compares, producer.reopens
		restarted, err := x.authority(ctx, t, producer.ports).verifyReviewed(ctx, x.published, history)
		if err != nil || producer.compares != compares+1 || producer.reopens != reopens+1 ||
			restarted.Inputs.RequestID != req.RequestId || !restarted.Arrived.Equal(x.run.Created) ||
			restarted.Inputs.Selection.CodeCommit != x.candidate || restarted.reviewed.Launch.Candidate != x.candidate ||
			restarted.reviewed.Identity.Reviewed != x.reviewed {
			t.Fatalf(
				"restart: err=%v compares=%d reopens=%d",
				err,
				producer.compares-compares,
				producer.reopens-reopens,
			)
		}
	})

	t.Run("restart-refuses-missing-or-conflicting-ownership", func(t *testing.T) {
		work := x.authority(ctx, t, producer.ports)
		compares := producer.compares
		records := func(attemptID, attemptGrant string) fleet.History {
			return fleet.History{
				Request: req,
				Records: x.ownershipRecords(req.RequestId, attemptID, attemptGrant),
			}
		}
		conflicting := records("attempt-1", "grant-2")
		if _, err := work.verifyReviewed(ctx, x.published, conflicting); !errors.Is(err, ErrReviewedSubstitution) {
			t.Fatalf("conflicting attempt: %v", err)
		}
		withoutAttempt := records("attempt-1", "grant-1").Records
		missing := fleet.History{Request: req, Records: withoutAttempt[:len(withoutAttempt)-1]}
		if _, err := work.verifyReviewed(ctx, x.published, missing); !errors.Is(err, ErrReviewedAuthority) {
			t.Fatalf("missing attempt: %v", err)
		}
		other := records("attempt-2", "grant-1")
		if _, err := work.verifyReviewed(ctx, x.published, other); !errors.Is(err, errWrongIdentity) ||
			producer.compares != compares+1 {
			t.Fatalf("retained checkpoint differs: %v compares=%d", err, producer.compares-compares)
		}
		history := fleet.History{Request: req, Records: records("attempt-1", "grant-1").Records}
		if err := VerifyFleetOriginal(
			ctx,
			x.installation(),
			x.published,
			history,
		); !errors.Is(
			err,
			ErrReviewedAuthority,
		) {
			t.Fatalf("zero ports must refuse reviewed original: %v", err)
		}
	})
}

// TestFleetR9_ReviewedLedgerRequest pins the request a reviewed occurrence observes to the durable proof ledger. The gate
// binds its Warden request, proof:"<work>":<generation>, from the reserved proof run, so the selector the producer retained
// must carry that request, never a hash of the invocation. An ordinary invocation without the ledger request is refused.
func TestFleetR9_ReviewedLedgerRequest(t *testing.T) {
	x := newOccurrenceFixture(t)
	ctx := t.Context()
	const ledger = `proof:"brief":1`

	withLedger := x.invocation(nil)
	withLedger.proofRequest = ledger
	source, err := x.authority(ctx, t, nil).Resolve(ctx, withLedger)
	if err != nil {
		t.Fatalf("ordinary resolution with the ledger request: %v", err)
	}
	if source.Inputs.RequestID != ledger {
		t.Fatalf("ordinary resolution bound request %q, want the ledger's %q", source.Inputs.RequestID, ledger)
	}
	observed, err := reviewedObserved(withLedger, source.Inputs, source.Arrived)
	if err != nil {
		t.Fatal(err)
	}
	id := observed.Identity
	id.Work, id.Generation = x.run.ID, 1
	id.Manifest = signalIdentity("manifest", "requested-declaration", "actual-declaration")
	id.Reviewed = x.reviewed
	expected := ReviewedSelector{Identity: id, Launch: observed.Launch}
	if expected.Identity.Request != ledger {
		t.Fatalf("selector request %q, want the ledger's %q", expected.Identity.Request, ledger)
	}
	producer := &occurrenceProducer{expected: expected, source: x.reviewed}

	sel := expected
	inv := x.invocation(&sel)
	inv.proofRequest = ledger
	authorized, err := x.authority(ctx, t, producer.ports).Resolve(ctx, inv)
	if err != nil || authorized.reviewed == nil || authorized.reviewed.Identity.Request != ledger {
		t.Fatalf("reviewed resolution under the ledger request: err=%v", err)
	}

	bare := expected
	if _, err = x.authority(ctx, t, producer.ports).
		Resolve(ctx, x.invocation(&bare)); !errors.Is(
		err,
		ErrReviewedSubstitution,
	) {
		t.Fatalf("reviewed selector without the ledger request: err=%v, want ErrReviewedSubstitution", err)
	}
}

// persistCapture stores one real associated capture through the public store API, in the worktree the capture service runs
// it in. The capture names the brief the fixture's evidence run is, so the Warden request carries it as an EVIDENCE_RUN key.
func (x *occurrenceFixture) persistCapture(t *testing.T) store.Capture {
	t.Helper()
	x.worktree = captureWorktreePath(filepath.Join(x.stateDir, reviewedCaptureWorktrees), x.repo, x.candidate)
	if err := os.MkdirAll(filepath.Dir(x.worktree), 0o755); err != nil {
		t.Fatal(err)
	}
	stepGitTestRun(t, x.repo, "worktree", "add", "--detach", x.worktree, x.candidate)
	if err := x.st.AddCapture(t.Context(), store.Capture{
		ID:         "capture-1",
		Epic:       gathererTestEpic,
		Repository: x.repo,
		Step:       "writer",
		Role:       captureRoleStep,
		Runner:     localRunnerName,
		Commit:     x.candidate,
		Argv:       x.argv,
		Briefs:     []string{"brief"},
		Files:      []string{"report"},
		Limit:      60,
		Created:    time.Unix(1700000100, 0),
	}); err != nil {
		t.Fatal(err)
	}
	row, err := x.st.Capture(t.Context(), "capture-1")
	if err != nil {
		t.Fatal(err)
	}
	return row
}

// captureInvocation is the ordinary invocation of the persisted capture, with the selector when it is reviewed.
func (x *occurrenceFixture) captureInvocation(row store.Capture, sel *ReviewedSelector) FleetInvocation {
	return FleetInvocation{
		Kind: grants.KindCapture, ID: row.ID, Epic: row.Epic, Step: row.Step, Runner: row.Runner,
		Host: x.origin.Authority.Name, Workspace: x.worktree, Repository: x.repo, Revision: row.Commit,
		Argv: row.Argv, Launch: row.Argv, Limit: time.Duration(row.Limit) * time.Second, Briefs: row.Briefs,
		Material: FleetMaterial{Files: slices.Clone(row.Files)}, reviewed: sel,
	}
}

// produceCapture is the producer's record of the capture occurrence, observed the same way as the candidate observes it.
func (x *occurrenceFixture) produceCapture(t *testing.T, row store.Capture) ReviewedSelector {
	t.Helper()
	inv := x.captureInvocation(row, nil)
	source, err := x.authority(t.Context(), t, nil).Resolve(t.Context(), inv)
	if err != nil {
		t.Fatalf("ordinary capture resolution: %v", err)
	}
	observed, err := reviewedObserved(inv, source.Inputs, source.Arrived)
	if err != nil {
		t.Fatal(err)
	}
	id := observed.Identity
	id.Work, id.Generation = x.run.ID, 1
	id.Manifest = signalIdentity("manifest", "requested-declaration", "actual-declaration")
	id.Reviewed = x.reviewed
	return ReviewedSelector{Identity: id, Launch: observed.Launch}
}

// TestFleetR9_ReviewedCaptureRestart reopens a reviewed real capture at restart. Its Warden request leads with the CAPTURE
// key and follows with one EVIDENCE_RUN key per brief. The rebuilt occurrence comes from the persisted capture, and the
// reopened proof must match the request, the capture, the briefs and the generation the producer recorded.
func TestFleetR9_ReviewedCaptureRestart(t *testing.T) {
	x := newOccurrenceFixture(t)
	ctx := t.Context()
	row := x.persistCapture(t)
	expected := x.produceCapture(t, row)
	producer := &occurrenceProducer{expected: expected, source: x.reviewed}

	sel := expected
	prov, err := x.authority(ctx, t, producer.ports).Resolve(ctx, x.captureInvocation(row, &sel))
	if err != nil || producer.reopens != 1 || producer.checkpoints != 0 || prov.reviewed == nil ||
		!prov.reviewed.authorized() {
		t.Fatalf("reviewed capture resolve: err=%v reopens=%d", err, producer.reopens)
	}
	binding, err := prov.Inputs.Capture(
		row,
		CaptureArgs{Commit: row.Commit, Argv: row.Argv, Briefs: row.Briefs, Files: row.Files},
	)
	if err != nil {
		t.Fatal(err)
	}
	req, err := x.authority(ctx, t, producer.ports).Bind(ctx, binding)
	if err != nil {
		t.Fatal(err)
	}
	if got := req.GetKeys(); len(got) != 2 || got[0].GetKind() != fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE ||
		got[0].GetWorkId() != row.ID || got[1].GetKind() != fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN ||
		got[1].GetWorkId() != "brief" {
		t.Fatalf("capture request keys: %v", got)
	}
	if err = prov.Publish(ctx, &binding, req); err != nil {
		t.Fatalf("publish: %v", err)
	}
	want, err := json.Marshal(expected)
	if err != nil || !bytes.Equal(x.published, want) {
		t.Fatalf("published original %s, want %s: %v", x.published, want, err)
	}
	placement := ReviewedPlacement{Generation: 1, Grant: "grant-1", Host: "worker-1", Attempt: "attempt-1"}
	if err = producer.ports().Record(ctx, *prov.reviewed, placement); err != nil {
		t.Fatalf("record placement: %v", err)
	}
	if err = x.st.SetCaptureGrant(ctx, row.ID, "grant-1", "holder-1", row.Created); err != nil {
		t.Fatal(err)
	}
	if err = x.st.AppendFleetRecords(ctx, fleet.Append{
		RequestID: req.RequestId,
		Records:   x.ownershipRecords(req.RequestId, "attempt-1", "grant-1"),
	}); err != nil {
		t.Fatalf("append ownership: %v", err)
	}
	history, err := x.st.ReadFleetHistory(ctx, req.RequestId)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("restart-reopens-the-capture-with-its-request", func(t *testing.T) {
		compares, reopens := producer.compares, producer.reopens
		restarted, err := x.authority(ctx, t, producer.ports).verifyReviewed(ctx, x.published, history)
		if err != nil || producer.compares != compares+1 || producer.reopens != reopens+1 ||
			restarted.Inputs.RequestID != req.RequestId || !restarted.Arrived.Equal(row.Created) ||
			restarted.Inputs.Selection.CodeCommit != row.Commit || restarted.reviewed.Launch.Candidate != row.Commit ||
			restarted.reviewed.Identity.Capture != row.ID || restarted.reviewed.Identity.Reviewed != x.reviewed {
			t.Fatalf(
				"restart: err=%v compares=%d reopens=%d",
				err,
				producer.compares-compares,
				producer.reopens-reopens,
			)
		}
	})

	t.Run("queue-revision-moves-without-moving-generation", func(t *testing.T) {
		// The broker's board generation advances and its ruling follows it. The occurrence's generation does not move.
		moved := x.ownershipRecords(req.RequestId, "attempt-1", "grant-1")
		moved[0].GetBoard().Generation = 2
		moved[1].GetRuling().BoardGeneration = 2
		restarted, err := x.authority(ctx, t, producer.ports).verifyReviewed(
			ctx, x.published, fleet.History{Request: req, Records: moved},
		)
		if err != nil || restarted.reviewed.Identity.Generation != 1 {
			t.Fatalf("queue revision moved: err=%v", err)
		}
	})

	t.Run("substitution-refused-before-any-callback", func(t *testing.T) {
		cases := map[string]func(fleet.History) fleet.History{
			"other-capture": func(h fleet.History) fleet.History {
				h.Request = proto.CloneOf(h.Request)
				h.Request.Keys[0].WorkId = "capture-2"
				return h
			},
			"other-brief": func(h fleet.History) fleet.History {
				h.Request = proto.CloneOf(h.Request)
				h.Request.Keys[1].WorkId = "another"
				return h
			},
			"missing-brief": func(h fleet.History) fleet.History {
				h.Request = proto.CloneOf(h.Request)
				h.Request.Keys = h.Request.Keys[:1]
				return h
			},
			"extra-brief": func(h fleet.History) fleet.History {
				h.Request = proto.CloneOf(h.Request)
				h.Request.Keys = append(h.Request.Keys, &fleetv1.FleetWorkKey{
					Repository: x.repo, Kind: fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN, WorkId: "brief",
				})
				return h
			},
			"other-request": func(h fleet.History) fleet.History {
				h.Request = proto.CloneOf(h.Request)
				h.Request.RequestId = "other-request"
				return h
			},
		}
		for name, change := range cases {
			reopens := producer.reopens
			_, err := x.authority(ctx, t, producer.ports).verifyReviewed(ctx, x.published, change(history))
			if !errors.Is(err, ErrReviewedSubstitution) || producer.reopens != reopens {
				t.Fatalf(
					"%s: err=%v reopens=%d, want ErrReviewedSubstitution with no reopen",
					name,
					err,
					producer.reopens-reopens,
				)
			}
		}
	})

	t.Run("substituted-generation-refused", func(t *testing.T) {
		var published ReviewedSelector
		if err := json.Unmarshal(x.published, &published); err != nil {
			t.Fatal(err)
		}
		published.Identity.Generation = 2
		data, err := json.Marshal(published)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = x.authority(ctx, t, producer.ports).
			verifyReviewed(ctx, data, history); !errors.Is(
			err,
			ErrReviewedSubstitution,
		) {
			t.Fatalf("generation 2 against durable generation 1: err=%v", err)
		}
	})

	t.Run("no-workspace-state-refused", func(t *testing.T) {
		work := x.authority(ctx, t, producer.ports)
		work.StateDir = ""
		if _, err := work.verifyReviewed(ctx, x.published, history); !errors.Is(err, ErrReviewedAuthority) {
			t.Fatalf("no state directory: err=%v", err)
		}
	})
}

// physicalReviewedFixture is a wrapped reviewed proof whose capture row is not stored yet, as a physical reservation is before
// placement. Its selector names the stable recipe the producer holds, and its occurrence is the producer's live rebuild.
func physicalReviewedFixture(
	t *testing.T,
	x *occurrenceFixture,
) (ReviewedSelector, FleetInvocation, *fleetv1.FleetRequest) {
	t.Helper()
	const requestID, captureID = "warden-physical-request", "physical-capture"
	recipe := reviewedRecipeLaunch(x.reviewed, []string{"env=reviewed"}, x.argv)
	sel := ReviewedSelector{
		Identity: ReviewedIdentity{
			Work: "physical-work", Generation: 1, Request: requestID, Capture: captureID,
			Manifest: "manifest", Selection: "selection", Arrival: x.run.Created.UTC().Format(time.RFC3339Nano),
			Reviewed: x.reviewed, Environment: "environment",
		},
		Launch: ReviewedLaunch{Candidate: x.candidate, Argv: slices.Clone(x.argv), Launch: recipe},
	}
	occurrence := FleetInvocation{
		Kind: grants.KindCapture, ID: captureID, Epic: x.run.Epic, Host: x.origin.Authority.Name,
		Repository: x.repo, Workspace: x.repo, Revision: x.candidate, Argv: x.argv, Launch: x.argv,
		Limit: time.Minute, Arrived: x.run.Created, Material: FleetMaterial{Files: []string{"report"}},
		proofRequest: requestID, proofWrapped: true, proofRecipe: recipe, proofLaunch: slices.Clone(x.argv),
	}
	req := &fleetv1.FleetRequest{
		RequestId: requestID,
		Keys: []*fleetv1.FleetWorkKey{{
			Kind: fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE, WorkId: captureID, Repository: x.repo,
		}},
	}
	return sel, occurrence, req
}

func TestFleetR9_ReviewedPhysicalWithoutStoredRow(t *testing.T) {
	x := newOccurrenceFixture(t)
	ctx := t.Context()
	sel, occurrence, req := physicalReviewedFixture(t, x)
	producer := &occurrenceProducer{expected: sel, source: x.reviewed}
	ports := producer.ports()
	reopen := ports.Reopen
	ports.Reopen = func(ctx context.Context, s ReviewedSelector) (ReviewedReservation, error) {
		reservation, err := reopen(ctx, s)
		reservation.occurrence = &occurrence
		return reservation, err
	}
	work := x.authority(ctx, t, func() ReviewedPorts { return ports })

	t.Run("wrapped-rebuilt-from-the-live-reservation", func(t *testing.T) {
		inv, err := work.reviewedInvocation(ctx, sel, req.GetKeys())
		if err != nil || producer.reopens != 1 {
			t.Fatalf(
				"physical reviewed original without a stored row: err=%v reopens=%d, want the live reservation reopened",
				err,
				producer.reopens,
			)
		}
		if inv.ID != occurrence.ID || inv.proofRecipe != occurrence.proofRecipe || !inv.proofWrapped ||
			!slices.Equal(inv.Launch, occurrence.Launch) {
			t.Fatalf("rebuilt occurrence %+v does not carry the live reservation's %+v", inv, occurrence)
		}
	})

	t.Run("wrapped-keys-that-name-another-capture-refused", func(t *testing.T) {
		other := slices.Clone(req.GetKeys())
		other[0] = &fleetv1.FleetWorkKey{
			Kind: fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE, WorkId: "another-capture", Repository: x.repo,
		}
		if _, err := work.reviewedInvocation(ctx, sel, other); !errors.Is(err, ErrReviewedSubstitution) {
			t.Fatalf("keys naming another capture: err=%v, want ErrReviewedSubstitution", err)
		}
	})

	t.Run("bare-without-stored-row-still-refused", func(t *testing.T) {
		bare := sel
		bare.Launch.Launch = bareLaunchIdentity(x.argv)
		before := producer.reopens
		_, err := work.reviewedInvocation(ctx, bare, req.GetKeys())
		if !errors.Is(err, ErrReviewedSubstitution) || producer.reopens != before {
			t.Fatalf("bare selector with no stored row: err=%v reopens=%d, want ErrReviewedSubstitution with no reopen",
				err, producer.reopens-before)
		}
	})
}

// prePlacementEnv is the reviewed command environment the pinned base names: an executable path and its variable.
// It returns a fresh slice on each call, so no test can alter the environment another reads.
func prePlacementEnv() []string {
	return []string{"/usr/bin/env", "PROJECT_RECIPE_ENV=reviewed"}
}

// prePlacementOccurrence is the live occurrence the producer rebuilds for a reserved proof before placement. No exchange
// directory exists yet, so it names the stable recipe and the approved argv, and carries no concrete envelope.
func prePlacementOccurrence(x *occurrenceFixture, requestID, captureID, recipe string) FleetInvocation {
	return FleetInvocation{
		Kind: grants.KindCapture, ID: captureID, Epic: x.run.Epic, Host: x.origin.Authority.Name,
		Repository: x.repo, Workspace: x.repo, Revision: x.candidate, Argv: x.argv, Launch: x.argv,
		Limit: time.Minute, Arrived: x.run.Created, Material: FleetMaterial{Files: []string{"report"}},
		proofRequest: requestID, proofWrapped: true, proofRecipe: recipe, proofMetadata: true,
	}
}

// prePlacementSelector is the selector the candidate observes of occ. Its inputs are resolved from the real occurrence without
// any reviewed authority, then the occurrence's own identity is observed, as produce observes a direct capture.
func prePlacementSelector(t *testing.T, x *occurrenceFixture, occ FleetInvocation) ReviewedSelector {
	t.Helper()
	source, err := x.authority(t.Context(), t, nil).Resolve(t.Context(), x.invocation(nil))
	if err != nil {
		t.Fatalf("ordinary resolution: %v", err)
	}
	observed, err := reviewedObserved(occ, source.Inputs, x.run.Created)
	if err != nil {
		t.Fatal(err)
	}
	id := observed.Identity
	id.Work, id.Generation = "preplacement-work", 1
	id.Manifest = signalIdentity("manifest", "requested-declaration", "actual-declaration")
	id.Reviewed = x.reviewed
	return ReviewedSelector{Identity: id, Launch: observed.Launch}
}

// verifyPrePlacement verifies the stored selector the way publication does: with the request's history and no owner. The
// producer reopens the reserved selector, and its live occurrence is occ.
func verifyPrePlacement(
	ctx context.Context,
	t *testing.T,
	x *occurrenceFixture,
	reserved, stored ReviewedSelector,
	occ FleetInvocation,
	req *fleetv1.FleetRequest,
) (FleetProvenance, error) {
	t.Helper()
	producer := &occurrenceProducer{expected: reserved, source: x.reviewed}
	ports := producer.ports()
	reopen := ports.Reopen
	ports.Reopen = func(ctx context.Context, s ReviewedSelector) (ReviewedReservation, error) {
		reservation, err := reopen(ctx, s)
		reservation.occurrence = &occ
		return reservation, err
	}
	work := x.authority(ctx, t, func() ReviewedPorts { return ports })
	data, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	return work.verifyReviewed(ctx, data, fleet.History{Request: req})
}

// TestFleetR9_ReservedMetadataReachesVerifiedPublication pins publication of a reserved proof before placement. No exchange
// directory or envelope exists yet, so publication verifies metadata only: the stable recipe, the exact keys and the approved
// argv of the reopened reservation. It reaches verified publication without launching anything. A recipe whose executable is
// missing or altered is refused as a substitution, and so is a stored selector that differs from its reservation.
func TestFleetR9_ReservedMetadataReachesVerifiedPublication(t *testing.T) {
	x := newOccurrenceFixture(t)
	ctx := t.Context()
	const requestID, captureID = "warden-preplacement-request", "preplacement-capture"
	occurrence := prePlacementOccurrence(
		x,
		requestID,
		captureID,
		reviewedRecipeLaunch(x.reviewed, prePlacementEnv(), x.argv),
	)
	sel := prePlacementSelector(t, x, occurrence)
	req := &fleetv1.FleetRequest{
		RequestId: requestID,
		Keys: []*fleetv1.FleetWorkKey{{
			Kind: fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE, WorkId: captureID, Repository: x.repo,
		}},
	}

	t.Run("reserved-metadata-reaches-verified-publication", func(t *testing.T) {
		prov, err := verifyPrePlacement(ctx, t, x, sel, sel, occurrence, req)
		if err != nil {
			t.Fatalf("publication of a reserved proof before placement: err=%v, want verified metadata", err)
		}
		if prov.reviewed == nil || !prov.reviewed.authorized() || prov.reviewed.Identity != sel.Identity {
			t.Fatalf("verified publication carries %+v, want the reopened reservation's selector", prov.reviewed)
		}
	})

	t.Run("missing-executable-refused", func(t *testing.T) {
		missing := sel
		missing.Launch.Launch = reviewedRecipeLaunch(x.reviewed, nil, x.argv)
		_, err := verifyPrePlacement(ctx, t, x, missing, missing, occurrence, req)
		if !errors.Is(err, ErrReviewedSubstitution) {
			t.Fatalf("reserved recipe with its executable missing: err=%v, want ErrReviewedSubstitution", err)
		}
	})

	t.Run("altered-executable-refused", func(t *testing.T) {
		altered := sel
		altered.Launch.Launch = reviewedRecipeLaunch(
			x.reviewed,
			slices.Concat([]string{"/tmp/evil"}, prePlacementEnv()[1:]),
			x.argv,
		)
		_, err := verifyPrePlacement(ctx, t, x, altered, altered, occurrence, req)
		if !errors.Is(err, ErrReviewedSubstitution) {
			t.Fatalf("reserved recipe with an altered executable: err=%v, want ErrReviewedSubstitution", err)
		}
	})

	t.Run("stored-selector-differs-from-reservation-refused", func(t *testing.T) {
		stored := sel
		stored.Launch.Launch = reviewedRecipeLaunch(
			x.reviewed,
			slices.Concat([]string{"/tmp/evil"}, prePlacementEnv()[1:]),
			x.argv,
		)
		_, err := verifyPrePlacement(ctx, t, x, sel, stored, occurrence, req)
		if !errors.Is(err, ErrReviewedSubstitution) {
			t.Fatalf("stored altered executable against the reserved one: err=%v, want ErrReviewedSubstitution", err)
		}
	})
}
