package enginehost

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// releaseScope is the one candidate every claim of a release review shares.
func releaseScope() *v1.ProofRecord_Scope {
	return &v1.ProofRecord_Scope{Change: "yes", Repository: "repo", Candidate: "tip"}
}

// releaseClaimFor binds a joint applicability request for one release obligation, with its own observation and the
// cited expectation the review judges.
func releaseClaimFor(obligation, member string) ReleaseClaim {
	scope := releaseScope()
	receiver := &v1.ProofRecord_Consumer{
		ConsumerId: "release/" + obligation, Obligation: obligation, Phase: "check",
		Slot: proto.Uint32(0), Scope: scope,
	}
	exp := &proof.Record{
		Id:    "release/" + obligation + "/expectation",
		Scope: scope,
		Payload: &v1.ProofRecord_Expectation_{
			Expectation: &v1.ProofRecord_Expectation{
				Consumer: receiver, Witness: obligation, Member: member, Assertion: obligation + " holds",
			},
		},
	}
	obs := &proof.Record{Id: obligation + "-obs", Scope: scope, Payload: &v1.ProofRecord_Observation_{
		Observation: &v1.ProofRecord_Observation{
			ManifestId: obligation + "-manifest",
			AttemptId:  obligation + "-attempt",
		},
	}}
	req := &proof.Record{
		Id: "apply-" + obligation, RequestId: "apply-" + obligation, Actor: "session", Scope: scope,
		Reason: "Judge this member independently for the receiving obligation.",
		Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Receiver: receiver,
			Operation: &v1.ProofRecord_Request_Applicability{Applicability: &v1.ProofRecord_Applicability{
				Source:             receiver,
				ObservationId:      obs.Id,
				SourceManifestId:   obligation + "-manifest",
				ReceiverManifestId: obligation + "-manifest",
				Required: &v1.ProofRecord_Coverage{
					Kind:    "member",
					Basis:   obligation,
					Members: []string{member},
				},
			}},
		}},
	}
	return ReleaseClaim{Judgment: proof.Judgment{Request: req, Citations: []*proof.Record{exp, obs}}, Expectation: exp}
}

type releaseFixture struct {
	model  ProofModel
	probe  *assessProbe
	brief  ReleaseBrief
	claims []ReleaseClaim
}

func newReleaseFixture(answer string) *releaseFixture {
	probe := &assessProbe{answer: answer}
	var access proof.Access
	access.Principal.ID = "session"
	return &releaseFixture{
		model: ProofModel{
			Steps: probe, Reader: probe, Access: access,
			Start: StepStart{Epic: "yes", Caller: store.EpicCaller{Session: "session"}},
		},
		probe: probe,
		brief: ReleaseBrief{
			Design:        "greeting",
			Contract:      "C1",
			Original:      "C1 v1 plan 1",
			Effective:     "C1 v1 plan 1",
			Authorized:    "C1 v1 plan 1",
			Requirements:  []ReleaseRequirement{{ID: "R1", Claim: "The program prints hello."}},
			Change:        "yes",
			Repository:    "repo",
			Candidate:     "tip",
			Origin:        "origin-head",
			Tip:           "tip",
			AgreementBase: "agreed",
			ExecutionBase: "base",
			Target:        "refs/heads/main",
			Steps: []ReleaseStep{
				{Step: "1 Fast-forward main", Target: "origin, branch main", Undo: "Push a revert"},
			},
			Authority:   "pin",
			Director:    "session",
			BeforeAfter: "baseline TestGreeting FAIL; candidate TestGreeting PASS",
			Duties: []ReleaseDuty{
				{Name: "conformance", MustNot: []string{"The candidate does something the agreement did not ask for."}},
				{Name: "release", MustNot: []string{"Publishing carries a danger the agreement did not anticipate."}},
			},
		},
		claims: []ReleaseClaim{
			releaseClaimFor("accepted-claim", "accepted-claim"),
			releaseClaimFor("greeting-test", "greeting-test"),
		},
	}
}

func (f *releaseFixture) review(t *testing.T) ([]ReleaseVerdict, error) {
	t.Helper()
	return f.model.ReviewRelease(t.Context(), f.brief, f.claims)
}

const releaseClean = `{"status":"done","reason":"The integrated greeting is ready to publish.",` +
	`"challenges":[` +
	`{"source":"agreement","duty":"conformance","challenge":"Does greeting() return hello?","finding":"greeting.go returns hello at tip","blocking":false,"claims":[1,2]},` +
	`{"source":"risk","duty":"conformance","challenge":"Is anything unsafe or expensive?","finding":"Only a constant and an example changed","blocking":false,"claims":[]},` +
	`{"source":"destination","duty":"release","challenge":"Is main a fast-forward with an undo?","finding":"origin-head is an ancestor of tip","blocking":false,"claims":[]},` +
	`{"source":"before-after","duty":"conformance","challenge":"Did TestGreeting fail before and pass after?","finding":"baseline failed, candidate passed","blocking":false,"claims":[2]}],` +
	`"claims":[` +
	`{"index":1,"action":"SUCCEEDED","basis":"accepted-claim-manifest covers the claim","reason":"same reviewed manifest",` +
	`"execution":"SUCCEEDED","assertion":"SUCCEEDED","executionReason":"accepted-claim-obs exited 0",` +
	`"assertionReason":"accepted-claim holds","reviewUncertainties":[]},` +
	`{"index":2,"action":"SUCCEEDED","basis":"greeting-test-manifest covers TestGreeting","reason":"same reviewed manifest",` +
	`"execution":"SUCCEEDED","assertion":"SUCCEEDED","executionReason":"greeting-test-obs exited 0",` +
	`"assertionReason":"TestGreeting passed","reviewUncertainties":[]}]}`

// editRelease returns releaseClean with edit applied to its decoded form.
func editRelease(t *testing.T, edit func(map[string]any)) string {
	t.Helper()
	var answer map[string]any
	if err := json.Unmarshal([]byte(releaseClean), &answer); err != nil {
		t.Fatal(err)
	}
	edit(answer)
	data, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func answerList(answer map[string]any, key string) []any {
	list, ok := answer[key].([]any)
	if !ok {
		panic("missing list in release test fixture: " + key)
	}
	return list
}

func claimAnswer(answer map[string]any, i int) map[string]any {
	item, ok := answerList(answer, "claims")[i].(map[string]any)
	if !ok {
		panic("expected an object in the test fixture")
	}
	return item
}

func challengeAnswer(answer map[string]any, i int) map[string]any {
	item, ok := answerList(answer, "challenges")[i].(map[string]any)
	if !ok {
		panic("expected an object in the test fixture")
	}
	return item
}

// One read-only verifier start reviews the integrated candidate and judges both release claims, each bound to its own
// request, receiver, observation and expectation.
func TestReleaseReviewJudgesEveryClaimInOneStart(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(releaseClean)
	verdicts, err := f.review(t)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.probe.starts) != 1 || len(verdicts) != 2 {
		t.Fatalf("want one start and two verdicts, got %d starts and %d verdicts", len(f.probe.starts), len(verdicts))
	}
	start := f.probe.starts[0]
	if !start.ReadOnly || !start.Unjudged || start.Caller != (store.EpicCaller{}) {
		t.Fatalf("release review must be an unjudged read-only step owned by the engine: %+v", start)
	}
	for _, want := range []string{
		"overall release decision in reason", releaseReviewMarker, "Compare both exact manifests", "Judge execution separately", "reviewUncertainties",
		"Snapshot snap index ", `"beforeAfter":"baseline TestGreeting FAIL; candidate TestGreeting PASS"`,
		`"origin":"origin-head"`, `"target":"refs/heads/main"`, `"undo":"Push a revert"`, "2026-12-17",
	} {
		if !strings.Contains(start.Prompt, want) {
			t.Errorf("release prompt lacks %q", want)
		}
	}
	if strings.Count(start.Prompt, proof.PageRule(f.brief.Change)) != 1 {
		t.Error("release reviewer needs one continuation rule")
	}
	if !strings.HasSuffix(start.Prompt, "\nEvidence null") {
		t.Fatalf("release prompt must close with no inline evidence:\n%s", start.Prompt)
	}
	lines := strings.Split(start.Prompt, "\n")
	for i, c := range f.claims {
		at := slices.Index(lines, "Claim "+string(rune('1'+i))+` expectation "`+c.Expectation.Id+`"`)
		if at < 0 || at+2 >= len(lines) || !strings.HasPrefix(lines[at+1], "Request ") ||
			!strings.HasPrefix(lines[at+2], "Citations ") || !strings.Contains(lines[at+1], c.Judgment.Request.Id) {
			t.Fatalf("claim %d is not presented as its expectation, request and citations:\n%s", i+1, start.Prompt)
		}
	}
	for i, v := range verdicts {
		c := f.claims[i]
		receiver := c.Judgment.Request.GetRequest().Receiver
		if v.Err != nil || v.Decision.State != proofIntact ||
			v.Decision.GetDecision().GetRequestRecordId() != c.Judgment.Request.Id ||
			!proto.Equal(v.Decision.GetDecision().GetApplicability().GetReceiver(), receiver) ||
			!strings.HasPrefix(v.Decision.Reason, "same reviewed manifest") ||
			!strings.Contains(v.Decision.Reason, "The integrated greeting is ready to publish.") ||
			!strings.Contains(v.Decision.Reason, "[before-after] Did TestGreeting fail before and pass after?") {
			t.Fatalf("claim %d decision: %v %v", i+1, v.Decision, v.Err)
		}
		member := c.Expectation.GetExpectation().Member
		for name, verdict := range map[string]*v1.ProofRecord_Verdict{
			"execution": v.Verdicts.GetExecution(), "assertion": v.Verdicts.GetAssertion(),
		} {
			if verdict.GetOutcome() != proofIntact || len(verdict.GetUncertainties()) != 0 ||
				!slices.Equal(verdict.GetMembers(), []string{member}) ||
				!slices.Equal(verdict.GetExpectationIds(), []string{c.Expectation.Id}) ||
				!slices.Equal(
					verdict.GetObservationIds(),
					[]string{c.Judgment.Request.GetRequest().GetApplicability().ObservationId},
				) {
				t.Errorf("claim %d %s verdict: %v", i+1, name, verdict)
			}
		}
		if !proto.Equal(v.Verdicts.GetReceiver(), receiver) {
			t.Errorf("claim %d verdicts went to another receiver", i+1)
		}
	}
}

// A reviewer refusal is a completed review: the blocking finding stays on the claim it names as an unresolved doubt
// and a failed assertion, so release cannot use it, while the sibling keeps its own clean verdict.
func TestReleaseReviewCarriesBlockingFindings(t *testing.T) {
	t.Parallel()
	answer := editRelease(t, func(a map[string]any) {
		ch := challengeAnswer(a, 2)
		ch["blocking"], ch["claims"] = true, []int{2}
		ch["finding"] = "origin moved past the reviewed head"
		c := claimAnswer(a, 1)
		c["assertion"] = "FAILED"
		c["reviewUncertainties"] = []string{"origin moved past the reviewed head"}
	})
	f := newReleaseFixture(answer)
	verdicts, err := f.review(t)
	if err != nil {
		t.Fatal(err)
	}
	if verdicts[0].Err != nil || !cleanVerdict(verdicts[0].Verdicts.GetAssertion()) {
		t.Fatalf("the unaffected claim lost its verdict: %v", verdicts[0])
	}
	refused := verdicts[1]
	if refused.Err != nil || refused.Verdicts.GetAssertion().GetOutcome() != v1.ProofRecord_OUTCOME_FAILED ||
		!slices.Equal(
			refused.Verdicts.GetAssertion().GetUncertainties(),
			[]string{"origin moved past the reviewed head"},
		) ||
		!strings.Contains(refused.Decision.Reason, "blocking claims [2]") {
		t.Fatalf("the refusal did not reach its claim: %v", refused)
	}
}

// A blocking finding on a claim judged as clean success contradicts itself. That claim alone is refused.
func TestReleaseReviewRefusesContradictedSuccess(t *testing.T) {
	t.Parallel()
	answer := editRelease(t, func(a map[string]any) {
		ch := challengeAnswer(a, 1)
		ch["blocking"], ch["claims"] = true, []int{2}
	})
	f := newReleaseFixture(answer)
	verdicts, err := f.review(t)
	if err != nil {
		t.Fatal(err)
	}
	if verdicts[0].Err != nil || verdicts[0].Verdicts == nil {
		t.Fatalf("the unaffected claim was refused: %v", verdicts[0])
	}
	if !errors.Is(verdicts[1].Err, proof.ErrInvalid) || verdicts[1].Decision != nil || verdicts[1].Verdicts != nil {
		t.Fatalf("accepted a clean success under its own blocking finding: %v", verdicts[1])
	}
}

// Missing applicability for one claim records no verdict for it, as AssessProof does.
func TestReleaseReviewMissingCoverageRecordsNoVerdict(t *testing.T) {
	t.Parallel()
	answer := editRelease(t, func(a map[string]any) {
		c := claimAnswer(a, 0)
		c["action"], c["execution"], c["assertion"] = "MISSING", "MISSING", "MISSING"
		c["reason"] = "claims manifest differs in toolchain"
	})
	f := newReleaseFixture(answer)
	verdicts, err := f.review(t)
	if err != nil {
		t.Fatal(err)
	}
	first := verdicts[0]
	if first.Err != nil || first.Verdicts != nil || first.Decision.State != proofMissing ||
		!slices.Contains(first.Decision.Uncertainties, "claims manifest differs in toolchain") {
		t.Fatalf("missing coverage: %v", first)
	}
	if verdicts[1].Err != nil || verdicts[1].Verdicts == nil {
		t.Fatalf("sibling lost its verdict: %v", verdicts[1])
	}
	// Coverage refused with a verdict anyway is malformed for that claim.
	answer = editRelease(t, func(a map[string]any) {
		c := claimAnswer(a, 0)
		c["action"] = "MISSING"
	})
	verdicts, err = newReleaseFixture(answer).review(t)
	if err != nil || !errors.Is(verdicts[0].Err, proof.ErrInvalid) || verdicts[1].Err != nil {
		t.Fatalf("accepted a verdict without applicability: %v %v", verdicts, err)
	}
}

// An incomplete review grants nothing to any claim.
func TestReleaseReviewRejectsIncompleteReviews(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(map[string]any){
		"not done":     func(a map[string]any) { a["status"] = "working" },
		"blank reason": func(a map[string]any) { a["reason"] = " " },
		"no destination": func(a map[string]any) {
			a["challenges"] = slices.Delete(answerList(a, "challenges"), 2, 3)
		},
		"unknown source":    func(a map[string]any) { challengeAnswer(a, 1)["source"] = "style" },
		"blank challenge":   func(a map[string]any) { challengeAnswer(a, 0)["challenge"] = "" },
		"blank finding":     func(a map[string]any) { challengeAnswer(a, 3)["finding"] = "\t" },
		"challenge claim 3": func(a map[string]any) { challengeAnswer(a, 0)["claims"] = []int{1, 3} },
		"blocking nothing":  func(a map[string]any) { challengeAnswer(a, 1)["blocking"] = true },
		"missing claim":     func(a map[string]any) { a["claims"] = answerList(a, "claims")[:1] },
		"duplicate claim":   func(a map[string]any) { claimAnswer(a, 1)["index"] = 1 },
		"claim index 3":     func(a map[string]any) { claimAnswer(a, 1)["index"] = 3 },
		"no claim list":     func(a map[string]any) { delete(a, "claims") },
		"unknown duty":      func(a map[string]any) { challengeAnswer(a, 1)["duty"] = "style" },
		"no duty":           func(a map[string]any) { delete(challengeAnswer(a, 0), "duty") },
		"duty unanswered":   func(a map[string]any) { challengeAnswer(a, 2)["duty"] = "conformance" },
	} {
		f := newReleaseFixture(editRelease(t, edit))
		verdicts, err := f.review(t)
		if !errors.Is(err, proof.ErrInvalid) || verdicts != nil {
			t.Errorf("%s: accepted %v %v", name, verdicts, err)
		}
	}
	for name, edit := range map[string]func(map[string]any){
		"blank claim reason":  func(a map[string]any) { claimAnswer(a, 0)["reason"] = "" },
		"blank basis":         func(a map[string]any) { claimAnswer(a, 0)["basis"] = "" },
		"missing doubts":      func(a map[string]any) { delete(claimAnswer(a, 0), "reviewUncertainties") },
		"unknown outcome":     func(a map[string]any) { claimAnswer(a, 0)["assertion"] = "PASSED" },
		"blank verdict doubt": func(a map[string]any) { claimAnswer(a, 0)["reviewUncertainties"] = []string{" "} },
	} {
		f := newReleaseFixture(editRelease(t, edit))
		verdicts, err := f.review(t)
		if err != nil || !errors.Is(verdicts[0].Err, proof.ErrInvalid) || verdicts[0].Decision != nil ||
			verdicts[1].Err != nil {
			t.Errorf("%s: %v %v", name, verdicts, err)
		}
	}
	// A claim whose request already lists unresolved inputs can only be MISSING.
	f := newReleaseFixture(releaseClean)
	f.claims[0].Judgment.Request.Uncertainties = []string{"missing toolchain inventory"}
	verdicts, err := f.review(t)
	if err != nil || !errors.Is(verdicts[0].Err, proof.ErrInvalid) {
		t.Fatalf("accepted success over unresolved request gaps: %v %v", verdicts, err)
	}
}

// The host binds every claim, the shared candidate and the brief before any model starts.
func TestReleaseReviewBindsClaimsBeforeAsking(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*releaseFixture){
		"specialist on another candidate": func(f *releaseFixture) {
			f.brief.EpicReviews = []ReleaseEpicReview{{Name: "budget", Step: "specialist", Revision: "old", Verdict: "holds"}}
		},
		"specialist without a step": func(f *releaseFixture) {
			f.brief.EpicReviews = []ReleaseEpicReview{{Name: "budget", Revision: f.brief.Candidate, Verdict: "holds"}}
		},
		"specialist with a gap": func(f *releaseFixture) {
			f.brief.EpicReviews = []ReleaseEpicReview{{Name: "budget", Step: "specialist", Revision: f.brief.Candidate, Verdict: "gap"}}
		},
		"no claims": func(f *releaseFixture) { f.claims = nil },
		"same obligation twice": func(f *releaseFixture) {
			f.claims[1] = releaseClaimFor("accepted-claim", "accepted-claim")
		},
		"other candidate": func(f *releaseFixture) {
			scope := releaseScope()
			scope.Candidate = "other"
			f.claims[1].Judgment.Request.Scope = scope
		},
		"uncited expectation": func(f *releaseFixture) {
			f.claims[0].Expectation = proto.CloneOf(f.claims[0].Expectation)
			f.claims[0].Expectation.Id = "other"
		},
		"brief for another Change":    func(f *releaseFixture) { f.brief.Change = "no" },
		"brief for another candidate": func(f *releaseFixture) { f.brief.Candidate = "old-tip" },
		"no duties":                   func(f *releaseFixture) { f.brief.Duties = nil },
		"unnamed duty":                func(f *releaseFixture) { f.brief.Duties[0].Name = " " },
		"duty twice":                  func(f *releaseFixture) { f.brief.Duties[1] = f.brief.Duties[0] },
		"duty with nothing to check":  func(f *releaseFixture) { f.brief.Duties[1].MustNot = nil },
	} {
		f := newReleaseFixture(releaseClean)
		mutate(f)
		verdicts, err := f.review(t)
		if !errors.Is(err, proof.ErrInvalid) || verdicts != nil || len(f.probe.starts) != 0 {
			t.Errorf("%s: %v %v starts=%d", name, verdicts, err, len(f.probe.starts))
		}
	}
	f := newReleaseFixture(releaseClean)
	f.claims[1].Judgment.Request.Actor = "someone else"
	if _, err := f.review(t); !errors.Is(err, proof.ErrForbidden) || len(f.probe.starts) != 0 {
		t.Fatalf("unbound actor: %v starts=%d", err, len(f.probe.starts))
	}
}

// The return schema asks for every challenge source and a full per-claim judgment, and nothing at the top level that
// could blur one claim's doubts into another's.
func TestReleaseReviewReturnSchema(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(releaseClean)
	if _, err := f.review(t); err != nil {
		t.Fatal(err)
	}
	schema := f.probe.starts[0].Schema
	if err := validateReturn(schema, json.RawMessage(releaseClean)); err != nil {
		t.Fatal(err)
	}
	for name, answer := range map[string]string{
		"top-level uncertainties": editRelease(t, func(a map[string]any) { a["uncertainties"] = []string{} }),
		"unknown source":          editRelease(t, func(a map[string]any) { challengeAnswer(a, 0)["source"] = "style" }),
		"unknown action":          editRelease(t, func(a map[string]any) { claimAnswer(a, 0)["action"] = "FAILED" }),
		"claim doubts not array": editRelease(t, func(a map[string]any) {
			claimAnswer(a, 0)["reviewUncertainties"] = "doubt"
		}),
		"extra claim field": editRelease(t, func(a map[string]any) { claimAnswer(a, 0)["uncertainties"] = []string{} }),
		"missing claims":    editRelease(t, func(a map[string]any) { delete(a, "claims") }),
		"unknown duty":      editRelease(t, func(a map[string]any) { challengeAnswer(a, 0)["duty"] = "style" }),
		"challenge no duty": editRelease(t, func(a map[string]any) { delete(challengeAnswer(a, 0), "duty") }),
	} {
		if validateReturn(schema, json.RawMessage(answer)) == nil {
			t.Errorf("schema accepted %s", name)
		}
	}
	var parsed struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal([]byte(schema), &parsed); err != nil {
		t.Fatal(err)
	}
	want := []string{"status", "reason", "challenges", "claims"}
	if got := slices.Sorted(slices.Values(parsed.Required)); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
		t.Fatalf("schema requires %v, want %v", got, want)
	}
}

// A reviewer from the Change's own roster, such as a contract-layer specialist, is a duty of the integrated review: it
// reaches the prompt and the return schema, and a review that answers none of its challenges is refused, naming the
// duty and the reviewer step. Answering it completes the review.
func TestReleaseReviewCoversEveryDuty(t *testing.T) {
	t.Parallel()
	specialist := ReleaseDuty{
		Name:   "query_cost",
		Must:   []string{"Every new query is bounded by an index."},
		Prompt: "You review query plans.",
	}
	f := newReleaseFixture(releaseClean)
	f.brief.Duties = append(f.brief.Duties, specialist)
	verdicts, err := f.review(t)
	if !errors.Is(err, proof.ErrInvalid) || verdicts != nil || len(f.probe.starts) != 1 {
		t.Fatalf("accepted a review that left query_cost unanswered: %v %v", verdicts, err)
	}
	start := f.probe.starts[0]
	for _, want := range []string{
		`"name":"query_cost"`, `"Every new query is bounded by an index."`, `"You review query plans."`,
	} {
		if !strings.Contains(start.Prompt, want) {
			t.Errorf("release prompt lacks the specialist's %s", want)
		}
	}
	if !strings.Contains(err.Error(), "query_cost") || !strings.Contains(err.Error(), start.ID) {
		t.Fatalf("the refusal names neither the unanswered duty nor the reviewer step: %v", err)
	}
	answered := editRelease(t, func(a map[string]any) {
		a["challenges"] = append(answerList(a, "challenges"), map[string]any{
			"source": "risk", "duty": "query_cost", "challenge": "Is every new query bounded?",
			"finding": "No query changed", "blocking": false, "claims": []int{},
		})
	})
	if err = validateReturn(start.Schema, json.RawMessage(answered)); err != nil {
		t.Fatalf("schema refused a challenge for the specialist's duty: %v", err)
	}
	f = newReleaseFixture(answered)
	f.brief.Duties = append(f.brief.Duties, specialist)
	verdicts, err = f.review(t)
	if err != nil || len(verdicts) != 2 || verdicts[0].Err != nil || verdicts[1].Err != nil {
		t.Fatalf("a review answering every duty was refused: %v %v", verdicts, err)
	}
	if !strings.Contains(verdicts[0].Decision.Reason, "No query changed (query_cost)") {
		t.Fatalf("the specialist's finding is not attributed to its duty: %s", verdicts[0].Decision.Reason)
	}
}

// At release the execution base is the candidate itself, so the instructed comparison runs from the agreement's base.
func TestReleaseReviewComparesFromTheAgreementBase(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(releaseClean)
	if _, err := f.review(t); err != nil {
		t.Fatal(err)
	}
	prompt := f.probe.starts[0].Prompt
	if !strings.Contains(prompt, "from agreementBase to candidate") ||
		strings.Contains(prompt, "executionBase to candidate") {
		t.Fatalf("release prompt does not compare the agreement base with the candidate:\n%s", prompt)
	}
}

// Each check the selection skipped before any diff existed reaches the reviewer as its own brief entry with its reason,
// with the instruction to judge it against the actual diff under the owner's words. A brief with no skips prompts as it
// always has.
func TestReleaseReviewBriefsEachSkip(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(releaseClean)
	if _, err := f.review(t); err != nil {
		t.Fatal(err)
	}
	if prompt := f.probe.starts[0].Prompt; strings.Contains(prompt, `"skips"`) ||
		strings.Contains(prompt, releaseSkipInstruction) {
		t.Fatalf("a review with no skips was told of skips:\n%s", prompt)
	}
	f = newReleaseFixture(releaseClean)
	f.brief.Skips = []kinds.PlannedSkip{{
		Kind: kinds.SkippedGate, Name: "check", Reason: "nothing it checks shifts", By: "planner turn 2 (step s)",
	}}
	if _, err := f.review(t); err != nil {
		t.Fatal(err)
	}
	prompt := f.probe.starts[0].Prompt
	for _, want := range []string{
		`"skips":[{"kind":"gate","name":"check","reason":"nothing it checks shifts","by":"planner turn 2 (step s)"}]`,
		releaseSkipInstruction, "2026-12-17",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("release prompt lacks %q", want)
		}
	}
}

// A refused review keeps what the reviewer found readable: the error names the defect and the reviewer step, for the
// whole review and for a single claim.
func TestReleaseReviewNamesTheDefectAndStep(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(editRelease(t, func(a map[string]any) { a["status"] = "working" }))
	_, err := f.review(t)
	if !errors.Is(err, proof.ErrInvalid) || !strings.Contains(err.Error(), f.probe.starts[0].ID) ||
		!strings.Contains(err.Error(), `"working"`) {
		t.Fatalf("incomplete review error: %v", err)
	}
	f = newReleaseFixture(editRelease(t, func(a map[string]any) {
		claimAnswer(a, 0)["basis"] = ""
		ch := challengeAnswer(a, 1)
		ch["blocking"], ch["claims"] = true, []int{2}
	}))
	verdicts, err := f.review(t)
	if err != nil {
		t.Fatal(err)
	}
	step := f.probe.starts[0].ID
	for i, want := range []string{"claim 1", "claim 2"} {
		got := verdicts[i].Err
		if !errors.Is(got, proof.ErrInvalid) || !strings.Contains(got.Error(), step) ||
			!strings.Contains(got.Error(), want) {
			t.Errorf("%s refusal: %v", want, got)
		}
	}
	if !strings.Contains(verdicts[1].Err.Error(), "blocking") {
		t.Fatalf("contradicted success does not say a blocking challenge names it: %v", verdicts[1].Err)
	}
}

// Every decision the integrated review produces names the reviewer step that judged it, distinct from the Director
// whose authority the request carries.
func TestReleaseReviewAttributesItsVerdictsToTheReviewerStep(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(editRelease(t, func(a map[string]any) {
		c := claimAnswer(a, 0)
		c["action"], c["execution"], c["assertion"] = "MISSING", "MISSING", "MISSING"
	}))
	verdicts, err := f.review(t)
	if err != nil {
		t.Fatal(err)
	}
	want := "Integrated release review step " + f.probe.starts[0].ID + ":"
	for i, v := range verdicts {
		if v.Err != nil || !strings.Contains(v.Decision.Reason, want) {
			t.Errorf("claim %d decision does not name its reviewer step: %v %v", i+1, v.Decision, v.Err)
		}
	}
}

func TestReleaseReviewCitesSpecialistOnEveryClaim(t *testing.T) {
	t.Parallel()
	f := newReleaseFixture(releaseClean)
	f.brief.EpicReviews = []ReleaseEpicReview{{
		Name: "budget", Step: "specialist-step", Revision: f.brief.Candidate, Verdict: "holds",
	}}
	f.brief.GateOutput = "candidate gate results"
	verdicts, err := f.review(t)
	if err != nil {
		t.Fatal(err)
	}
	instructions, _, _ := strings.Cut(f.probe.starts[0].Prompt, "\nRelease ")
	for _, field := range []string{"epicReviews", "gateOutput"} {
		if !strings.Contains(instructions, field) {
			t.Errorf("reviewer has no guidance on %s", field)
		}
	}
	for i, v := range verdicts {
		if v.Err != nil || !strings.Contains(v.Decision.Reason, "budget") ||
			!strings.Contains(v.Decision.Reason, "specialist-step") {
			t.Errorf("claim %d does not cite specialist step and duty: %v", i+1, v.Err)
		}
	}
}

func TestReleaseReviewEngineerHandoff(t *testing.T) {
	t.Parallel()
	for _, blocked := range []bool{false, true} {
		answer := editRelease(t, func(a map[string]any) {
			a["returnToEngineer"] = true
			if blocked {
				ch := challengeAnswer(a, 2)
				ch["blocking"], ch["claims"], ch["finding"] = true, []int{2}, "Wrong greeting."
				claimAnswer(a, 1)["reviewUncertainties"] = []string{"Wrong greeting."}
			}
		})
		f := newReleaseFixture(answer)
		f.brief.Commissioned = true
		verdicts, err := f.review(t)
		if err == nil && !blocked {
			t.Fatal("a clean approval requested engineering work")
		}
		if blocked {
			if err != nil {
				t.Fatal(err)
			}
			if verdicts[0].Correction != nil || verdicts[1].Correction == nil ||
				verdicts[1].Correction.Candidate != "tip" ||
				verdicts[1].Correction.Step == "" ||
				!strings.Contains(verdicts[1].Correction.Findings, "Wrong greeting.") {
				t.Fatal("handoff missing or attached to wrong claim")
			}
			if err = validateReturn(f.probe.starts[0].Schema, json.RawMessage(answer)); err != nil {
				t.Fatal(err)
			}
		}
	}
}
