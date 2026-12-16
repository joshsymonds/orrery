package enginehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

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
		VerifyReclaim: func(context.Context, ReviewedPlacement) error { return nil },
		Consume:       func(context.Context, ReviewedCommit) error { return nil },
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
}

func newOccurrenceFixture(t *testing.T) *occurrenceFixture {
	t.Helper()
	repo := stepGitTestRepo(t)
	reviewed := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	argv := []string{"/bin/sh", "check.sh"}
	candidate := stepGitTestCommit(t, repo, map[string]string{fleet.DeclarationPath: paperProfile, "paper.lock": "lock"})
	st := epicTestStore(t)
	gathererTestEpicIn(t, st, repo, reviewed)
	// The artifact is the profile's declared output, so the occurrence binds as the candidate's own captured run.
	created := time.Unix(1700000000, 0)
	if err := st.AddEvidenceRun(t.Context(), store.EvidenceRun{
		ID: "brief", Epic: gathererTestEpic, Item: "R1", Revision: candidate, Phase: evidence.PhaseRed,
		Source: evidence.SourceCaptured, State: store.RunWaiting,
		Spec:    evidence.Item{Capture: argv, Limit: 60, Artifacts: []string{"report"}, Conclusion: "the report says head"},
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
	}
}

// authority is the production work authority, with the reviewed ports supplied through the additive closure.
func (x *occurrenceFixture) authority(t *testing.T, ports func() ReviewedPorts) *workAuthority {
	t.Helper()
	factory := FleetWorkFactoryReviewed(ports, func(_ context.Context, name, repo string) (FleetOrigin, error) {
		if name != x.origin.Authority.Name || repo != x.repo {
			return FleetOrigin{}, ErrFleetRoute
		}
		return x.origin, nil
	})
	work, err := factory(t.Context(), x.installation(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return work.(*workAuthority)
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
	source, err := x.authority(t, nil).Resolve(t.Context(), inv)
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
			_, err := x.authority(t, ports).Resolve(ctx, x.invocation(&sel))
			if !errors.Is(err, ErrReviewedAuthority) || producer.reopens != 0 || producer.checkpoints != 0 {
				t.Fatalf("%s: err=%v reopens=%d checkpoints=%d", name, err, producer.reopens, producer.checkpoints)
			}
		}
	})

	t.Run("resolved-before-physical-insertion", func(t *testing.T) {
		sel := expected
		authorized, err := x.authority(t, producer.ports).Resolve(ctx, x.invocation(&sel))
		if err != nil || producer.reopens != 1 || producer.checkpoints != 0 || authorized.reviewed == nil ||
			!authorized.reviewed.authorized() || authorized.reviewed.Identity != expected.Identity {
			t.Fatalf("resolve: err=%v reopens=%d checkpoints=%d", err, producer.reopens, producer.checkpoints)
		}
		prov = authorized
	})

	t.Run("substituted-selector-refused", func(t *testing.T) {
		tampered := expected
		tampered.Identity.Environment = "another-environment"
		_, err := x.authority(t, producer.ports).Resolve(ctx, x.invocation(&tampered))
		if !errors.Is(err, ErrReviewedSubstitution) || producer.checkpoints != 0 {
			t.Fatalf("tampered selector: err=%v checkpoints=%d", err, producer.checkpoints)
		}
		// A producer that retains a stale selection passes Open, so the candidate's own observation must refuse it.
		stale := &occurrenceProducer{expected: expected, source: x.reviewed}
		stale.expected.Identity.Selection = "stale-selection"
		staleSel := stale.expected
		_, err = x.authority(t, stale.ports).Resolve(ctx, x.invocation(&staleSel))
		if !errors.Is(err, ErrReviewedSubstitution) || stale.reopens != 1 || stale.checkpoints != 0 {
			t.Fatalf("stale producer: err=%v reopens=%d", err, stale.reopens)
		}
	})

	t.Run("publication-carries-only-the-selector", func(t *testing.T) {
		work := x.authority(t, producer.ports)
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
		restarted, err := x.authority(t, producer.ports).verifyReviewed(ctx, x.published, history)
		if err != nil || producer.compares != compares+1 || producer.reopens != reopens+1 ||
			restarted.Inputs.RequestID != req.RequestId || !restarted.Arrived.Equal(x.run.Created) ||
			restarted.Inputs.Selection.CodeCommit != x.candidate || restarted.reviewed.Launch.Candidate != x.candidate ||
			restarted.reviewed.Identity.Reviewed != x.reviewed {
			t.Fatalf("restart: err=%v compares=%d reopens=%d", err, producer.compares-compares, producer.reopens-reopens)
		}
	})

	t.Run("restart-refuses-missing-or-conflicting-ownership", func(t *testing.T) {
		work := x.authority(t, producer.ports)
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
		if err := VerifyFleetOriginal(ctx, x.installation(), x.published, history); !errors.Is(err, ErrReviewedAuthority) {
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
	source, err := x.authority(t, nil).Resolve(ctx, withLedger)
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
	authorized, err := x.authority(t, producer.ports).Resolve(ctx, inv)
	if err != nil || authorized.reviewed == nil || authorized.reviewed.Identity.Request != ledger {
		t.Fatalf("reviewed resolution under the ledger request: err=%v", err)
	}

	bare := expected
	if _, err = x.authority(t, producer.ports).Resolve(ctx, x.invocation(&bare)); !errors.Is(err, ErrReviewedSubstitution) {
		t.Fatalf("reviewed selector without the ledger request: err=%v, want ErrReviewedSubstitution", err)
	}
}
