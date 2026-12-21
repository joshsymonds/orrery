package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// A full first page can consist entirely of identities from earlier work.
type judgePages struct {
	index, history *v1.ProofsGetResponse
	reads          []string
}

func newJudgePages() *judgePages {
	page := func(section string) *v1.ProofsGetResponse {
		return &v1.ProofsGetResponse{Version: proof.Version, Snapshot: "pinned", Continuation: section + "-next",
			Context: &v1.ProofsGetResponse_ContextPage{Reason: section + " status"}}
	}
	p := &judgePages{index: page("index"), history: page("history")}
	for i := range proof.ContextPageSize {
		c := &v1.ProofRecord_Consumer{
			ConsumerId:  fmt.Sprintf("other-%d", i),
			Task:        "old",
			TaskVersion: 2,
			Scope: &v1.ProofRecord_Scope{
				Change:     "yes",
				Candidate:  strings.Repeat("a", 40),
				Repository: "/other/repository",
				Effective:  &v1.ProofRecord_Agreement{Contract: "former", Version: 1, Plan: 1},
			},
		}
		p.index.Context.Entries = append(p.index.Context.Entries, &v1.ProofsGetResponse_Entry{
			Consumer:    c,
			Key:         fmt.Sprintf("focus-%d", i),
			RelatedKeys: []string{c.ConsumerId + "/unrelated"},
			Fact: &v1.ProofsGetResponse_Entry_Identity{
				Identity: &v1.ProofsGetResponse_Identity{Candidate: c.Scope.Candidate, Tree: strings.Repeat("b", 40)},
			},
		})
	}
	p.history.Context.Entries = []*v1.ProofsGetResponse_Entry{
		{Key: "history-focus", Reason: "attempt 19", RelatedKeys: []string{"prior", "attempt-19", "old-manifest"},
			Fact: &v1.ProofsGetResponse_Entry_History{History: &v1.ProofsGetResponse_History{
				ObservationId: "prior",
				ManifestId:    "old-manifest",
				Failure:       "line 42 failed",
				Cost:          &v1.ProofRecord_Cost{CpuMicros: proto.Int64(1717), UsdMicros: proto.Int64(0)},
			}}},
	}
	return p
}

func (p *judgePages) ReadProofs(
	_ context.Context,
	_ proof.Access,
	q *v1.ProofsGetRequest,
) (*v1.ProofsGetResponse, error) {
	section := q.GetContext().GetSection()
	p.reads = append(p.reads, section)
	if q.PageSize == proof.ContextPageSize && q.GetChange() == "yes" {
		if section == "index" && q.Snapshot == "" {
			return p.index, nil
		}
		if section == "history" && q.Snapshot == p.index.Snapshot {
			return p.history, nil
		}
	}
	return nil, proof.ErrStale
}

func checkJudgePin(t *testing.T, prompt string) {
	t.Helper()
	for _, want := range []string{
		"2026-12-11", "2026-12-19", "Only the owner", "confirmation", "proof_get", "recordId", "context=index",
		"change=yes", "pageSize=5", "focus", "index-next", "index status", "Snapshot pinned index ",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(prompt, "/unrelated") {
		t.Error("unrelated proof inventory repeated")
	}
	_, page, _ := strings.Cut(prompt, "Snapshot pinned index ")
	line, _, _ := strings.Cut(page, "\n")
	var pin v1.ProofsGetResponse
	if err := prototext.Unmarshal(
		[]byte(line),
		&pin,
	); err != nil || pin.Snapshot != "pinned" ||
		pin.Continuation != "index-next" {
		t.Fatalf("index pin: %v %s", err, line)
	}
}

func TestCompactJudgeAssessment(t *testing.T) {
	f := newAssessFixture(assessApplies)
	pages := newJudgePages()
	f.model.Reader = pages
	req := f.judgment.Request
	req.Scope.Effective = &v1.ProofRecord_Agreement{Contract: "accepted", Version: 3, Plan: 7}
	req.GetRequest().GetApplicability().Source.Scope.Candidate = "original-producer"
	f.judgment.Stage.Stage = TaskGate
	f.judgment.Stage.Gate = "pinned-gate"
	f.expectation.GetExpectation().Assertion = "actual assertion differs from coverage basis"
	before := proto.CloneOf(req)
	if _, _, err := f.assess(t); err != nil {
		t.Fatal(err)
	}
	prompt := f.probe.starts[0].Prompt
	checkJudgePin(t, prompt)
	for _, want := range []string{
		"pinned-gate", TaskGate, "actual assertion differs from coverage basis", "TestGreeting", "original-producer",
		"prints hello", "source-manifest", "green-manifest", "observationId", "run", "kind", "name",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("missing %q", want)
		}
	}
	if !proto.Equal(req, before) || strings.Count(prompt, `contract:"accepted"`) != 1 ||
		strings.Contains(prompt, "request_id:") ||
		!slices.Equal(pages.reads, []string{"index"}) {
		t.Error("request mutated, repeated metadata or unexpected reads")
	}
	legacy := len(proof.Guide("yes")) + len(pages.index.String()) + len(req.String())
	t.Logf("assessment %d bytes vs %d bytes of previous guide, index and request alone", len(prompt), legacy)
	if len(prompt) >= legacy {
		t.Error("no assessment input saving")
	}
	req.Uncertainties = []string{"unresolved version"}
	director, err := f.model.PrepareAssessment(t.Context(), f.judgment, f.expectation)
	if err != nil {
		t.Fatal(err)
	}
	checkJudgePin(t, director.Prompt)
	if !proto.Equal(director.Request, req) ||
		!strings.Contains(director.Prompt, "actual assertion differs from coverage basis") ||
		strings.Contains(director.Prompt, "Judge execution separately") {
		t.Error("lost Director gap or expectation")
	}
}

func TestCompactJudgeSelection(t *testing.T) {
	f := newAssessFixture(exclusionBatch)
	pages := newJudgePages()
	f.model.Reader = pages
	js := make([]proof.Judgment, 0, 2)
	for _, id := range []string{"a", "b"} {
		j := selectionRequest("stage/" + id)
		req := j.Request
		req.Scope, req.Actor = f.judgment.Request.Scope, "session"
		req.Uncertainties = []string{"doubt-" + id}
		req.GetRequest().Receiver = &v1.ProofRecord_Consumer{
			Scope:       req.Scope,
			Task:        "task-" + id,
			TaskVersion: 5,
			TaskTry:     2,
			Slot:        proto.Uint32(0),
		}
		sel := req.GetRequest().GetSelection()
		sel.ManifestIds = []string{"stage/manifest-" + id}
		sel.ObligationIds = []string{"stage/ob-" + id}
		sel.Risks = []string{"risk-" + id}
		j.Citations = []*proof.Record{
			{
				Id: sel.ObligationIds[0],
				Payload: &v1.ProofRecord_Obligation_{
					Obligation: &v1.ProofRecord_Obligation{Claim: "claim-" + id, Recipe: "suite", Required: true},
				},
			},
			{
				Id: "stage/exp-" + id,
				Payload: &v1.ProofRecord_Expectation_{
					Expectation: &v1.ProofRecord_Expectation{
						Assertion: "prove-" + id,
						Member:    "member-" + id,
						Witness:   "test-" + id,
					},
				},
			},
		}
		js = append(js, j)
	}
	js[0].Exclusion = "measured absence"
	js[1].Citations = append(
		js[1].Citations,
		&proof.Record{
			Id:      "eligible",
			Payload: &v1.ProofRecord_Observation_{Observation: new(v1.ProofRecord_Observation)},
		},
	)
	decisions, err := f.model.DecideSelections(t.Context(), js)
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) != len(js) {
		t.Fatal("expected one decision slot per request")
	}
	for i, d := range decisions {
		if d.GetDecision().GetRequestRecordId() != js[i].Request.Id {
			t.Errorf("selection %d lost its original request ID", i)
		}
	}
	prompt := f.probe.starts[0].Prompt
	checkJudgePin(t, prompt)
	t.Logf("selection %d bytes", len(prompt))
	// A lower bound on the original selection includes both pages, the
	// guide and the sampling instructions, before the rows themselves.
	legacy := len(proof.Guide("yes")) + len(pages.index.String()) + len(pages.history.String())
	legacy += len(selectionInstruction) + len(selectionRowDoubts) + len(reuseInstruction) + len(exclusionInstruction)
	if len(prompt) >= legacy {
		t.Error("no selection input saving")
	}
	for _, want := range []string{
		"2026-12-13", "task-a", "task-b", "task_version:5", "slot:0", "claim-a", "prove-b", "test-b",
		"context=history", "history-next", "history-focus", "attempt-19", "line 42 failed", "1717", "usd_micros:0", "record IDs prepend stage/ ",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("missing %q", want)
		}
	}
	_, data, _ := strings.Cut(prompt, "\nEvidence ")
	var rows []selectionIndex
	if err := json.Unmarshal([]byte(data), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("selection rows: %v %s", err, data)
	}
	for i, id := range []string{"a", "b"} {
		if !slices.Contains(rows[i].Risks, "doubt-"+id) || !slices.Contains(rows[i].Risks, "risk-"+id) ||
			strings.Count(prompt, "doubt-"+id) != 1 ||
			rows[i].Expectation != "exp-"+id {
			t.Errorf("misbound row %+v", rows[i])
		}
	}
	if !slices.Contains(rows[0].Risks, "measured absence") || len(rows[0].Prior) != 0 ||
		!slices.Equal(rows[1].Prior, []string{"eligible"}) ||
		!slices.Equal(pages.reads, []string{"index", "history"}) {
		t.Fatal(rows, pages.reads)
	}
}

func TestCompactJudgeWitness(t *testing.T) {
	f := newAssessFixture(
		`{"status":"done","execution":"FAILED","assertion":"SUCCEEDED","executionReason":"exit","assertionReason":"reproduced","relevant":true,"testOnly":true,"unweakened":true,"observed":"FAIL","uncertainties":[]}`,
	)
	pages := newJudgePages()
	f.model.Reader = pages
	req := f.judgment.Request
	req.GetRequest().Operation = &v1.ProofRecord_Request_Review{
		Review: &v1.ProofRecord_Review{ObservationIds: []string{"obs"}, ExpectationIds: []string{f.expectation.Id}},
	}
	receiver := req.GetRequest().Receiver
	report := strings.Repeat("line <1>\n", 1024) + "FAIL TestGreeting/end"
	w := &proof.WitnessContext{
		Path:         TaskWitness,
		Basis:        proof.Defect,
		Report:       report,
		OverlayDiff:  "actual test diff",
		Instructions: "compare measured revision",
		Previous:     &proof.Record{Reason: "prior finding"},
		Claim:        &proof.ClaimExpectation{Receiver: receiver, Tests: []string{"TestGreeting/end"}},
	}
	_, err := f.model.Review(
		t.Context(),
		proof.ReviewInput{
			Request:       req,
			Witness:       w,
			CommandExit:   proto.Int32(23),
			CheckTestOnly: true,
			Assertions:    []proof.Assertion{{Receiver: receiver, Expectation: f.expectation.GetExpectation()}},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	prompt := f.probe.starts[0].Prompt
	checkJudgePin(t, prompt)
	for _, want := range []string{"exited 23", "execution=FAILED", "testOnly", "actual test diff", "prior finding", "compare measured revision", "TestGreeting/end", "prints hello"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("missing %q", want)
		}
	}
	_, data, _ := strings.Cut(prompt, "\nEvidence ")
	var got proof.WitnessContext
	if err := json.Unmarshal(
		[]byte(data),
		&got,
	); err != nil || got.Report != report ||
		!slices.Equal(pages.reads, []string{"index"}) {
		t.Errorf("lost report or made extra calls: %v %v", err, pages.reads)
	}
}

func TestCompactJudgeRelease(t *testing.T) {
	f := newReleaseFixture(releaseClean)
	pages := newJudgePages()
	f.model.Reader = pages
	if _, err := f.review(t); err != nil {
		t.Fatal(err)
	}
	prompt := f.probe.starts[0].Prompt
	checkJudgePin(t, prompt)
	for _, claim := range f.claims {
		if !strings.Contains(prompt, claim.Expectation.GetExpectation().Assertion) {
			t.Errorf("missing release assertion %s", claim.Expectation.Id)
		}
	}
}

// A shared abbreviation must never redirect one row to another inventory.
func TestCompactJudgeMixedRecordRoots(t *testing.T) {
	f := newAssessFixture(`{"status":"done","choices":[]}`)
	js := make([]proof.Judgment, 0, 2)
	for _, root := range []string{"one/", "two/"} {
		j := selectionRequest(root + "select")
		j.Request.Scope, j.Request.Actor = releaseScope(), "session"
		sel := j.Request.GetRequest().GetSelection()
		sel.ObligationIds, sel.ManifestIds = []string{root + "ob"}, []string{root + "manifest"}
		c := releaseClaimFor(root+"claim", "member")
		j.Citations = []*proof.Record{
			{Id: root + "ob", Payload: &v1.ProofRecord_Obligation_{Obligation: new(v1.ProofRecord_Obligation)}},
			c.Expectation,
		}
		js = append(js, j)
	}
	decisions, err := f.model.DecideSelections(t.Context(), js)
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) != len(js) {
		t.Fatal("expected one decision slot per request")
	}
	for _, d := range decisions {
		if d != nil {
			t.Error("empty choices produced a decision")
		}
	}
	prompt := f.probe.starts[0].Prompt
	if strings.Contains(prompt, "record IDs prepend") || !strings.Contains(prompt, `"Obligation":"one/ob"`) ||
		!strings.Contains(prompt, `"Manifest":"two/manifest"`) {
		t.Error("inventory IDs must remain verbatim across roots")
	}
}
