package stepmcp

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/jsonschema-go/jsonschema"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

type planService struct {
	image     []byte
	record    *v1.DeliveryRecord
	gets      []*v1.DeliveryGetRequest
	decisions []*v1.DeliveryDecideRequest
	refusal   error
}

func (s *planService) Get(
	_ context.Context,
	req *connect.Request[v1.DeliveryGetRequest],
) (*connect.Response[v1.DeliveryGetResponse], error) {
	s.gets = append(s.gets, req.Msg)
	if req.Msg.GetProgress() {
		return connect.NewResponse(&v1.DeliveryGetResponse{Progress: []string{"T2 waits on T7", "T4 ready"}}), nil
	}
	if req.Msg.GetReference() != nil {
		if s.image != nil {
			return connect.NewResponse(&v1.DeliveryGetResponse{Reference: s.image}), nil
		}
		return connect.NewResponse(&v1.DeliveryGetResponse{Reference: []byte("original")}), nil
	}
	return connect.NewResponse(&v1.DeliveryGetResponse{Record: s.record}), nil
}

func (s *planService) Decide(
	_ context.Context,
	req *connect.Request[v1.DeliveryDecideRequest],
) (*connect.Response[v1.DeliveryDecideResponse], error) {
	s.decisions = append(s.decisions, req.Msg)
	if s.refusal != nil {
		return nil, s.refusal
	}
	return connect.NewResponse(&v1.DeliveryDecideResponse{Record: s.record}), nil
}

func planFixture(t *testing.T) (*Table, *planService) {
	t.Helper()
	s := &planService{record: &v1.DeliveryRecord{
		Design:       "design-a",
		Contract:     "agreement",
		Version:      3,
		OwnerVersion: 1,
		AcceptedPlan: 2,
		PendingSeq:   9,
		Body:         `{"intent":"effective wording","requirements":[{"id":"R1","text":"unrelated claim"},{"id":"R2","text":"exact claim","item":{"capture":["canonical-command"],"conclusion":"exact conclusion"}}]}`,
		OwnerBody:    `{"intent":"owner wording"}`,
		PendingBody:  `{"intent":"proposed wording"}`,
		PendingPlan:  &v1.DeliveryPlan{Reason: "new approach"},
		State:        "awaiting_owner",
		Snapshot:     "fingerprint",
		Judgment:     strings.Repeat("justification", 1000),
		Plan: &v1.DeliveryPlan{Revision: 5, Changes: []*v1.DeliveryChange{
			{Id: "ui", Specification: strings.Repeat("private specification", 500)},
			{Id: "api", Owns: []string{"R2"}, ReleasedRevision: "rev-api"},
		}},
		Requirements: []*v1.DeliveryRequirement{
			{Id: "R1", Claim: "unrelated claim"},
			{
				Id:           "R2",
				Claim:        "exact claim",
				Conclusion:   "exact conclusion",
				Owner:        "api",
				Contributors: []string{"ui"},
				Evidence: []*v1.DeliveryProof{
					{Run: "proof-a", Revision: "rev-api", Reason: "actual evidence", Applicable: true},
					{Run: "stale-proof", Revision: "old-tip", InapplicableReason: "replaced"},
				},
			},
		},
		Decisions: []*v1.DeliveryDecision{
			{Actor: "owner", Action: "begin", Quote: "ship these"},
			{Actor: "director", Action: "revise", Reason: "same result"},
		},
	}}
	table, err := NewTable(nil, nil, nil, nil, WithDelivery(s))
	if err != nil {
		t.Fatal(err)
	}
	return table, s
}

func callPlan(t *testing.T, table *Table, name, args string, wantError bool) string {
	t.Helper()
	result, err := table.Call(t.Context(), name, json.RawMessage(args))
	if err != nil || result.IsError != wantError || len(result.Content) != 1 {
		t.Fatalf("%s %s: %+v, %v", name, args, result, err)
	}
	return result.Content[0].Text
}

func TestPlanGetRootsAndExactParts(t *testing.T) {
	t.Parallel()
	table, s := planFixture(t)
	text := callPlan(t, table, "plan_get", `{"change":"api"}`, false)
	for _, want := range []string{"design-a", "agreement", "version=3", "plan=5", "ownerVersion=1", "acceptedPlan=2", "pendingSeq=9", "fingerprint", "awaiting_owner"} {
		if !strings.Contains(text, want) {
			t.Errorf("summary lacks %q: %s", want, text)
		}
	}
	if len(text) > 1000 || strings.Contains(text, "claim") || strings.Contains(text, "wording") ||
		strings.Contains(text, "ship these") {
		t.Errorf("unbounded summary: %s", text)
	}
	text = callPlan(
		t,
		table,
		"plan_get",
		`{"design":"design-a","part":"requirement","key":"R2","version":3,"plan":5}`,
		false,
	)
	want := &v1.DeliveryGetRequest{Design: "design-a", Version: 3, Plan: 5, Requirement: "R2"}
	if len(s.gets) != 2 || !proto.Equal(s.gets[0], &v1.DeliveryGetRequest{Change: "api"}) ||
		!proto.Equal(s.gets[1], want) {
		t.Fatalf("Get calls: %v", s.gets)
	}
	for _, word := range []string{"exact claim", "exact conclusion", "canonical-command", "api", "ui", "proof-a", "rev-api", "actual evidence"} {
		if !strings.Contains(text, word) {
			t.Errorf("R2 lacks %q: %s", word, text)
		}
	}
	var keyed struct {
		Delivery struct {
			Evidence []struct {
				Applicable *bool `json:"applicable"`
			} `json:"evidence"`
		} `json:"delivery"`
	}
	if err := json.Unmarshal([]byte(text), &keyed); err != nil {
		t.Fatal(err)
	}
	proofs := keyed.Delivery.Evidence
	if len(proofs) != 2 || proofs[0].Applicable == nil || !*proofs[0].Applicable || proofs[1].Applicable == nil ||
		*proofs[1].Applicable ||
		!strings.Contains(text, "replaced") {
		t.Fatalf("applicability missing from %s", text)
	}
	if strings.Contains(text, "unrelated claim") {
		t.Errorf("R2 included R1: %s", text)
	}
	for _, tc := range []struct{ args, want string }{
		{`"part":"ownerBody"`, "owner wording"}, {`"part":"body"`, "effective wording"}, {`"part":"pendingBody"`, "proposed wording"},
		{`"part":"pendingPlan"`, "new approach"}, {`"part":"change","key":"api"`, "rev-api"},
		{`"part":"decision","key":"1"`, "ship these"}, {`"part":"decision","key":"2"`, "same result"},
		{`"part":"index","limit":1`, "offset 1 continues"}, {`"part":"index","offset":1`, "R2"},
		{`"part":"change","key":"ui","limit":42`, "offset 42 continues"},
	} {
		got := callPlan(t, table, "plan_get", `{"contract":"agreement",`+tc.args+`}`, false)
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: %s, want %q", tc.args, got, tc.want)
		}
	}
}

func TestPlanGetReadsAFrozenJudgmentByDecisionSnapshot(t *testing.T) {
	t.Parallel()
	table, service := planFixture(t)
	service.record.Decisions = append(
		service.record.Decisions,
		&v1.DeliveryDecision{Action: "judge", Actor: "judge", Snapshot: "frozen-proof", Version: 3, Plan: 5},
	)
	decision := callPlan(t, table, "plan_get", `{"contract":"agreement","part":"decision","key":"3"}`, false)
	if !strings.Contains(decision, "frozen-proof") {
		t.Fatalf("missing snapshot key in %s", decision)
	}
	got := callPlan(
		t,
		table,
		"plan_get",
		`{"contract":"agreement","snapshot":"frozen-proof","version":3,"plan":5,"part":"requirement","key":"R2"}`,
		false,
	)
	want := &v1.DeliveryGetRequest{
		Contract:    "agreement",
		Snapshot:    "frozen-proof",
		Version:     3,
		Plan:        5,
		Requirement: "R2",
	}
	if len(service.gets) != 2 || !proto.Equal(service.gets[1], want) || !strings.Contains(got, "proof-a") ||
		!strings.Contains(got, "rev-api") {
		t.Fatalf("historical read: %s, %v", got, service.gets)
	}
}

func TestPlanOwnerAgreementAndAcceptedPlanAreIndependent(t *testing.T) {
	t.Parallel()
	table, service := planFixture(t)
	service.record.Plan = &v1.DeliveryPlan{Revision: 2, Version: 3, Reason: "owner accepted only the execution change"}
	body := callPlan(t, table, "plan_get", `{"contract":"agreement","part":"ownerBody"}`, false)
	plan := callPlan(t, table, "plan_get", `{"contract":"agreement","part":"plan","plan":2}`, false)
	if body != service.record.GetOwnerBody() || !strings.Contains(plan, service.record.Plan.GetReason()) ||
		len(service.gets) != 2 || !proto.Equal(service.gets[0], &v1.DeliveryGetRequest{Contract: "agreement"}) ||
		!proto.Equal(service.gets[1], &v1.DeliveryGetRequest{Contract: "agreement", Plan: 2}) {
		t.Fatalf("independent reads: %s, %s, %v", body, plan, service.gets)
	}
	callPlan(
		t,
		table,
		"plan_decide",
		`{"contract":"agreement","version":3,"plan":2,"reason":"retain unchanged work","action":"plan","proposed":{"changes":[{"id":"ui"}]}}`,
		false,
	)
	if len(service.decisions) != 1 ||
		!proto.Equal(service.decisions[0].GetProposed(), &v1.DeliveryPlan{Changes: []*v1.DeliveryChange{{Id: "ui"}}}) {
		t.Fatalf("id-only reference changed: %v", service.decisions)
	}
}

func TestPlanDecisionsReachTheDaemonFromBothToolTables(t *testing.T) {
	t.Parallel()
	table, s := planFixture(t)
	for _, server := range []*Server{table.Server(), table.StepServer()} {
		p, _ := servePipes(t, server)
		initialize(p)
		if read := p.tool(
			"plan_get",
			`{"contract":"agreement"}`,
		); read.isError ||
			!strings.Contains(read.text, "fingerprint") {
			t.Fatal(read)
		}
		for _, action := range []string{"plan", "begin", "accept", "reject", "ask", "revise", "judge"} {
			args := `{"contract":"agreement","version":3,"plan":5,"action":"` + action + `","reason":"keep the outcome"`
			switch action {
			case "begin", "accept", "reject":
				args += `,"pendingSeq":0`
			case "judge":
				args += `,"snapshot":"fingerprint","verdicts":[{"requirement":"R2","verdict":"holds","reason":"composed","runs":["proof-a"]}]`
			default:
				args += `,"body":"{}","proposed":{"changes":[{"id":"ui","owns":["R2"],"specification":"{}","after":[{"change":"api","reason":"schema"}]}]}`
			}
			got := p.tool("plan_decide", args+`}`)
			if action == "begin" {
				if !got.isError || !strings.Contains(got.text, "owner") {
					t.Fatalf("model accepted initial agreement: %+v", got)
				}
				continue
			}
			if got.isError || !strings.Contains(got.text, "agreement") || len(got.text) > 1000 {
				t.Fatalf("%s: %+v", action, got)
			}
		}
	}
	if len(s.decisions) != 12 {
		t.Fatalf("decisions = %v", s.decisions)
	}
	for _, req := range s.decisions {
		if req.GetCaller() != "" || req.GetVersion() != 3 || req.GetPlan() != 5 ||
			req.GetReason() != "keep the outcome" ||
			req.GetContract() != "agreement" {
			t.Fatalf("wrong identity or CAS: %v", req)
		}
	}
	for _, req := range s.decisions {
		if req.GetQuote() != "" || len(req.GetAccepting()) != 0 || req.GetPendingSeq() != 0 {
			t.Fatalf("invented assent: %v", req)
		}
	}
	args := `{"contract":"agreement","version":3,"plan":5,"reason":"answer","action":"accept","pendingSeq":9}`
	for _, ownerAction := range []string{args, strings.Replace(args, "accept", "reject", 1)} {
		if got := callPlan(t, table, "plan_decide", ownerAction, true); !strings.Contains(got, "owner") {
			t.Fatalf("pending action refusal: %s", got)
		}
	}
	for _, extra := range []string{`,"quote":"start now"`, `,"accepting":["discovery","Q4"]`} {
		got := callPlan(t, table, "plan_decide", strings.TrimSuffix(args, "}")+extra+"}", true)
		if !strings.Contains(got, "unknown field") {
			t.Fatalf("owner-only fields exposed: %s", got)
		}
	}
	if len(s.decisions) != 12 {
		t.Fatal("unverified owner attribution reached service")
	}
	s.refusal = errors.New("outstanding question")
	if got := callPlan(
		t,
		table,
		"plan_decide",
		strings.Replace(args, "accept", "plan", 1),
		true,
	); got != s.refusal.Error() || len(s.decisions) != 13 ||
		s.decisions[12].GetPendingSeq() != 9 {
		t.Fatalf("pending CAS: %s %v", got, s.decisions)
	}
	revise := s.decisions[4]
	if revise.GetBody() != "{}" || revise.GetProposed().GetChanges()[0].GetAfter()[0].GetReason() != "schema" {
		t.Fatal(revise)
	}
	judge := s.decisions[5]
	if judge.GetAction() != "judge" || judge.GetSnapshot() != "fingerprint" ||
		judge.GetVerdicts()[0].GetRuns()[0] != "proof-a" {
		t.Fatal(judge)
	}
}

func TestPlanToolsWithoutDelivery(t *testing.T) {
	t.Parallel()
	table, err := NewTable(nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, args string }{
		{"plan_get", `{"contract":"agreement"}`},
		{"plan_decide", `{"contract":"agreement","version":1,"plan":0,"action":"plan","reason":"ready"}`},
	} {
		if got := callPlan(
			t,
			table,
			tc.name,
			tc.args,
			true,
		); got != "delivery unavailable: there is no orreryd connection" {
			t.Errorf("%s: got %q", tc.name, got)
		}
	}
}

func TestPlanIndexIncludesEachKeyOnceInPageOrder(t *testing.T) {
	t.Parallel()
	table, _ := planFixture(t)
	got := callPlan(t, table, "plan_get", `{"contract":"agreement","part":"index"}`, false)
	want := `index: 6 of 6 from offset 0
requirement R1: unrelated claim
requirement R2 api: exact claim
change ui [proof timing unknown]
change api rev-api
decision 1 owner begin v0/p0
decision 2 director revise v0/p0: same result`
	if got != want {
		t.Errorf("index = %q, want %q", got, want)
	}
}

// A new session should see what ships together even when the Change has no incoming edges.
// The execution specification determines local proof timing, including for a contributor.
func TestPlanIndexShowsReleaseBoundary(t *testing.T) {
	t.Parallel()
	table, s := planFixture(t)
	change := s.record.Plan.Changes[0]
	change.Title = "Reversible voice trial"
	change.Reason = "Keep capture with opt-in and rollback.\nPrivate details."
	change.Owns = []string{"R7", "R8"}
	change.Contributes = []string{"R10"}
	change.Specification = `{"requirements":[
		{"id":"R7","item":{"capture":["private command"]}},
		{"id":"R8","item":{"afterRelease":true}},
		{"id":"R10","item":{"after_release":true}}
	]}`
	const args = `{"change":"ui","part":"index","offset":2,"limit":1}`
	got := callPlan(t, table, "plan_get", args, false)
	const want = "change ui [after-release proof R8,R10]: Reversible voice trial | Keep capture with opt-in and rollback."
	const header = "index: 1 of 6 from offset 2\n"
	const footer = "\noffset 3 continues"
	if got != header+want+footer {
		t.Errorf("release boundary = %q, want a single row %q", got, want)
	}

	// Replacement Changes preserve the measurements.
	s.record.Plan = &v1.DeliveryPlan{Revision: 6, Changes: []*v1.DeliveryChange{
		{Id: "trial", Owns: []string{"R7"}, Reason: strings.Repeat("声", itemTextCap+1),
			Specification: `{"requirements":[{"id":"R7","item":{}}]}`},
		{
			Id:            "report",
			Owns:          []string{"R8"},
			Contributes:   []string{"R10"},
			Reason:        "Score saved turns.",
			Specification: `{"requirements":[{"id":"R8","item":{"afterRelease":true}},{"id":"R10","item":{"afterRelease":true}}]}`,
		},
	}}
	got = callPlan(t, table, "plan_get", `{"contract":"agreement","part":"index","offset":2,"limit":2}`, false)
	if got != "index: 2 of 6 from offset 2\nchange trial | "+strings.Repeat("声", itemTextCap)+
		"…\nchange report [after-release proof R8,R10] | Score saved turns.\noffset 4 continues" {
		t.Errorf("revised boundary = %q", got)
	}
}

// The same Change can require a pre-use check and still have a later qualification.
// The index describes timing without deciding that the Change should split.
func TestPlanIndexPreservesRequiredGate(t *testing.T) {
	t.Parallel()
	table, s := planFixture(t)
	change := s.record.Plan.Changes[0]
	change.Title = "Restore backups"
	change.Reason = "Only a verified restore can authorize cutover."
	change.Specification = `{"requirements":[
		{"id":"R1","item":{"capture":["verify-restore"],"afterRelease":false}},
		{"id":"R2","item":{"afterRelease":true}}
	]}`
	got := callPlan(t, table, "plan_get", `{"contract":"agreement","part":"index","offset":2,"limit":1}`, false)
	if got != "index: 1 of 6 from offset 2\nchange ui [after-release proof R2]: Restore backups | "+
		change.Reason+"\noffset 3 continues" {
		t.Errorf("gated Change = %q", got)
	}
	detail := callPlan(t, table, "plan_get", `{"contract":"agreement","part":"change","key":"ui"}`, false)
	if !strings.Contains(detail, "verify-restore") {
		t.Errorf("missing gate in detail: %q", detail)
	}
}

func TestPlanToolRefusals(t *testing.T) {
	t.Parallel()
	table, s := planFixture(t)
	for _, args := range []string{`{}`, `{"change":"a","contract":"b"}`, `{"change":"a","part":"requirement"}`, `{"contract":"a","part":"bogus"}`, `{"contract":"a","part":"body","key":"R1"}`, `{"design":"a","part":"index","offset":-1}`} {
		callPlan(t, table, "plan_get", args, true)
	}
	base := `{"contract":"agreement","plan":0,"version":3,"action":"plan","reason":"ready"`
	for _, extra := range []string{`,"caller":"owner"`, `,"actor":"director"`, `,"proposed":{"unknown":true}`} {
		callPlan(t, table, "plan_decide", base+extra+`}`, true)
	}
	for _, args := range []string{strings.Replace(base, `"plan":0,`, "", 1), strings.Replace(base, "ready", " ", 1)} {
		callPlan(t, table, "plan_decide", args+`}`, true)
	}
	if len(s.gets) != 0 || len(s.decisions) != 0 {
		t.Fatalf("bad arguments reached daemon: %+v", s)
	}
	s.refusal = errors.New("stale plan: reread")
	got := callPlan(t, table, "plan_decide", base+`}`, true)
	if got != s.refusal.Error() || len(s.decisions) != 1 {
		t.Fatalf("refusal = %q, calls = %v", got, s.decisions)
	}
	if !mutatingTool("plan_decide") || mutatingTool("plan_get") {
		t.Error("plan_decide must finish its write on cancellation; plan_get must cancel")
	}
}

func TestPlanBeginOwnerMessage(t *testing.T) {
	table, service := planFixture(t)
	callPlan(
		t,
		table,
		"plan_decide",
		`{"contract":"agreement","version":3,"plan":5,"action":"begin","reason":"Explicit approval of the pair","ownerWords":"Start both."}`,
		false,
	)
	if len(service.decisions) != 1 || service.decisions[0].GetQuote() != "Start both." {
		t.Fatal(service.decisions)
	}
}

func TestPlanBlueprintProgress(t *testing.T) {
	t.Parallel()
	table, s := planFixture(t)
	const drawing = `{"id":"meter","revision":4,"title":"Peak hold",
		"references":[{"commit":"0123456789abcdef0123456789abcdef01234567","path":"art/peak.svg"}],
		"scenarios":[{"id":"burst","stimulus":"Play tone","expected":"Hold peak","simulated":"test tone",
			"requirements":["R2","R1"],"ownerJudgment":true},{"id":"decay","open":"Duration undecided"}],
		"clarifications":["Blue is illustrative"]}`
	s.record.Body = `{"repository":"/art","blueprints":[{"id":"other","revision":1,"title":"Elsewhere"},` + drawing + `]}`
	s.record.OwnerBody = `{"blueprints":[{"id":"meter","revision":2,"title":"Original pin"}]}`
	s.record.Requirements[1].Verdict = &v1.DeliveryVerdict{Requirement: "R2", Verdict: "fails"}
	for _, tc := range []struct {
		args  string
		wants []string
	}{
		{`{"design":"design-a"}`, []string{"2 Blueprints", "1 defined", "1 open"}},
		{`{"design":"design-a","part":"index"}`, []string{"blueprint meter r4", "Peak hold", "ownerBlueprint meter r2"}},
	} {
		got := callPlan(t, table, "plan_get", tc.args, false)
		for _, want := range tc.wants {
			if !strings.Contains(got, want) {
				t.Errorf("missing %q in %s", want, got)
			}
		}
		if strings.Contains(got, "peak.svg") || strings.Contains(got, "illustrative") {
			t.Errorf("reference detail in navigation: %s", got)
		}
	}

	const args = `{"change":"api","part":"blueprint","key":"meter","version":3,"plan":5,"snapshot":"frozen"}`
	got := callPlan(t, table, "plan_get", args, false)
	want := &v1.DeliveryGetRequest{Change: "api", Version: 3, Plan: 5, Snapshot: "frozen"}
	if !proto.Equal(s.gets[2], want) {
		t.Errorf("read wrong agreement or limited its proof: %v", s.gets[2])
	}
	assertBlueprintJSON(t, got, `{"version":3,"repository":"/art","blueprint":`+drawing+`,"progress":[
		{"id":"burst","definition":"defined","ownerObserved":false,"verification":[
			{"requirement":"R2","applicable":1,"historical":1,"verdict":"fails"},
			{"requirement":"R1","applicable":0,"historical":0}]},
		{"id":"decay","definition":"open"}]}`)
	owner := callPlan(t, table, "plan_get", `{"contract":"agreement","part":"ownerBlueprint","key":"meter"}`, false)
	assertBlueprintJSON(t, owner, `{"version":1,"blueprint":{"id":"meter","revision":2,"title":"Original pin"}}`)
	page := callPlan(t, table, "plan_get", strings.TrimSuffix(args, "}")+`,"offset":10,"limit":20}`, false)
	if !strings.HasPrefix(page, got[10:30]) || !strings.Contains(page, "offset 30 continues") {
		t.Errorf("bad blueprint page: %s", page)
	}
}

func TestPlanBlueprintObservation(t *testing.T) {
	t.Parallel()
	table, s := planFixture(t)
	s.record.Body = `{"blueprints":[{"id":"meter","scenarios":[
		{"id":"burst","ownerJudgment":true},{"id":"other"}]}]}`
	s.record.Snapshot = "release.new"
	s.record.Decisions = []*v1.DeliveryDecision{{Actor: "owner", Action: "accept", Snapshot: "release.old"}}
	const args = `{"contract":"agreement","part":"blueprint","key":"meter"}`
	got := callPlan(t, table, "plan_get", args, false)
	if !strings.Contains(got, `"ownerObserved":true`) || strings.Count(got, "ownerObserved") != 1 {
		t.Errorf("missing or misplaced observation: %s", got)
	}
	s.record.Decisions = append(s.record.Decisions, &v1.DeliveryDecision{
		Actor: "owner", Action: "reject", Snapshot: "release.new",
	})
	if got = callPlan(t, table, "plan_get", args, false); !strings.Contains(got, `"ownerObserved":false`) {
		t.Errorf("later rejection ignored: %s", got)
	}
	s.record.Decisions = s.record.Decisions[:1]
	s.record.Snapshot = "replacement.new"
	if got = callPlan(t, table, "plan_get", args, false); !strings.Contains(got, `"ownerObserved":false`) {
		t.Errorf("observation carried to another release: %s", got)
	}
}

func assertBlueprintJSON(t *testing.T, got, want string) {
	t.Helper()
	var actual, expected any
	if err := json.Unmarshal([]byte(got), &actual); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestPlanBlueprintMissing(t *testing.T) {
	t.Parallel()
	table, s := planFixture(t)
	callPlan(t, table, "plan_get", `{"contract":"agreement","part":"blueprint"}`, true)
	if len(s.gets) != 0 {
		t.Fatal("missing key reached delivery")
	}
	s.record.Body = `{"blueprints":[{"id":"new","revision":1}]}`
	for _, args := range []string{
		`{"contract":"agreement","part":"ownerBlueprint","key":"new"}`,
		`{"contract":"agreement","part":"blueprint","key":"unknown"}`,
	} {
		if got := callPlan(t, table, "plan_get", args, true); !strings.Contains(got, "part index") {
			t.Errorf("bad missing key response: %s", got)
		}
	}
}

func TestPlanBlueprintUnreadableAgreement(t *testing.T) {
	t.Parallel()
	table, s := planFixture(t)
	s.record.Body = "{"
	for _, tc := range []struct {
		args, want string
		fail       bool
	}{
		{`{"contract":"agreement"}`, "version=3", false},
		{`{"contract":"agreement","part":"index"}`, "blueprint index unavailable", false},
		{`{"contract":"agreement","part":"blueprint","key":"peak"}`, "read Blueprint agreement", true},
	} {
		if got := callPlan(t, table, "plan_get", tc.args, tc.fail); !strings.Contains(got, tc.want) {
			t.Errorf("expected %q, got %s", tc.want, got)
		}
	}
}

func TestPlanGetPinnedFile(t *testing.T) {
	t.Parallel()
	table, service := planFixture(t)
	for _, args := range []string{
		`{"change":"api","part":"reference","key":"terminal"}`,
		`{"change":"api","part":"reference","reference":0}`,
		`{"change":"api","part":"blueprint","key":"terminal","reference":0}`,
	} {
		callPlan(t, table, "plan_get", args, true)
	}
	if len(service.gets) != 0 {
		t.Fatal("forwarded ambiguous file selector")
	}
	body := callPlan(
		t,
		table,
		"plan_get",
		`{"change":"api","part":"reference","version":3,"key":"terminal","reference":0}`,
		false,
	)
	if body != "original" || len(service.gets) != 1 || service.gets[0].GetVersion() != 3 ||
		service.gets[0].GetReference().GetBlueprint() != "terminal" ||
		service.gets[0].GetReference().Index == nil {
		t.Fatal("lost pinned reference")
	}
}

func TestPlanGetImage(t *testing.T) {
	t.Parallel()
	table, service := planFixture(t)
	service.image = []byte("\x89PNG\r\n\x1a\n...")
	result, err := table.Call(
		t.Context(),
		"plan_get",
		json.RawMessage(`{"change":"api","part":"reference","key":"card","reference":0}`),
	)
	if err != nil || result.IsError || len(result.Content) != 1 || result.Content[0].Type != "image" ||
		result.Content[0].MIMEType != "image/png" ||
		string(result.Content[0].Data) != string(service.image) {
		t.Fatalf("missing image: %v %v", result, err)
	}
}

func TestPlanDecisionSchemaAndDecoderAgree(t *testing.T) {
	t.Parallel()
	table, service := planFixture(t)
	tool, ok := table.Lookup("plan_decide")
	if !ok {
		t.Fatal("missing plan_decide")
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	want := []any{"plan", "begin", "revise", "ask", "accept", "reject", "retry_start", "judge", "assess"}
	if !reflect.DeepEqual(schema.Properties["action"].Enum, want) {
		t.Errorf("action choices = %v", schema.Properties["action"].Enum)
	}
	item := schema.Properties["verdicts"].Items
	if !reflect.DeepEqual(item.Required, []string{"requirement", "verdict", "reason"}) ||
		!reflect.DeepEqual(item.Properties["verdict"].Enum, []any{"holds", "fails", "undetermined"}) {
		t.Errorf("verdict shape = %v", item)
	}
	const base = `{"contract":"agreement","version":3,"plan":5,"reason":"compare",`
	for _, tc := range []struct{ body, field string }{
		{`"action":"approve"`, "action"},
		{`"action":"ask","action":"begin","ownerWords":"yes"`, "action"},
		{`"action":"ask","Action":"begin","ownerWords":"yes"`, "Action"},
		{`"action":"judge","verdicts":[{"requirement":"R1","reason":"checked","verdict":"pass"}]`, "verdict"},
		{`"action":"judge","verdicts":[{"requirement":"R1","verdict":"undetermined"}]`, "reason"},
		{`"action":"judge","verdicts":[{"requirement":"R1","reason":"checked","verdict":"holds"}]`, "runs"},
	} {
		result, err := table.Call(t.Context(), "plan_decide", json.RawMessage(base+tc.body+"}"))
		if err != nil || !result.IsError || !strings.Contains(result.Content[0].Text, tc.field) {
			t.Errorf("expected correction naming %s, got %+v, %v", tc.field, result, err)
		}
	}
	if len(service.decisions) != 0 {
		t.Fatal("invalid decisions reached service")
	}
	for _, body := range []string{
		`"action":"assess","body":"{}"`,
		`"action":"judge","verdicts":[{"requirement":"R1","verdict":"undetermined","reason":"no run"}]`,
	} {
		callPlan(t, table, "plan_decide", base+body+"}", false)
	}
}

func TestDirectorAssessmentKeepsReasonsInTheAnswer(t *testing.T) {
	t.Parallel()
	table, service := planFixture(t)
	tool, _ := table.Lookup("plan_decide")
	var schema jsonschema.Schema
	if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	for _, key := range schema.Required {
		if key == "reason" {
			t.Error("the tool forces an extra explanation of a proof assessment")
		}
	}
	const base = `{"contract":"agreement","version":3,"plan":5,"pendingSeq":7,`
	const body = `{"request":"a1","answer":{"reason":"The selected observation matches the released build."}}`
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	callPlan(t, table, "plan_decide", base+`"action":"assess","body":`+string(encoded)+`}`, false)
	for _, action := range []string{"plan", "judge", "retry_start"} {
		got := callPlan(t, table, "plan_decide", base+`"action":"`+action+`"}`, true)
		if !strings.Contains(got, "reason") {
			t.Fatalf("%s missing reason: %s", action, got)
		}
	}
	if len(service.decisions) != 1 {
		t.Fatal(service.decisions)
	}
	got := service.decisions[0]
	if got.GetReason() != "" || got.GetBody() != body || got.GetAction() != "assess" || got.GetPendingSeq() != 7 {
		t.Fatal(got)
	}
}

func TestPlanGetProgress(t *testing.T) {
	t.Parallel()
	table, s := planFixture(t)
	text := callPlan(t, table, "plan_get", `{"change":"api","part":"progress","limit":1}`, false)
	if !strings.Contains(text, "T2 waits on T7") || strings.Contains(text, "T4 ready") || len(s.gets) != 1 ||
		!s.gets[0].Progress {
		t.Fatalf("unexpected live page %s", text)
	}
	args := planGetArgs{Change: "api", Part: "progress"}
	if _, err := args.request(); err != nil {
		t.Fatalf("live progress: %v", err)
	}
	for _, a := range []planGetArgs{
		{Contract: "c", Part: "progress"}, {Design: "d", Part: "progress"},
		{Change: "api", Part: "progress", Plan: 1}, {Change: "api", Part: "progress", Snapshot: "old"},
		{Change: "api", Part: "progress", Version: 1}, {Change: "api", Part: "progress", Key: "api"},
	} {
		if _, err := a.request(); err == nil {
			t.Errorf("mixed progress with other selection: %+v", a)
		}
	}
}
