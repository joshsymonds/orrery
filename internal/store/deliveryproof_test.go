package store

import (
	"context"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func TestDeliveryEvidenceMigrationKeepsUnassignedRuns(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, provider := storeAtVersion(t, 232)
	proofExec(t, s, `INSERT INTO evidence_runs
		(id, epic, item, revision, phase, source, state, spec, created)
		VALUES ('before', 'example/one', 'R1', 'first', 'green', 'captured', 'ended', '', 1)`)
	if _, err := provider.UpTo(ctx, 233); err != nil {
		t.Fatal(err)
	}
	if run, err := s.EvidenceRun(ctx, "before"); err != nil || run.Revision != "first" {
		t.Fatalf("run before migration = %v, %v", run, err)
	}
	for _, table := range []string{"delivery_proofs", "delivery_judgments"} {
		if got := rowsOf(t, s.db.DB, table); len(got) != 0 {
			t.Fatalf("migration invented %s: %v", table, got)
		}
	}
}

const proofAgreement = `{"requirements":[
	{"id":"R1","text":"One works with two","item":{"conclusion":"Joined result","capture":["verify"]}},
	{"id":"R2","text":"Two reads one","item":{"conclusion":"Record read","capture":["read"]}}]}`

const proofProjection = `{"requirements":[
	{"id":"R2","text":"Supplied review reads back","item":{"supplied":["docs/review.md"],"conclusion":"The review passes","judge":"Read the notes"}},
	{"id":"R1","text":"Captured run reads back","item":{"capture":["go","test","./internal/store/"],"limit":"600","artifacts":["out/store.json"],"conclusion":"The store round-trips","judge":"Read the test output"}}]}`

func proofRecord() *v1.DeliveryRecord {
	return &v1.DeliveryRecord{
		Contract: "bundle", Version: 1, OwnerVersion: 1, AcceptedPlan: 1, State: "active", Body: proofAgreement,
		Plan: &v1.DeliveryPlan{Version: 1, Revision: 1, Changes: []*v1.DeliveryChange{
			{Id: "example/one", Target: "main", Owns: []string{"R1"}, Contributes: []string{"R2"},
				AuthorizedVersion: 1, AuthorizedPlan: 1, Specification: proofProjection},
			{Id: "example/two", Target: "stable", Owns: []string{"R2"}, Contributes: []string{"R1"},
				AuthorizedVersion: 1, AuthorizedPlan: 1, Specification: proofProjection},
		}},
		Requirements: []*v1.DeliveryRequirement{
			{Id: "R1", Claim: "One works with two", Owner: "example/one", Contributors: []string{"example/two"}},
			{Id: "R2", Claim: "Two reads one", Owner: "example/two", Contributors: []string{"example/one"}},
		},
	}
}

func proofExec(t *testing.T, s *Store, statement string, values ...any) {
	t.Helper()
	ctx := t.Context()
	if err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		_, err := db.ExecContext(ctx, statement, values...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func judgeProof(ctx context.Context, s *Store, req *v1.DeliveryDecideRequest, current *v1.DeliveryRecord) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		return judgeDelivery(ctx, db, req, current, runEndedAt())
	})
}

func proofMembership(t *testing.T, s *Store, record *v1.DeliveryRecord) {
	t.Helper()
	body, err := protojson.Marshal(record.Plan)
	if err != nil {
		t.Fatal(err)
	}
	proofExec(t, s, `INSERT INTO delivery_plans (contract, revision, version, body) VALUES (?, ?, ?, ?)`,
		record.Contract, record.Plan.Revision, record.Version, string(body))
	for n, change := range record.Plan.Changes {
		proofExec(t, s, `INSERT INTO delivery_changes
			(change_id, contract, revision, version, number, colour_index, authorized_version, authorized_plan)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, change.Id, record.Contract, record.Plan.Revision, record.Version,
			n+1, n, change.AuthorizedVersion, change.AuthorizedPlan)
	}
}

func proofFixture(t *testing.T) *Store {
	t.Helper()
	s := legacyProofFixture(t)
	proofRun(t, s, "provided", "example/one", "R2", "shipped", evidenceEpic("example/one").Requirements[0].Item)
	return s
}

func legacyProofFixture(t *testing.T) *Store {
	t.Helper()
	ctx := t.Context()
	s := openEpicStore(t)
	record := proofRecord()
	if err := s.ProposeContract(
		ctx,
		record.Contract,
		ContractVersion{Title: "Together", Body: record.Body, Writer: "writer", At: 1},
	); err != nil {
		t.Fatal(err)
	}
	proofExec(t, s, `INSERT INTO delivery_agreements (design, contract) VALUES ('bundle', 'bundle')`)
	proofMembership(t, s, record)
	first, second := record.Plan.Changes[0].Id, record.Plan.Changes[1].Id
	row := evidenceEpic(first)
	row.Base = "before"
	createEpic(t, s, row)
	row = evidenceEpic(second)
	row.ReleaseSteps = nil
	row.Base = "done"
	createEpic(t, s, row)
	if _, err := s.ClaimTurn(ctx, second, claimedAt()); err != nil {
		t.Fatal(err)
	}
	plan := PlannerTurnResult{Outline: "Read both records", Outcome: "work", Tasks: []EpicTaskInput{{
		Title: "Read both", Deliverable: "Two reads one", Requirements: []string{"R2"}, Contributes: []string{"R1"},
		Evidence: runItem(), AdditionalEvidence: []evidence.Item{row.Requirements[0].Item}, Gate: "verify",
	}}}
	if err := s.CompleteTurn(ctx, second, 1, plan, completedAt()); err != nil {
		t.Fatal(err)
	}
	proofRun(t, s, "one", first, "R1", "shipped", row.Requirements[1].Item)
	proofRun(t, s, "outdated", first, "R1", "outdated", row.Requirements[1].Item)
	proofRun(t, s, "other-spec", first, "R1", "shipped", runItem())
	proofRun(t, s, "two", second, "R2", "done", row.Requirements[0].Item)
	proofRun(t, s, "both", second, "T1", "done", row.Requirements[0].Item)
	proofRun(t, s, "primary", second, "T1", "done", runItem())
	proofRun(t, s, "foreign", "example/other", "R2", "done", row.Requirements[0].Item)
	for _, revision := range []string{"outdated", "shipped"} {
		if err := s.RecordCandidate(
			ctx,
			first,
			ReleaseRun{Head: revision, Passed: true, Attempt: 1, At: runEndedAt()},
		); err != nil {
			t.Fatal(err)
		}
	}
	for id, phase := range map[string]string{first: phaseReleased, second: phaseDone} {
		if err := s.EndEpic(ctx, id, phase, "delivered", nil, runEndedAt()); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func readProofs(t *testing.T, s *Store, record *v1.DeliveryRecord) *v1.DeliveryRecord {
	t.Helper()
	got := proto.CloneOf(record)
	if err := loadDeliveryEvidence(t.Context(), s.read, got); err != nil {
		t.Fatal(err)
	}
	return got
}

func proofRun(t *testing.T, s *Store, id, change, item, revision string, spec evidence.Item) {
	t.Helper()
	ctx := t.Context()
	run := newRun(id, runCreatedAt())
	run.Epic, run.Item, run.Revision, run.Spec, run.Phase = change, item, revision, spec, evidence.PhaseGreen
	if err := s.AddEvidenceRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordEvidenceCapture(ctx, id, runCapture()); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordEvidenceVerdict(ctx, id, runVerdict()); err != nil {
		t.Fatal(err)
	}
}

func findDeliveryProof(t *testing.T, requirement *v1.DeliveryRequirement, id string) *v1.DeliveryProof {
	t.Helper()
	for _, proof := range requirement.GetEvidence() {
		if proof.GetRun() == id {
			return proof
		}
	}
	t.Fatalf("no %s in %v", id, requirement)
	return nil
}

func proofDecision(record *v1.DeliveryRecord) *v1.DeliveryDecideRequest {
	return &v1.DeliveryDecideRequest{
		Contract: record.GetContract(), Version: record.GetVersion(), Plan: record.GetPlan().GetRevision(),
		Action: "judge", Snapshot: record.GetSnapshot(), Reason: "Read the joined result at both shipped revisions",
		Verdicts: []*v1.DeliveryVerdict{
			{Requirement: "R2", Verdict: "holds", Reason: "Two can read the record", Runs: []string{"two", "provided"}},
			{
				Requirement: "R1",
				Verdict:     "holds",
				Reason:      "The producer and consumer agree",
				Runs:        []string{"one", "both"},
			},
		},
	}
}

func proofGraphProposal(t *testing.T) *v1.DeliveryDecideRequest {
	t.Helper()
	request := graphProposal()
	request.Proposed.Changes[1].After = nil
	spec, err := encodeItem(runItem())
	if err != nil {
		t.Fatal(err)
	}
	item := new(enginev1.EvidenceItem)
	if err = protojson.Unmarshal([]byte(spec), item); err != nil {
		t.Fatal(err)
	}
	for _, change := range request.GetProposed().GetChanges() {
		body, decodeErr := decodeEpicContract(change.GetSpecification())
		if decodeErr != nil {
			t.Fatal(decodeErr)
		}
		for _, requirement := range body.GetRequirements() {
			requirement.Item = item
		}
		encoded, marshalErr := protojson.Marshal(body)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		change.Specification = string(encoded)
	}
	return request
}

func TestDeliveryScopedJudgmentAndRenewedEvidence(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	plan := decideGraph(t, s, proofGraphProposal(t)).GetPlan()
	rows := executionRows(t, plan.Changes...)
	begin := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  1,
		Plan:     1,
		Action:   "begin",
		Reason:   "Build both",
	}
	if _, err := s.DecideDelivery(ctx, begin, "owner", "", epicCreated(), rows, emptyDeliveryStage); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if err := s.EndEpic(ctx, row.ID, phaseDone, "integrated", nil, runEndedAt()); err != nil {
			t.Fatal(err)
		}
	}
	proofRun(t, s, "interface", graphFirstID, "R3", rows[0].Base, runItem())
	proofRun(t, s, "not-cited", graphFirstID, "R3", rows[0].Base, runItem())
	proofRun(t, s, "different-revision", graphFirstID, "R3", "other", runItem())
	key := &v1.DeliveryGetRequest{Change: graphSecondID, Requirement: "R7"}
	part := getGraph(t, s, key)
	whole := getGraph(t, s, &v1.DeliveryGetRequest{Design: graphDesignID})
	if len(part.Requirements) != 1 || len(part.Requirements[0].Evidence) != 0 || part.Snapshot == "" ||
		part.Snapshot != whole.Snapshot {
		t.Fatalf("scoped read: %v", part)
	}
	judge := &v1.DeliveryDecideRequest{Contract: graphContractID, Version: 1, Plan: 1, Action: "judge",
		Reason: "No joined result available", Snapshot: part.Snapshot, Verdicts: []*v1.DeliveryVerdict{
			{Requirement: "R7", Verdict: "undetermined", Reason: "Missing joined evidence"},
			{Requirement: "R3", Verdict: "holds", Reason: "A compatible interface", Runs: []string{"interface"}},
		}}
	got, err := s.DecideDelivery(ctx, judge, "judge", "writer", runEndedAt(), nil, emptyDeliveryStage)
	if err != nil || got.GetState() != "needs_work" {
		t.Fatalf("missing evidence: %v, %v", got, err)
	}
	first := got
	if len(first.Decisions) == 0 || first.Decisions[len(first.Decisions)-1].GetSnapshot() != first.GetSnapshot() {
		t.Fatalf("missing judgment snapshot on decision: %v", first)
	}
	proofRun(t, s, "provided", graphFirstID, "R7", rows[0].Base, runItem())
	proofRun(t, s, "interaction", graphSecondID, "R7", rows[1].Base, runItem())
	fresh := getGraph(t, s, key)
	if fresh.Snapshot == part.Snapshot || fresh.State != "verifying" || fresh.Requirements[0].Verdict != nil {
		t.Fatalf("fresh proof retained old judgment: %v", fresh)
	}
	judge.Verdicts[0] = &v1.DeliveryVerdict{
		Requirement: "R7",
		Verdict:     "holds",
		Reason:      "Both outputs agree",
		Runs:        []string{"interaction", "provided"},
	}
	judge.Reason = "Joined behavior verified"
	if _, err = s.DecideDelivery(ctx, judge, "judge", "writer", runEndedAt(), nil, emptyDeliveryStage); err == nil {
		t.Fatal("accepted earlier snapshot")
	}
	judge.Snapshot = fresh.Snapshot
	got, err = s.DecideDelivery(ctx, judge, "judge", "writer", runEndedAt(), nil, emptyDeliveryStage)
	if err != nil || got.GetState() != "fulfilled" || len(got.GetDecisions()) != 4 {
		t.Fatalf("renewed judgment: %v, %v", got, err)
	}
	if saved := rowsOf(t, s.db.DB, "delivery_judgments"); len(saved) != 2 {
		t.Fatalf("judgment history: %v", saved)
	}
	for _, decision := range []*v1.DeliveryRecord{first, got} {
		snapshot := decision.Decisions[len(decision.Decisions)-1].GetSnapshot()
		frozen := getGraph(t, s, &v1.DeliveryGetRequest{Design: graphDesignID, Snapshot: snapshot})
		if snapshot == "" || frozen.GetBody() == "" || frozen.GetOwnerBody() == "" || !proto.Equal(frozen, decision) {
			t.Fatalf("frozen result %v, want %v", frozen, decision)
		}
	}
	key.Snapshot, key.Plan, key.Version = first.GetSnapshot(), 1, 1
	frozen := getGraph(t, s, key)
	if len(frozen.Requirements) != 1 || frozen.Requirements[0].GetVerdict().GetVerdict() != "undetermined" ||
		len(frozen.Requirements[0].GetEvidence()) != 0 || frozen.GetBody() != first.GetBody() {
		t.Fatalf("historical scoped read leaked renewed evidence: %v", frozen)
	}
	for _, bad := range []*v1.DeliveryGetRequest{
		{Contract: graphContractID, Snapshot: "unknown"},
		{Contract: "other", Snapshot: key.Snapshot},
		{Contract: graphContractID, Snapshot: key.Snapshot, Version: 2},
		{Contract: graphContractID, Snapshot: key.Snapshot, Plan: 2},
		{Contract: graphContractID, Snapshot: key.Snapshot, Requirement: "R90"},
	} {
		if _, err := s.Delivery(ctx, bad); err == nil {
			t.Errorf("accepted conflicting frozen judgment selector %v", bad)
		}
	}
}

func TestDeliveryProofExcludesDroppedAndReassignedRequirements(t *testing.T) {
	t.Parallel()
	s := proofFixture(t)
	next := proofRecord()
	next.Plan.Revision++
	next.Plan.Changes[0].Owns = nil
	next.Plan.Changes[1].Owns = []string{"R1", "R2"}
	next.Plan.Changes[1].Contributes = nil
	next.Requirements[0].Owner, next.Requirements[0].Contributors = "example/two", nil
	proofMembership(t, s, next)
	got := readProofs(t, s, next)
	if before := findDeliveryProof(
		t,
		got.Requirements[0],
		"one",
	); before.Applicable ||
		before.InapplicableReason == "" {
		t.Fatal("proof remained usable after its Change lost the requirement")
	}
	if err := judgeProof(t.Context(), s, proofDecision(got), got); err == nil {
		t.Fatal("accepted a citation to a superseded requirement link")
	}
	if after := findDeliveryProof(t, got.Requirements[0], "both"); !after.Applicable {
		t.Fatal("reassigned owner lost applicable proof")
	}
	s = proofFixture(t)
	trimmed := proofRevision(
		t,
		s,
		2,
		`{"requirements":[{"id":"R2","text":"Two reads one","item":{"conclusion":"Record read","capture":["read"]}}]}`,
	)
	last := readProofs(t, s, trimmed)
	if len(last.GetRequirements()) != 1 || last.Requirements[0].Id != "R2" {
		t.Fatalf("dropped requirement returned: %v", last)
	}
	for _, proof := range last.Requirements[0].GetEvidence() {
		if proof.GetRequirement() != "R2" || !proof.GetApplicable() {
			t.Fatalf("dropped requirement proof relabeled: %v", proof)
		}
	}
}

func proofRevision(t *testing.T, s *Store, version int64, body string) *v1.DeliveryRecord {
	t.Helper()
	proofExec(t, s, `INSERT INTO contract_versions
		(contract, version, repository, title, care, body, decisions, open_decisions, words, writer, at, changed_rows, changed_sections)
		SELECT contract, ?, repository, title, care, ?, decisions, 0, 'clarified agreement', writer, ?, '[]', '[]'
		FROM contract_versions WHERE contract = 'bundle' AND version = 1`, version, body, version)
	next := proofRecord()
	next.Version, next.Plan.Revision, next.Plan.Version = version, version, version
	slices.Reverse(next.Plan.Changes)
	next.Requirements = nil
	if err := readDeliveryBody(t.Context(), sqlcgen.New(s.read), next); err != nil {
		t.Fatal(err)
	}
	proofMembership(t, s, next)
	return next
}

func TestDeliveryProofScopeAcrossAgreementRevisions(t *testing.T) {
	t.Parallel()
	s := proofFixture(t)
	first := readProofs(t, s, proofRecord())
	next := proofRevision(t, s, 2, strings.Replace(proofAgreement, "One works with two", "Both outputs match", 1))
	row := evidenceEpic("example/one")
	proofRun(t, s, "renewed", row.ID, "R1", "shipped", row.Requirements[1].Item)
	proofRun(t, s, "renewed-peer", "example/two", "T1", "done", row.Requirements[0].Item)
	latest := readProofs(t, s, next)
	before := findDeliveryProof(t, latest.Requirements[0], "one")
	after := findDeliveryProof(t, latest.Requirements[0], "renewed")
	if before.Applicable || before.Version != 1 || before.Plan != 1 || before.InapplicableReason == "" ||
		!after.Applicable || after.Version != 2 || after.Plan != 2 || after.Change != before.Change {
		t.Fatalf("earlier proof %v, renewed proof %v", before, after)
	}
	if !strings.Contains(before.InapplicableReason, "claim") || !strings.Contains(before.InapplicableReason, "v2") {
		t.Fatalf("no specific claim change in %v", before)
	}
	for _, id := range []string{"two", "both"} {
		retained := findDeliveryProof(t, latest.Requirements[1], id)
		if !retained.Applicable || retained.Version != 1 || retained.Plan != 1 {
			t.Fatalf("unchanged requirement lost its original proof: %v", retained)
		}
	}
	judge := proofDecision(latest)
	judge.Verdicts[1].Runs = []string{"renewed", "renewed-peer"}
	if err := judgeProof(t.Context(), s, judge, latest); err != nil {
		t.Fatalf("cannot cite retained and renewed evidence together: %v", err)
	}
	if historical := readProofs(t, s, proofRecord()); !proto.Equal(first, historical) {
		t.Fatalf("newer evidence leaked into earlier agreement: %v", historical)
	}
}

func TestDeliveryProofChecksCanonicalHistoryByID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ prior, revised, reason string }{
		{"Joined result", "Another conclusion", "conclusion"},
		{"verify", "different-command", "specification"},
	} {
		s := proofFixture(t)
		two := proofRevision(t, s, 2, strings.Replace(proofAgreement, tc.prior, tc.revised, 1))
		three := proofRevision(t, s, 3, proofAgreement)
		for _, record := range []*v1.DeliveryRecord{two, three} {
			got := readProofs(t, s, record)
			for _, id := range []string{"one", "both"} {
				proof := findDeliveryProof(t, got.Requirements[0], id)
				if proof.Applicable || !strings.Contains(proof.InapplicableReason, tc.reason) ||
					!strings.Contains(proof.InapplicableReason, "v2") {
					t.Errorf("v%d: missed %s change in history: %v", got.Version, tc.reason, proof)
				}
			}
		}
	}
	s := proofFixture(t)
	body := `{"title":"New title","requirements":[
		{"text":"Two reads one","id":"R2","item":{"capture":["read"],"conclusion":"Record read"}},
		{"text":"One works with two","id":"R1","item":{"capture":["verify"],"conclusion":"Joined result"}}]}`
	got := readProofs(t, s, proofRevision(t, s, 2, body))
	if err := judgeProof(t.Context(), s, proofDecision(got), got); err != nil {
		t.Fatalf("reordered, unchanged requirements lost proof: %v", err)
	}
}

func TestDeliveryProofAmendmentCannotRedefineAuthorizedEvidence(t *testing.T) {
	t.Parallel()
	s := proofFixture(t)
	row := evidenceEpic("example/one")
	amended := row.Requirements[1].Item
	amended.Conclusion = "A weaker claim"
	item, err := encodeItem(amended)
	if err != nil {
		t.Fatal(err)
	}
	proofExec(t, s, `UPDATE epic_requirements SET item = ? WHERE epic = ? AND id = 'R1'`, item, row.ID)
	proofRun(t, s, "amended", row.ID, "R1", "shipped", amended)
	got := readProofs(t, s, proofRecord())
	proof := findDeliveryProof(t, got.Requirements[0], "amended")
	if proof.Applicable || !strings.Contains(proof.InapplicableReason, "conclusion") ||
		!strings.Contains(proof.Specification, amended.Conclusion) {
		t.Fatalf("amended evidence silently replaced the authorized conclusion: %v", proof)
	}
	judge := proofDecision(got)
	judge.Verdicts[1].Runs = []string{"amended"}
	if err := judgeProof(t.Context(), s, judge, got); err == nil {
		t.Fatal("amended evidence silently proved an unchanged obligation")
	}
	amended = row.Requirements[1].Item
	amended.Capture = []string{"different-command"}
	item, err = encodeItem(amended)
	if err != nil {
		t.Fatal(err)
	}
	proofExec(t, s, `UPDATE epic_requirements SET item = ? WHERE epic = ? AND id = 'R1'`, item, row.ID)
	proofRun(t, s, "another-command", row.ID, "R1", "shipped", amended)
	got = readProofs(t, s, proofRecord())
	proof = findDeliveryProof(t, got.Requirements[0], "another-command")
	if proof.Applicable || !strings.Contains(proof.InapplicableReason, "specification") {
		t.Fatalf("same conclusion hid a changed command: %v", proof)
	}
}

func TestDeliveryProofRetainsCandidateAndActualReleaseCommits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := proofFixture(t)
	initial := readProofs(t, s, proofRecord())
	row := evidenceEpic("example/one")
	for _, step := range []ReleaseRun{
		{Part: ReleasePartStep, Attempt: 1, Position: 1, Step: "Prepare", Start: "shipped", Head: "prepared", Passed: true, At: runEndedAt()},
		{Part: ReleasePartStep, Attempt: 1, Position: 2, Step: "Tag", Start: "prepared", Head: "prepared", Passed: true,
			Tag: "v1.2.3", Evidence: "tag v1.2.2 on origin peels to outdated\ntag v1.2.3 on origin peels to actual\ntag v1.2.3 contains candidate shipped", At: runEndedAt()},
	} {
		if err := s.RecordRelease(ctx, row.ID, step); err != nil {
			t.Fatal(err)
		}
	}
	changed := readProofs(t, s, proofRecord())
	if changed.Snapshot == initial.Snapshot || changed.Plan.Changes[0].ReleasedRevision != "actual" {
		t.Fatalf("actual release revision or snapshot lost: %v", changed)
	}
	for _, revision := range []string{"prepared", "actual"} {
		proofRun(t, s, revision, row.ID, "R1", revision, row.Requirements[1].Item)
	}
	got := readProofs(t, s, proofRecord())
	if obsolete := findDeliveryProof(t, got.Requirements[0], "outdated"); obsolete.Applicable {
		t.Fatalf("superseded candidate still applicable: %v", obsolete)
	}
	req := proofDecision(got)
	req.Verdicts[1].Runs = []string{"one", "prepared", "actual", "both"}
	if err := judgeProof(ctx, s, req, got); err != nil {
		t.Fatalf("judge could not compare candidate, release step and tag: %v", err)
	}
}

func TestDeliveryProofFreezesOwnershipAndTracksItemApplicability(t *testing.T) {
	t.Parallel()
	s := proofFixture(t)
	got := readProofs(t, s, proofRecord())
	for _, requirement := range got.GetRequirements() {
		for _, run := range []string{"both", "primary"} {
			proof := findDeliveryProof(t, requirement, run)
			if proof.Task != "T1" || proof.Change != "example/two" || proof.Requirement != requirement.Id ||
				proof.Plan != 1 || proof.Version != 1 || proof.Revision != "done" || proof.Target != "stable" ||
				proof.Specification == "" || !proof.Applicable || proof.InapplicableReason != "" {
				t.Errorf("task provenance = %v", proof)
			}
		}
	}
	for _, run := range []string{"outdated", "other-spec"} {
		proof := findDeliveryProof(t, got.Requirements[0], run)
		if proof.Applicable || proof.InapplicableReason == "" {
			t.Errorf("obsolete proof = %v", proof)
		}
	}
	proofExec(t, s, `DELETE FROM epic_task_contributes WHERE epic = 'example/two' AND task = 1`)
	changed := readProofs(t, s, proofRecord())
	if proof := findDeliveryProof(
		t,
		changed.Requirements[0],
		"both",
	); proof.Applicable ||
		proof.InapplicableReason == "" {
		t.Fatalf("removed contribution still applicable: %v", proof)
	}
	if proof := findDeliveryProof(t, changed.Requirements[1], "both"); !proof.Applicable {
		t.Fatalf("owning task lost its second proof: %v", proof)
	}
	if changed.Snapshot == got.Snapshot {
		t.Fatal("a change to applicable proof kept the stale snapshot")
	}
}

func TestDeliveryJudgmentCorrectionAndHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := proofFixture(t)
	first := readProofs(t, s, proofRecord())
	req := proofDecision(first)
	req.Verdicts[1].Verdict = evidence.VerdictFails
	req.Verdicts[1].Reason = "Both parts pass in isolation, but their outputs differ"
	if err := judgeProof(ctx, s, req, first); err != nil {
		t.Fatal(err)
	}
	failed := readProofs(t, s, proofRecord())
	if failed.State != "needs_work" || failed.Judgment != req.Reason ||
		!proto.Equal(failed.Requirements[0].Verdict, req.Verdicts[1]) {
		t.Fatalf("composed failure lost: %v", failed)
	}
	next := proofRecord()
	next.Plan.Revision++
	next.Plan.Changes = append(next.Plan.Changes, &v1.DeliveryChange{Id: "example/fix", Target: "main",
		AuthorizedVersion: 1, AuthorizedPlan: 2, Contributes: []string{"R1"}})
	next.Requirements[0].Contributors = append(next.Requirements[0].Contributors, "example/fix")
	proofMembership(t, s, next)
	fix := evidenceEpic("example/fix")
	fix.Base, fix.ReleaseSteps = "repaired", nil
	createEpic(t, s, fix)
	if before := readProofs(t, s, next); before.State != "active" || before.Judgment != "" {
		t.Fatalf("open correction inherited judgment: %v", before)
	}
	proofRun(t, s, "repair", fix.ID, "R1", "repaired", fix.Requirements[1].Item)
	if err := s.EndEpic(ctx, fix.ID, phaseDone, "repaired", nil, runEndedAt()); err != nil {
		t.Fatal(err)
	}
	current := readProofs(t, s, next)
	if current.State != "verifying" || current.Snapshot == first.Snapshot ||
		current.Requirements[0].GetVerdict() != nil {
		t.Fatalf("correction inherited prior verdict or snapshot: %v", current)
	}
	if p := findDeliveryProof(t, current.Requirements[0], "one"); p.Plan != 1 || !p.Applicable {
		t.Fatalf("unchanged change lost proof: %v", p)
	}
	if p := findDeliveryProof(t, current.Requirements[0], "repair"); p.Plan != 2 || !p.Applicable {
		t.Fatalf("correction lost proof: %v", p)
	}
	req = proofDecision(current)
	req.Verdicts[1].Runs = append(req.Verdicts[1].Runs, "repair")
	if err := judgeProof(ctx, s, req, current); err != nil {
		t.Fatal(err)
	}
	if got := readProofs(t, s, next); got.State != "fulfilled" {
		t.Fatalf("correction not fulfilled: %v", got)
	}
	if historical := readProofs(t, s, proofRecord()); !proto.Equal(historical, failed) {
		t.Fatalf("history replaced: %v", historical)
	}
}

func TestDeliveryJudgmentBindsEachRequirementAndDeliveredRevision(t *testing.T) {
	t.Parallel()
	s := proofFixture(t)
	ctx := t.Context()
	current := readProofs(t, s, proofRecord())
	if current.GetState() != "verifying" || current.GetSnapshot() == "" || current.GetJudgment() != "" {
		t.Fatalf("individually green Changes before a whole-result judgment: %v", current)
	}
	if current.Plan.Changes[0].GetReleasedRevision() != "shipped" ||
		current.Plan.Changes[1].GetReleasedRevision() != "done" {
		t.Fatalf("wrong release revisions: %v", current.GetPlan())
	}
	for name, alter := range map[string]func(*v1.DeliveryDecideRequest){
		"stale snapshot":        func(req *v1.DeliveryDecideRequest) { req.Snapshot = "earlier" },
		"missing requirement":   func(req *v1.DeliveryDecideRequest) { req.Verdicts = req.Verdicts[1:] },
		"duplicate requirement": func(req *v1.DeliveryDecideRequest) { req.Verdicts[0] = req.Verdicts[1] },
		"unknown requirement":   func(req *v1.DeliveryDecideRequest) { req.Verdicts[0].Requirement = "R77" },
		"unsupported verdict":   func(req *v1.DeliveryDecideRequest) { req.Verdicts[0].Verdict = "fine" },
		"empty verdict reason":  func(req *v1.DeliveryDecideRequest) { req.Verdicts[0].Reason = " " },
		"other requirement":     func(req *v1.DeliveryDecideRequest) { req.Verdicts[0].Runs = []string{"one"} },
		"foreign run":           func(req *v1.DeliveryDecideRequest) { req.Verdicts[0].Runs = []string{"foreign"} },
		"no support":            func(req *v1.DeliveryDecideRequest) { req.Verdicts[0].Runs = nil },
		"superseded revision":   func(req *v1.DeliveryDecideRequest) { req.Verdicts[1].Runs = []string{"outdated"} },
		"changed item":          func(req *v1.DeliveryDecideRequest) { req.Verdicts[1].Runs = []string{"other-spec"} },
	} {
		req := proofDecision(current)
		alter(req)
		if err := judgeProof(ctx, s, req, current); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if got := rowsOf(t, s.db.DB, "delivery_judgments"); len(got) != 0 {
		t.Fatalf("refused judgments persisted: %v", got)
	}
	req := proofDecision(current)
	if err := judgeProof(ctx, s, req, current); err != nil {
		t.Fatal(err)
	}
	req.Verdicts[0].Verdict = "fails"
	if err := judgeProof(ctx, s, req, current); err == nil {
		t.Fatal("replaced an immutable judgment using a stale read")
	}
	reordered := proofRecord()
	slices.Reverse(reordered.Plan.Changes)
	slices.Reverse(reordered.Requirements)
	got := readProofs(t, s, reordered)
	if got.GetState() != "fulfilled" || got.GetSnapshot() != current.GetSnapshot() ||
		got.Requirements[0].GetVerdict().GetVerdict() != "holds" ||
		!proto.Equal(got.Requirements[1].GetVerdict(), req.Verdicts[1]) {
		t.Fatalf("reordered judgment = %v", got)
	}
}

func TestFleetR9_ReleasePolicy(t *testing.T) {
	ctx := t.Context()
	s := proofFixture(t)
	pin := FleetRelease{Contract: "bundle", Change: "example/one", Repository: evidenceEpic("example/one").Repository,
		Plan: 1, Version: 1, Tag: "v1.2.3", Commit: "released"}
	if err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		return appendDeliveryDecision(ctx, db, &v1.DeliveryDecideRequest{Contract: pin.Contract, Action: deliveryBegin,
			Reason: "ship"}, proofRecord().Plan, MakerOwner, "owner", runEndedAt())
	}); err != nil {
		t.Fatal(err)
	}
	step := ReleaseRun{
		Part:     ReleasePartStep,
		Attempt:  1,
		Position: 1,
		Step:     "Tag",
		Start:    "shipped",
		Head:     "prepared",
		Passed:   true,
		Tag:      pin.Tag,
		Evidence: "tag v1.2.3 on origin peels to released",
		At:       runEndedAt(),
	}
	if err := s.RecordRelease(ctx, pin.Change, step); err != nil {
		t.Fatal(err)
	}
	if err := s.VerifyFleetRelease(ctx, pin); err != nil {
		t.Fatal(err)
	}
	t.Run("changed-provenance", func(t *testing.T) {
		wrong := pin
		wrong.Repository += "-other"
		if s.VerifyFleetRelease(t.Context(), wrong) == nil {
			t.Fatal("accepted another repository")
		}
	})
	t.Run("ambiguous-release", func(t *testing.T) {
		step.Position++
		step.Evidence = "tag v1.2.3 on origin peels to other\n" + step.Evidence
		if err := s.RecordRelease(t.Context(), pin.Change, step); err != nil {
			t.Fatal(err)
		}
		if err := s.VerifyFleetRelease(
			t.Context(),
			pin,
		); err == nil ||
			!strings.Contains(err.Error(), "ambiguous installation release evidence") {
			t.Fatalf("conflicting release: %v", err)
		}
	})
}
