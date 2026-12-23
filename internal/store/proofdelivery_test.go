package store

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func combinationMeasurement(
	t *testing.T,
	f traceFixture,
	previous int64,
	peer string,
	exit int32,
	replace string,
) int64 {
	t.Helper()
	return sourceMeasurement(t, f, previous, peer, "", exit, replace)
}

func sourceMeasurement(
	t *testing.T,
	f traceFixture,
	previous int64,
	peer, digest string,
	exit int32,
	replace string,
) int64 {
	t.Helper()
	manifest := f.definitions(t)[1]
	m := manifest.GetManifest()
	m.Coverage = &v1.ProofRecord_Coverage{Members: []string{"open", "close"}}
	if peer != "" || digest != "" {
		name := graphFirstID
		if f.scope.Change == name {
			name = graphSecondID
		}
		m.Sources = []*v1.ProofRecord_Input{
			{Name: name, Identity: peer, Sha256: digest, Provenance: "checked out producer", State: traceOK},
		}
	}
	records := f.captureReport(t, "", f.primary, []byte("joined report"), exit)
	obs := records[1]
	obs.State = traceOK
	obs.GetObservation().Members[1].State = traceOK
	if exit != 0 {
		obs.State = v1.ProofRecord_OUTCOME_FAILED
	}
	if replace != "" {
		obs.SupersedesIds = []string{replace}
	}
	if f.scope.Change == graphFirstID {
		other := proto.CloneOf(f.primary)
		other.Requirement = "R3"
		other.ConsumerId = "producer"
		records[0].GetAttempt().Consumers = append(records[0].GetAttempt().Consumers, other)
	}
	return f.append(t, f.submission(f.prefix, previous, manifest, records[0], obs)).Sequence
}

func TestProofDeliveryCombination(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a, b := traceStore(t)
	s := a.store
	proofExec(t, s, "INSERT INTO epic_task_requirements VALUES ($1,1,2,'R3')", graphFirstID)
	combinationMeasurement(t, a, 0, "", 0, "")
	previous := combinationMeasurement(t, b, 0, "", 0, "")
	for _, id := range []string{graphFirstID, graphSecondID} {
		if err := s.EndEpic(ctx, id, phaseDone, "shipped", nil, runEndedAt()); err != nil {
			t.Fatal(err)
		}
	}
	read := func() *v1.DeliveryRecord { return getGraph(t, s, &v1.DeliveryGetRequest{Contract: graphContractID}) }
	current := read()
	joined := &v1.DeliveryVerdict{
		Requirement: "R1",
		Verdict:     "holds",
		Reason:      "Reads the producer",
		Runs:        []string{"aobs", "bobs"},
	}
	req := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  1,
		Plan:     1,
		Action:   "judge",
		Snapshot: current.Snapshot,
		Reason:   "Inspect the combination",
		Verdicts: []*v1.DeliveryVerdict{
			{Requirement: "R3", Verdict: "holds", Reason: "Interface works", Runs: []string{"aobs"}}, joined,
		},
	}
	judge := func(session string) (*v1.DeliveryRecord, error) {
		return s.DecideDelivery(ctx, req, "judge", session, runEndedAt(), nil, emptyDeliveryStage)
	}
	if _, err := judge("writer"); err == nil {
		t.Fatal("local observations fulfilled a joint claim")
	}
	b.primary = b.extra
	b.primary.Scope = b.scope
	b.scope.DeliverySnapshot = current.Snapshot
	b.prefix = "unrelated"
	previous = b.append(t, b.submission("index", previous, b.definitions(t)[1])).Sequence
	if read().Snapshot != current.Snapshot {
		t.Fatal("unrelated manifest changed the decision")
	}
	b.prefix = "broken"
	previous = combinationMeasurement(t, b, previous, a.scope.Candidate, 1, "")
	joined.Runs = []string{"brokenobs"}
	joined.Verdict = "fails"
	if _, err := judge("writer"); !errors.Is(err, ErrContractVersion) {
		t.Fatalf("stale evidence: %v", err)
	}
	req.Snapshot = read().Snapshot
	joined.Verdict = "holds"
	joined.Runs = []string{"brokenobs", "aobs"}
	if _, err := judge("writer"); err == nil {
		t.Fatal("credited failed interaction")
	}
	joined.Verdict = "fails"
	joined.Reason = "Consumer could not read the producer"
	failed, err := judge("writer")
	if err != nil || failed.State != deliveryNeedsWork {
		t.Fatalf("failed interaction: %v %v", failed, err)
	}
	b.prefix = "fixed"
	proofExec(t, s, "UPDATE epics SET stored_base='corrected' WHERE id=$1", graphSecondID)
	proofExec(t, s, "UPDATE epic_tasks SET revision='corrected' WHERE epic=$1", graphSecondID)
	b.scope.Candidate = "corrected"
	b.primary.Scope = b.scope
	b.scope.DeliverySnapshot = read().Snapshot
	combinationMeasurement(t, b, previous, a.scope.Candidate, 0, "brokenobs")
	requireDirectorWake(t, s, "writer", "proof_get")
	fresh := read()
	if fresh.State != PhaseVerifying || fresh.Snapshot == failed.Snapshot {
		t.Fatalf("correction did not reopen: %v", fresh)
	}
	req.Snapshot = fresh.Snapshot
	joined.Verdict = "holds"
	joined.Reason = "Consumer reads the corrected producer"
	joined.Runs = []string{"fixedobs"}
	if _, err = judge("writer"); err == nil {
		t.Fatal("missing contributor accepted")
	}
	joined.Runs = append(joined.Runs, "aobs")
	proofExec(t, s, "UPDATE epics SET stored_base='changed' WHERE id=$1", graphFirstID)
	if _, err = judge("writer"); !errors.Is(err, ErrContractVersion) {
		t.Fatalf("stale vector: %v", err)
	}
	proofExec(t, s, "UPDATE epics SET stored_base=$1 WHERE id=$2", a.scope.Candidate, graphFirstID)
	addDesignSession(t, s, "next")
	if err = s.ContinueDesign(ctx, graphDesignID, "next", runEndedAt()); err != nil {
		t.Fatal(err)
	}
	if _, err = judge("writer"); err == nil {
		t.Fatal("former Director judged")
	}
	got, err := judge("next")
	if err != nil || got.State != deliveryFulfilled {
		t.Fatalf("corrected interaction: %v %v", got, err)
	}
	historical := getGraph(t, s, &v1.DeliveryGetRequest{Contract: graphContractID, Snapshot: failed.Snapshot})
	if !proto.Equal(failed, historical) {
		t.Fatalf("changed history: %v", historical)
	}
	for _, claim := range got.Requirements {
		if claim.Id == "R1" && findDeliveryProof(t, claim, "brokenobs").Applicable {
			t.Fatal("superseded failure retained credit")
		}
	}
}

func TestProofDeliveryAfterRelease(t *testing.T) {
	t.Parallel()
	s := proofFixture(t)
	d := proofRecord()
	prior := readProofs(t, s, d)
	run := ReleaseRun{
		Part:     ReleasePartAfterRelease,
		Step:     "R1",
		Attempt:  1,
		Head:     "shipped",
		Position: 1,
		Reason:   "Deployed client failed",
		Evidence: "after-run",
		At:       runEndedAt(),
	}
	if err := s.RecordRelease(t.Context(), d.Plan.Changes[0].Id, run); err != nil {
		t.Fatal(err)
	}
	failed := readProofs(t, s, d)
	if failed.Snapshot == prior.Snapshot {
		t.Fatal("ignored after-release failure")
	}
	if err := judgeProof(t.Context(), s, proofDecision(failed), failed); err == nil {
		t.Fatal("credited local passes over failed release")
	}
	run.Attempt++
	run.Passed = true
	run.Evidence = "after-repair"
	run.Reason = "Deployed client can read"
	if err := s.RecordRelease(t.Context(), d.Plan.Changes[0].Id, run); err != nil {
		t.Fatal(err)
	}
	fixed := readProofs(t, s, d)
	old := findDeliveryProof(t, fixed.Requirements[0], "afterrelease:example/one:1:1")
	if old.Applicable || old.InapplicableReason == "" || old.Specification != "after-run" {
		t.Fatalf("lost superseded failure: %v", old)
	}
	if err := judgeProof(t.Context(), s, proofDecision(fixed), fixed); err != nil {
		t.Fatal(err)
	}
}

func TestProofDeliveryAssertionAndDisposition(t *testing.T) {
	t.Parallel()
	a, b := traceStore(t)
	records := b.definitions(t)
	m := records[1].GetManifest()
	m.Coverage = &v1.ProofRecord_Coverage{Members: []string{"open"}}
	m.Sources = []*v1.ProofRecord_Input{
		{Name: graphFirstID, Identity: a.scope.Candidate, State: traceOK, Provenance: "resolved producer"},
	}
	measured := b.physical(t, "", b.primary)
	measured[1].State = traceOK
	measured[1].GetObservation().Members = measured[1].GetObservation().Members[:1]
	records = append(records, measured...)
	records = append(records, b.review(b.primary, "bobs", v1.ProofRecord_OUTCOME_FAILED)...)
	req, decision := b.node("select"), b.node("exclude")
	req.RequestId, decision.RequestId = req.Id, req.Id
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver: b.extra,
			Operation: &v1.ProofRecord_Request_Selection{
				Selection: &v1.ProofRecord_Selection{ObligationIds: []string{"bwrite"}},
			},
		},
	}
	exclusion := &v1.ProofRecord_Disposition{
		ObligationId: "bwrite",
		State:        v1.ProofRecord_OUTCOME_NOT_APPLICABLE,
		Reason:       "Read-only receiver",
	}
	decision.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: req.Id,
			Operation: &v1.ProofRecord_Decision_Selection{
				Selection: &v1.ProofRecord_SelectionDecision{Dispositions: []*v1.ProofRecord_Disposition{exclusion}},
			},
		},
	}
	b.append(t, b.submission("review", 0, append(records, req, decision)...))
	for _, id := range []string{graphFirstID, graphSecondID} {
		if err := a.store.EndEpic(t.Context(), id, phaseDone, "delivered", nil, runEndedAt()); err != nil {
			t.Fatal(err)
		}
	}
	claim := getGraph(t, a.store, &v1.DeliveryGetRequest{Contract: graphContractID, Requirement: "R1"}).Requirements[0]
	if p := findDeliveryProof(t, claim, "bobs"); p.Verdict != "fails" || p.Phase != jointObservation {
		t.Fatalf("lost assertion failure: %v", p)
	}
	if p := findDeliveryProof(
		t,
		claim,
		decision.Id,
	); p.Applicable || p.Reason != exclusion.Reason ||
		p.Specification != exclusion.ObligationId {
		t.Fatalf("regression exclusion: %v", p)
	}

	query := &v1.ProofsGetRequest{
		Version:     1,
		Root:        &v1.ProofsGetRequest_Contract{Contract: b.scope.Effective},
		Requirement: "R1",
		Selector:    &v1.ProofsGetRequest_Context{Context: &v1.ProofsGetRequest_ContextSelector{Section: "delivery"}},
	}
	page := b.read(t, query)
	if !slices.ContainsFunc(page.Context.Entries, func(e *v1.ProofsGetResponse_Entry) bool {
		return strings.Contains(e.Reason, exclusion.Reason) &&
			slices.Equal(e.RelatedKeys, []string{decision.Id, exclusion.ObligationId})
	}) {
		t.Fatalf("missing exclusion pointers: %v", page)
	}
	query.Snapshot = page.Snapshot
	query.Selector = &v1.ProofsGetRequest_RecordId{RecordId: decision.Id}
	if exact := b.read(t, query); !proto.Equal(exact.Records[0], decision) {
		t.Fatalf("wrong decision: %v", exact)
	}
}

func TestLegacyDeliveryJudgmentStillCurrent(t *testing.T) {
	t.Parallel()
	// Snapshot filed by the pre-cutover proofFixture.
	const legacy = "bbcdd4b05111c24a90648f35a0439fcc36d59197b04fc78827fe60762b8be5b5"
	for _, state := range []string{deliveryFulfilled, deliveryNeedsWork} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			s := legacyProofFixture(t)
			current := readProofs(t, s, proofRecord())
			current.Snapshot = legacy
			req := proofDecision(current)
			if state == deliveryNeedsWork {
				req.Verdicts[0].Verdict = "fails"
			}
			// Seed the actual pre-cutover verdict format without applying new citation rules.
			req.Verdicts[0].Runs = []string{"two"}
			current.State, current.Judgment = state, req.Reason
			current.Requirements[0].Verdict = req.Verdicts[1]
			current.Requirements[1].Verdict = req.Verdicts[0]
			data, err := protojson.Marshal(current)
			if err != nil {
				t.Fatal(err)
			}
			proofExec(
				t,
				s,
				"INSERT INTO delivery_judgments (contract,version,plan,snapshot,body,at) VALUES ($1,$2,$3,$4,$5,$6)",
				current.Contract,
				current.Version,
				current.Plan.Revision,
				legacy,
				string(data),
				runEndedAt().Unix(),
			)
			got := readProofs(t, s, proofRecord())
			if got.State != state || got.Snapshot != legacy || got.Judgment != req.Reason ||
				!proto.Equal(got.Requirements[1].Verdict, req.Verdicts[0]) {
				t.Fatalf("lost filed judgment: %v", got)
			}
			changed := proofRecord()
			changed.Requirements[0].Contributors = nil
			if readProofs(t, s, changed).State != PhaseVerifying {
				t.Fatal("legacy judgment survived a changed contribution")
			}
			proofRun(t, s, "fresh", "example/two", "T1", "done", runItem())
			if readProofs(t, s, proofRecord()).State != PhaseVerifying {
				t.Fatal("legacy judgment survived fresh evidence")
			}
		})
	}
}
