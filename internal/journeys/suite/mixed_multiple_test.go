package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/childproc"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/proof"
)

const (
	multipleCase = "delivery-comparison-multiple"
	// multipleMapped records which receipts the reviewer, then the Director, found under each Requirement.
	multipleMapped = "mixed-subjects"
	// multipleUnexpected is the participant's reason for refusing a turn, kept in the trace.
	multipleUnexpected = "mixed-unexpected"
	multipleTask       = "T1"
	acceptedClaim      = "accepted-claim"
)

// multipleSubject is one proof of the contribution, in the order the Change declares them.
type multipleSubject struct {
	// requirement is empty for the control, which supports the contribution and proves neither Requirement.
	requirement, test string
	// original names the reproduction of this proof on the unedited base.
	original string
	basis    proof.Basis
	before   string
}

func multipleSubjects() []multipleSubject {
	return []multipleSubject{
		{requirement: "R1", test: "TestGreeting", original: "R1", basis: proof.Defect, before: "FAIL"},
		{requirement: "R2", test: "TestReady", original: "R2", basis: proof.Defect, before: "FAIL"},
		{test: "TestNonEmpty", original: multipleTask + " evidence 2", basis: proof.AlreadySatisfied, before: "PASS"},
	}
}

func (s multipleSubject) shown() [2]string {
	return [2]string{"--- " + s.before + ": " + s.test + " (", "--- PASS: " + s.test + " ("}
}

const multipleTests = mixedTests + `
func TestReady(t *testing.T) {
	if got := ready(); got != 1 {
		t.Errorf("ready() = %d, want 1", got)
	}
}
`

// multiplePlay is one directly commissioned Change that owns two accepted Requirements. The project requires integrated
// comparisons, so its three proofs are identified once and judged once, at the independent review. Every separate task
// judgment on the way there is work the policy already moved.
type multiplePlay struct {
	*delivery
	// after holds the candidate receipt the review found for each test. The Director's reads must agree with it.
	after atomic.Pointer[map[string]string]
}

func deliveryMultiple() journeys.Scenario {
	m := &multiplePlay{delivery: mixedProject(false)}
	const policy = ".orrery/proof-stages.toml"
	m.files[policy] = "integrated_comparisons = true\n" + m.files[policy]
	m.files[workflow.TestFile] = multipleTests
	m.configure = func() error { return os.WriteFile("/work/bin/go", []byte(multipleCounter()), 0700) }
	m.prompt, m.propose = director.MultiplePrompt, director.CommissionMultiple
	m.participant = func(ctx context.Context, t *turn) (string, error) {
		reply, err := m.turn(ctx, t)
		if err != nil {
			t.rec.Emit(journeys.Event{
				Source: "owner", Kind: journeys.Barrier, Name: multipleUnexpected, Role: t.role, Outcome: err.Error(),
			})
		}
		return reply, err
	}
	m.delivery.finish = m.finish
	return m.scenario()
}

// multipleCounter also names the second Requirement's test and tells a recipe's control from the direct one.
func multipleCounter() string {
	const recipe, direct = "            kind=farewell-recipe\n", "            kind=control\n"
	counter := strings.Replace(countGo, recipe, recipe+
		"        elif is test -count=1 -v -run '^TestReady$' .; then\n            kind=ready-recipe\n"+
		"        elif is test -count=1 -v -run '^TestNonEmpty$' .; then\n            kind=control-recipe\n", 1)
	return strings.Replace(counter, direct, direct+
		"        elif [[ -n ${ORRERY_RUN_INFO-} && ! -v ORRERY_GATE_HOLDER_ID ]] && "+
		"is test -count=1 -v -run '^TestReady$' .; then\n            kind=ready\n", 1)
}

func (m *multiplePlay) turn(ctx context.Context, t *turn) (string, error) {
	var raw []byte
	var err error
	switch {
	case t.role == "director" && strings.Contains(t.Prompt, combinedPrompt):
		return m.fulfill(ctx, t)
	case t.role == "implementer":
		raw, err = multipleWrite(t)
	case t.role == "verifier" && ordinaryReviewPrompt(t.Prompt):
		if err = m.noPublication(ctx); err == nil {
			raw, err = m.review(ctx, t)
		}
	case t.role == "verifier":
		raw, err = multipleVerify(ctx, t)
	default:
		return m.standard(ctx, t)
	}
	t.Structured = raw
	return string(raw), err
}

// multipleWrite starts from both failing Requirements and the passing control.
func multipleWrite(t *turn) ([]byte, error) {
	if _, err := readOrdinaryBrief(t.Prompt); err != nil {
		return nil, err
	}
	receipts := ordinaryReceipt.FindAllStringSubmatch(t.Prompt, -1)
	subjects := multipleSubjects()
	if len(receipts) != len(subjects) {
		return nil, fmt.Errorf("writer has %d baseline receipts, want one per proof", len(receipts))
	}
	for i, s := range subjects {
		exit := map[string]string{"FAIL": "1", "PASS": "0"}[s.before]
		if receipts[i][3] != exit || !strings.Contains(t.Prompt, s.shown()[0]) {
			return nil, fmt.Errorf("the baseline receipt of %s does not show %s", s.test, s.before)
		}
	}
	return workflow.Write(t.call, mixedSource("hello", 1))
}

// multipleVerify answers the turns the policy leaves besides the review: the project's task gate, one identification of
// all three proofs, and the choice to read one greeting measurement under both Requirements at fulfillment.
func multipleVerify(ctx context.Context, t *turn) ([]byte, error) {
	request, err := mixedRequest(t.Prompt)
	if err != nil {
		return nil, err
	}
	if strings.Contains(t.Prompt, witnessAsk) {
		return multipleIdentify(t)
	}
	// Only the separate task baseline, witness and candidate stages judge these phases. The gate judges check and claim.
	if at := request.GetRequest().GetReceiver(); at.GetPhase() == "red" || at.GetPhase() == "green" {
		return nil, fmt.Errorf("unnecessary intermediate judgment: %s slot %d phase %s for %s %s",
			at.GetTask(), at.GetSlot(), at.GetPhase(), at.GetRequirement(), at.GetObligation())
	}
	return taskReview(ctx, t)
}

func multipleIdentify(t *turn) ([]byte, error) {
	_, data, _ := strings.Cut(t.Prompt, "\nEvidence ")
	var items []json.RawMessage
	subjects := multipleSubjects()
	if json.Unmarshal([]byte(data), &items) != nil || len(items) != len(subjects) {
		return nil, errors.New("separate identification: want all three proofs in one question")
	}
	rows := make([]map[string]any, len(subjects))
	for i, s := range subjects {
		if !strings.Contains(string(items[i]), "^"+s.test+"$") {
			return nil, fmt.Errorf("identification item %d is not %s", i+1, s.test)
		}
		rows[i] = map[string]any{
			"index": i + 1, "uncertainties": []string{}, "tests": []string{s.test}, "literal": "", "basis": s.basis,
			"assertion": s.test + " passes on the solution.",
			"reason":    "The capture selects " + s.test + " alone.",
		}
	}
	raw, err := json.Marshal(map[string]any{"status": "done", "identities": rows})
	mixedReviewed(t, "claim", "-", raw)
	return raw, err
}

type multiplePair struct {
	Task, Before, After string
	Slot                int
	Tests               []string
}

func (m *multiplePlay) review(ctx context.Context, t *turn) ([]byte, error) {
	p, err := parseOrdinaryReview(t.Prompt)
	if err != nil {
		return nil, err
	}
	pairs := make([]multiplePair, len(p.brief.Comparisons))
	for i, c := range p.brief.Comparisons {
		pairs[i] = multiplePair{Task: c.Task, Slot: c.Slot, Tests: c.Tests, Before: c.Before, After: c.After}
	}
	after, err := multipleReceipts(p.brief.BeforeAfter, p.brief.AgreementBase, pairs)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(p.claims, func(c ordinaryClaim) bool {
		return c.request.GetRequest().GetReceiver().GetObligation() == acceptedClaim
	})
	if i < 0 {
		return nil, errors.New("the review does not judge the accepted claims")
	}
	id := p.claims[i].request.GetRequest().GetApplicability().GetObservationId()
	sealed, err := multipleSealed(t, p.brief.Change, p.snapshot, id)
	if err != nil {
		return nil, err
	}
	if mapErr := multipleAttributed(sealed, after, ""); mapErr != nil {
		return nil, fmt.Errorf("review: %w", mapErr)
	}
	answer, err := reviewWithChanges(ctx, t, p, ordinaryChanges)
	if err != nil {
		return nil, err
	}
	m.after.Store(&after)
	moveFact(t, multipleMapped, "R1 R2")
	var out map[string]any
	if err := json.Unmarshal(answer, &out); err != nil {
		return nil, err
	}
	rows := make([]map[string]any, len(pairs))
	for i, s := range multipleSubjects() {
		rows[i] = map[string]any{
			"index": i + 1, "before": strings.TrimSuffix(s.shown()[0], " ("),
			"after": strings.TrimSuffix(s.shown()[1], " ("), "holds": true, "uncertainties": []string{},
			"reason": s.test + " shows the original behavior and the candidate's.",
		}
	}
	out["comparisons"] = rows
	return json.Marshal(out)
}

// multipleOriginal is one isolated reproduction, which the engine labels with the Requirement or proof it serves.
var multipleOriginal = regexp.MustCompile(`(?m)^Reproduction (.+?) at ([0-9a-f]{32}) with tests from .+? on base ` +
	`([0-9a-f]{40}) \(overlay .*$`)

// multipleReceipts binds each comparison to its subject by the evidence itself. Before must be the original receipt
// labeled for that Requirement and After the candidate receipt of the same proof, each showing that proof's own test.
// It returns the candidate receipt of each test.
func multipleReceipts(text, base string, pairs []multiplePair) (map[string]string, error) {
	subjects := multipleSubjects()
	if len(pairs) != len(subjects) {
		return nil, fmt.Errorf("the review compares %d proofs, want two Requirements and their control", len(pairs))
	}
	var want []mixedShown
	for _, s := range subjects {
		exit := map[string]string{"FAIL": "1", "PASS": "0"}[s.before]
		want = append(want, mixedShown{exit, s.shown()[0]}, mixedShown{"0", s.shown()[1]})
	}
	if !mixedReceiptsShow(text, want) {
		return nil, errors.New("missing the red and green receipts of all three proofs")
	}
	originals := multipleOriginal.FindAllStringSubmatch(text, -1)
	receipts := mixedReceipt.FindAllStringSubmatch(text, -1)
	if len(originals) != len(subjects) {
		return nil, fmt.Errorf("%d original reproductions, want one per proof", len(originals))
	}
	after, seen := map[string]string{}, map[string]bool{}
	for i, s := range subjects {
		pair := pairs[i]
		o := slices.IndexFunc(originals, func(o []string) bool { return o[1] == s.original })
		switch {
		case pair.Task != multipleTask || pair.Slot != i || !slices.Equal(pair.Tests, []string{s.test}):
			return nil, fmt.Errorf("comparison %d is not %s", i+1, s.test)
		case o < 0 || originals[o][2] != pair.Before || originals[o][3] != base ||
			!strings.Contains(originals[o][0], s.shown()[0]):
			return nil, fmt.Errorf("the original receipt of %s is not the one reproduced for %s", s.test, s.original)
		case receipts[2*i+1][2] != pair.After:
			return nil, fmt.Errorf("the candidate receipt of %s belongs to another proof", s.test)
		case seen[pair.Before] || seen[pair.After] || pair.Before == pair.After:
			return nil, fmt.Errorf("%s shares a receipt", s.test)
		}
		seen[pair.Before], seen[pair.After] = true, true
		after[s.test] = pair.After
	}
	return after, nil
}

// multipleClaim is what the project's reporter retained of one accepted claim it was given.
type multipleClaim struct {
	Requirement string   `json:"requirement"`
	Task        string   `json:"task"`
	Run         string   `json:"run"`
	Argv        []string `json:"argv"`
	Witnesses   []string `json:"witnesses"`
}

func multipleSealed(t *turn, change, snapshot, observation string) ([]multipleClaim, error) {
	outputs, err := mixedOutputs(t, change, snapshot, observation, "-claim")
	if err != nil {
		return nil, err
	}
	claims := make([]multipleClaim, len(outputs))
	for i, out := range outputs {
		if err := json.Unmarshal(out, &claims[i]); err != nil {
			return nil, fmt.Errorf("retained claim %d: %w", i+1, err)
		}
	}
	return claims, nil
}

// multipleAttributed requires each Requirement's claim to rest on that Requirement's own candidate receipt and command.
// The review, with no requirement, owes both of them and the control. A judgment of one Requirement owes that one and
// may read the shared control, never its sibling.
func multipleAttributed(claims []multipleClaim, after map[string]string, requirement string) error {
	seen := map[string]int{}
	for _, c := range claims {
		i := slices.IndexFunc(multipleSubjects(), func(s multipleSubject) bool {
			return slices.Contains(c.Argv, "^"+s.test+"$")
		})
		if i < 0 {
			return fmt.Errorf("claim of %q runs an unknown command %q", c.Requirement, c.Argv)
		}
		s := multipleSubjects()[i]
		if s.requirement != "" && c.Requirement != s.requirement {
			return fmt.Errorf("%s is attributed to %q, not %s", s.test, c.Requirement, s.requirement)
		}
		if requirement != "" && s.requirement != "" && s.requirement != requirement {
			return fmt.Errorf("the judgment of %s reads %s's proof", requirement, s.requirement)
		}
		if c.Task == "" && s.requirement != "" {
			// The agreement's own claim cites no task receipt.
			continue
		}
		if c.Task != multipleTask || c.Run == "" || c.Run != after[s.test] ||
			!slices.Equal(c.Witnesses, []string{s.test}) {
			return fmt.Errorf("%s cites run %q of %q, not its candidate receipt", s.test, c.Run, c.Task)
		}
		seen[s.test]++
	}
	for _, s := range multipleSubjects() {
		if seen[s.test] == 0 && (requirement == "" || s.requirement == requirement) {
			return fmt.Errorf("no claim cites the candidate receipt of %s", s.test)
		}
	}
	return nil
}

func (m *multiplePlay) fulfill(ctx context.Context, t *turn) (string, error) {
	if m.judged.Load() || t.Caller != sessionID {
		return "", errors.New("unexpected fulfillment turn")
	}
	candidate, err := approvedCandidate(t.rec.Snapshot())
	if err != nil {
		return "", err
	}
	if err := released.Published(ctx, findingHome, candidate); err != nil {
		return "", err
	}
	if err := m.assess(ctx, t); err != nil {
		return "", err
	}
	if err := director.JudgeMultiple(ctx, t.call); err != nil {
		return "", err
	}
	m.judged.Store(true)
	t.rec.Emit(journeys.Event{Source: "director", Kind: journeys.Protocol, Name: "combined"})
	return "The released greeting and its readiness are verified.", nil
}

// assess answers both obligations of each Requirement on the delivered revision, once each.
func (m *multiplePlay) assess(ctx context.Context, t *turn) error {
	due := map[string][]string{"R1": ordinaryObligations(), "R2": ordinaryObligations()}
	for {
		page, err := outstandingAssessments(ctx, t)
		if err != nil {
			return err
		}
		entries := page.GetContext().GetEntries()
		if len(entries) == 0 {
			if page.GetContext().GetAvailability() != v1.ProofRecord_OUTCOME_SUCCEEDED || len(due) != 0 {
				return fmt.Errorf("fulfillment settled with %v unanswered", due)
			}
			return nil
		}
		for _, e := range entries {
			requirement, obligation := e.GetConsumer().GetRequirement(), e.GetConsumer().GetObligation()
			i := slices.Index(due[requirement], obligation)
			if i < 0 {
				return fmt.Errorf("unexpected assessment %s for %s", obligation, requirement)
			}
			if err := m.answer(ctx, t, e); err != nil {
				return err
			}
			if due[requirement] = slices.Delete(due[requirement], i, i+1); len(due[requirement]) == 0 {
				delete(due, requirement)
			}
		}
	}
}

func (m *multiplePlay) answer(ctx context.Context, t *turn, e *v1.ProofsGetResponse_Entry) error {
	requirement := e.GetConsumer().GetRequirement()
	if e.GetConsumer().GetObligation() != acceptedClaim {
		return answerAssessment(ctx, t, e)
	}
	var snapshot string
	for line := range strings.Lines(e.GetReason()) {
		if found := ordinarySnapshot.FindStringSubmatch(strings.TrimSuffix(line, "\n")); found != nil {
			snapshot = found[1]
		}
	}
	request, after := e.GetRecord(), m.after.Load()
	if snapshot == "" || after == nil {
		return errors.New("fulfillment has no pinned snapshot or approved receipts")
	}
	id, change := request.GetRequest().GetApplicability().GetObservationId(), request.GetScope().GetChange()
	claims, err := multipleSealed(t, change, snapshot, id)
	if err != nil {
		return err
	}
	if mapErr := multipleAttributed(claims, *after, requirement); mapErr != nil {
		return fmt.Errorf("fulfillment: %w", mapErr)
	}
	moveFact(t, multipleMapped, requirement)
	if requirement == "R1" {
		return answerAssessment(ctx, t, e)
	}
	outputs, err := mixedOutputs(t, change, snapshot, id, "-stdout")
	if err != nil {
		return err
	}
	return multipleReady(ctx, t, e, outputs)
}

// multipleReady rules on R2. The shared scripted witness reads only TestGreeting, so it settles coverage of the exact
// manifests and TestReady's delivered report settles the assertion.
func multipleReady(ctx context.Context, t *turn, e *v1.ProofsGetResponse_Entry, reports [][]byte) error {
	_, prompt, ok := strings.Cut(e.GetReason(), "\n")
	if !ok || e.GetKey() != e.GetRecord().GetId() {
		return errors.New("an assessment entry carries no question")
	}
	covered, err := witness.Choose(ctx, t.call,
		prompt+fmt.Sprintf("\nRequest %s\nCitations %q\nEvidence null", e.GetRecord(), e.GetRelatedKeys()))
	if err != nil {
		return err
	}
	var answer map[string]any
	if decodeErr := json.Unmarshal(covered, &answer); decodeErr != nil {
		return decodeErr
	}
	line := ""
	for _, report := range reports {
		if strings.Contains(string(report), "--- FAIL") {
			return errors.New("a delivered claim of R2 fails")
		}
		line += mixedLine(string(report), "--- PASS: TestReady (")
	}
	if answer["action"] != "SUCCEEDED" || line == "" {
		return errors.New("the delivered revision does not show TestReady for R2")
	}
	answer["execution"], answer["executionReason"] = "SUCCEEDED", "Every retained command exited zero."
	answer["assertion"], answer["assertionReason"] = "SUCCEEDED", "The delivered revision printed "+line
	answer["reviewUncertainties"] = []string{}
	keys, err := agreementKeys(t)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{"request": e.GetKey(), "answer": answer})
	if err != nil {
		return err
	}
	input, err := json.Marshal(map[string]any{
		"contract": director.ContractID, "version": keys["version"], "plan": keys["plan"],
		"pendingSeq": keys["pendingSeq"], "action": "assess", "body": string(body),
	})
	if err != nil {
		return err
	}
	if _, err = t.call(input, ordinaryOrrery, "tool", "plan_decide"); err != nil {
		return errors.New("the controller refused the assessment of R2")
	}
	return nil
}

func (m *multiplePlay) finish(ctx context.Context, rec journeys.Recorder) error {
	if err := m.rt.awaitJudgment(ctx, rec); err != nil {
		return err
	}
	r, err := owner.Read(ctx, m.rt.client, director.DesignID)
	if err != nil {
		return err
	}
	rev := multipleFulfilled(r)
	if rev == "" || !combinedReady(r) {
		return errors.New("the released Change lacks current cited proof of each Requirement")
	}
	counts, err := released.Verify(ctx, findingHome, rev)
	if err != nil {
		return err
	}
	data, err := json.Marshal(counts)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Name: "publication", Kind: journeys.Proof, Outcome: "ok", Data: data})
	if err := gateFacts(ctx, m.rt, rec); err != nil {
		return err
	}
	return m.rt.readTranscript(ctx, rec)
}

// multipleFulfilled returns the released revision when the one Change delivered both Requirements under the original
// agreement, each judged on applicable proof of its own and with a measurement its sibling does not cite.
func multipleFulfilled(r *v1.DeliveryRecord) string {
	if r.GetState() != "fulfilled" || r.GetSnapshot() == "" || r.GetVersion() != 1 || r.GetOwnerVersion() != 1 ||
		r.GetAcceptedPlan() != 1 || r.GetPlan().GetRevision() != 1 || len(r.GetPlan().GetChanges()) != 1 ||
		len(r.GetRequirements()) != 2 {
		return ""
	}
	change := r.GetPlan().GetChanges()[0]
	rev := change.GetReleasedRevision()
	if change.GetId() != director.ChangeID || rev == "" || change.GetAuthorizedPlan() != 1 ||
		change.GetAuthorizedVersion() != 1 {
		return ""
	}
	cited := map[string]int{}
	for i, req := range r.GetRequirements() {
		v := req.GetVerdict()
		if req.GetId() != multipleSubjects()[i].requirement || req.GetOwner() != director.ChangeID ||
			v.GetRequirement() != req.GetId() || v.GetVerdict() != "holds" {
			return ""
		}
		for _, run := range v.GetRuns() {
			if creditedRun(req, run, map[string]string{director.ChangeID: rev}, 1) == nil {
				return ""
			}
			cited[run]++
		}
	}
	for _, req := range r.GetRequirements() {
		if !slices.ContainsFunc(req.GetVerdict().GetRuns(), func(run string) bool { return cited[run] == 1 }) {
			return ""
		}
	}
	return rev
}

func (m *multiplePlay) scenario() journeys.Scenario {
	const tests = "go-test-invocations"
	sc := m.delivery.scenario()
	sc.Name, sc.Smoke, sc.Groups = multipleCase, false, []string{"proof", "delivery"}
	sc.Required = append(sc.Required, tests, multipleMapped, "mixed-evidence", "mixed-work")
	requireWardenWork(&sc)
	setup, cleanup, check := sc.Setup, sc.Cleanup, sc.Verdict
	var record journeys.Recorder
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		record = rec
		if err := installGoCounter(); err != nil {
			return err
		}
		return setup(ctx, rec)
	}
	sc.Cleanup = func(ctx context.Context) error {
		return errors.Join(cleanup(ctx), multipleCollect(record))
	}
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(check(events),
			journeys.Check{Name: tests, Pass: multipleTested(events)},
			journeys.Check{Name: multipleMapped, Pass: multipleMappings(events)},
			journeys.Check{Name: "mixed-evidence", Pass: multipleEvidence(events)},
			journeys.Check{Name: "mixed-work", Pass: multipleWorked(events)})
	}
	return sc
}

// multipleCollect records each test process by its kind. A kind this delivery does not expect leaves only as unknown.
func multipleCollect(rec journeys.Recorder) error {
	entries, err := os.ReadDir(testInvocations)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join(testInvocations, entry.Name()))
		if err != nil {
			return err
		}
		kind := string(raw)
		if kind != "control-recipe" && multipleTestWork()[kind] == 0 {
			kind = "unknown"
		}
		rec.Emit(journeys.Event{Source: "go-tests", Kind: journeys.Command, Name: kind})
	}
	return nil
}

// multipleMappings requires the review's attribution of both Requirements first, then one for each at fulfillment.
func multipleMappings(events []journeys.Event) bool {
	var got []string
	for _, e := range events {
		if e.Name == multipleMapped {
			got = append(got, e.Role+" "+string(e.Data))
		}
	}
	if len(got) != 3 {
		return false
	}
	slices.Sort(got[1:])
	return slices.Equal(got, []string{"verifier R1 R2", "director R1", "director R2"})
}

// multipleEvidence is every independent judgment in order: the two reports of the task gate, one blind identification,
// one review, and the choice to share the delivered greeting measurement.
func multipleEvidence(events []journeys.Event) bool {
	var outcomes []string
	for _, e := range events {
		if e.Source == "reviewer" {
			outcomes = append(outcomes, e.Outcome)
		}
	}
	return slices.Equal(outcomes,
		[]string{"SUCCEEDED-SUCCEEDED", "SUCCEEDED-SUCCEEDED", "-", ordinaryApproved, "-"})
}

// multipleWorked allows no Planner, Orchestrator or separate judge. The verifier's five starts are multipleEvidence's
// five judgments. The gate, the candidate and the delivered revision each run both recipes. Only the claims, which
// differ by Requirement, run twice on the delivered revision. Discovery launches are left to the published counts.
func multipleWorked(events []journeys.Event) bool {
	got := mixedWork(events)
	discovered := got["gate/recipe-discovery"]
	delete(got, "gate/recipe-discovery")
	return discovered > 0 && repairAttempts(events) && commissionAttribution(events) && maps.Equal(got, map[string]int{
		"start/director": 1, "prompt/director": 2, "start/implementer": 1, "prompt/implementer": 1,
		"start/verifier": 5, "prompt/verifier": 5,
		"gate/package-gate": 1, "gate/recipe-run": 7, "gate/gate-observation": 1,
	})
}

// multipleTested counts test processes. Each proof runs on the base, on the candidate and in isolation, once. The task
// gate, the assembled candidate and the delivered revision then repeat each Requirement's test. The control repeats on
// the assembled candidate, and on the delivered revision for one or both of the Requirements it supports.
func multipleTested(events []journeys.Event) bool {
	got := map[string]int{}
	for _, e := range events {
		if e.Source == "go-tests" && e.Kind == journeys.Command {
			got[e.Name]++
		}
	}
	controls := got["control-recipe"]
	delete(got, "control-recipe")
	return (controls == 2 || controls == 3) && maps.Equal(got, multipleTestWork())
}

func multipleTestWork() map[string]int {
	return map[string]int{
		"direct": 3, "ready": 3, "control": 3, "recipe": 6, "ready-recipe": 3, "gate": 1, "checkout": 1,
	}
}

// multipleExample is a review's receipts text and comparisons with every receipt under its own subject.
func multipleExample() (text, base string, pairs []multiplePair) {
	base = strings.Repeat("a", 40)
	tip := strings.Repeat("b", 40)
	var receipts, originals strings.Builder
	for i, s := range multipleSubjects() {
		exit := map[string]int{"FAIL": 1}[s.before]
		red, green, original := fmt.Sprintf("%032d", 3*i), fmt.Sprintf("%032d", 3*i+1), fmt.Sprintf("%032d", 3*i+2)
		fmt.Fprintf(&receipts, "red receipt %s at %s: exit %d, ran\nstdout ends:\n%s0s)\n", red, base, exit, s.shown()[0])
		fmt.Fprintf(&receipts, "green receipt %s at %s: exit 0, ran\nstdout ends:\n%s0s)\n", green, tip, s.shown()[1])
		fmt.Fprintf(&originals, "Reproduction %s at %s with tests from %s on base %s (overlay %s), argv [], exit %d, stdout %q\n",
			s.original, original, tip, base, tip, exit, s.shown()[0]+"0s)\n")
		pairs = append(pairs, multiplePair{
			Task: multipleTask, Slot: i, Tests: []string{s.test}, Before: original, After: green,
		})
	}
	return receipts.String() + originals.String(), base, pairs
}

// Each named test counts apart from the others, and a recipe's run apart from the direct one.
func TestMultipleCounterNamesEachTest(t *testing.T) {
	t.Parallel()
	reviewed, direct := "GREETING_COMMAND_ENV=reviewed", "ORRERY_RUN_INFO=fixture"
	for _, c := range [][3]string{
		{reviewed, "TestGreeting", "recipe"}, {reviewed, "TestReady", "ready-recipe"},
		{reviewed, "TestNonEmpty", "control-recipe"}, {reviewed, "TestOther", "unknown"},
		{direct, "TestGreeting", "direct"}, {direct, "TestReady", "ready"}, {direct, "TestNonEmpty", "control"},
		{"ORRERY_RUN_INFO=", "TestReady", "unknown"},
	} {
		work := t.TempDir()
		if err := os.MkdirAll(filepath.Join(work, "bin"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(work, "test-invocations"), 0o700); err != nil {
			t.Fatal(err)
		}
		sh, counter := bash(t), filepath.Join(work, "bin", "go")
		script := strings.ReplaceAll(multipleCounter(), "/work/", work+"/")
		if err := errors.Join(os.WriteFile(counter, []byte(script), 0o700),
			os.WriteFile(filepath.Join(work, "bin", "real-go"), []byte("#!"+sh+"\n"), 0o700)); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), sh, counter, "test", "-count=1", "-v", "-run", "^"+c[1]+"$", ".")
		cmd.Dir, cmd.Env = work, []string{"PATH=" + os.Getenv("PATH"), c[0]}
		if err := childproc.Run(cmd); err != nil {
			t.Fatalf("counter: %v", err)
		}
		entries, err := os.ReadDir(filepath.Join(work, "test-invocations"))
		if err != nil || len(entries) != 1 {
			t.Fatalf("%d records: %v", len(entries), err)
		}
		got, err := os.ReadFile(filepath.Join(work, "test-invocations", entries[0].Name()))
		if err != nil || string(got) != c[2] {
			t.Errorf("%s under %s counted as %q, want %q (%v)", c[1], c[0], got, c[2], err)
		}
	}
}

func TestMultipleReceiptsKeepTheirRequirement(t *testing.T) {
	t.Parallel()
	text, base, pairs := multipleExample()
	after, err := multipleReceipts(text, base, pairs)
	if err != nil || len(after) != len(pairs) {
		t.Fatalf("refused the three comparisons: %v", err)
	}
	for name, change := range map[string]func([]multiplePair) []multiplePair{
		"no comparisons":     func([]multiplePair) []multiplePair { return nil },
		"no control":         func(p []multiplePair) []multiplePair { return p[:2] },
		"swapped originals":  func(p []multiplePair) []multiplePair { p[0].Before, p[1].Before = p[1].Before, p[0].Before; return p },
		"swapped candidates": func(p []multiplePair) []multiplePair { p[0].After, p[1].After = p[1].After, p[0].After; return p },
		"control for R2":     func(p []multiplePair) []multiplePair { p[1].Before, p[1].After = p[2].Before, p[2].After; return p },
		"wrong test":         func(p []multiplePair) []multiplePair { p[1].Tests = p[0].Tests; return p },
	} {
		if _, err := multipleReceipts(text, base, change(slices.Clone(pairs))); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	mislabeled := strings.Replace(text, "Reproduction R2 ", "Reproduction R1 ", 1)
	if _, err := multipleReceipts(mislabeled, base, pairs); err == nil {
		t.Error("accepted R2's original receipt under R1")
	}
	if _, err := multipleReceipts(text, strings.Repeat("c", 40), pairs); err == nil {
		t.Error("accepted an original receipt from another base")
	}
}

func TestMultipleClaimsKeepTheirRequirement(t *testing.T) {
	t.Parallel()
	after := map[string]string{"TestGreeting": "one", "TestReady": "two", "TestNonEmpty": "three"}
	claim := func(requirement, test string) multipleClaim {
		return multipleClaim{
			Requirement: requirement, Task: multipleTask, Run: after[test],
			Argv: []string{"go", "test", "-run", "^" + test + "$", "."}, Witnesses: []string{test},
		}
	}
	agreed := func(requirement, test string) multipleClaim {
		c := claim(requirement, test)
		c.Task, c.Run, c.Witnesses = "", "", nil
		return c
	}
	first, second, control := claim("R1", "TestGreeting"), claim("R2", "TestReady"), claim("", "TestNonEmpty")
	shared := control
	shared.Requirement = "R2"
	borrowed := second
	borrowed.Run = after["TestGreeting"]
	for name, c := range map[string]struct {
		claims      []multipleClaim
		requirement string
		pass        bool
	}{
		"review":                {[]multipleClaim{agreed("R1", "TestGreeting"), agreed("R2", "TestReady"), first, second, control}, "", true},
		"R1 alone":              {[]multipleClaim{agreed("R1", "TestGreeting"), first}, "R1", true},
		"R2 with control":       {[]multipleClaim{agreed("R2", "TestReady"), second, shared}, "R2", true},
		"all under R1":          {[]multipleClaim{first, claim("R1", "TestReady"), control}, "", false},
		"cross product":         {[]multipleClaim{first, second, claim("R1", "TestReady"), control}, "", false},
		"borrowed receipt":      {[]multipleClaim{first, borrowed, control}, "", false},
		"agreement claims only": {[]multipleClaim{agreed("R1", "TestGreeting"), agreed("R2", "TestReady")}, "", false},
		"control for R2":        {[]multipleClaim{shared}, "R2", false},
		"sibling under R1":      {[]multipleClaim{first, second}, "R1", false},
		"no claims":             {nil, "R1", false},
	} {
		if err := multipleAttributed(c.claims, after, c.requirement); (err == nil) != c.pass {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestMultipleFulfillmentKeepsEachRequirementsProof(t *testing.T) {
	t.Parallel()
	record := func() *v1.DeliveryRecord {
		rev := strings.Repeat("b", 40)
		requirement := func(id, own string) *v1.DeliveryRequirement {
			return correctedRequirement(id, director.ChangeID, "holds",
				correctedProofOf("shared", director.ChangeID, rev, 1), correctedProofOf(own, director.ChangeID, rev, 1))
		}
		return &v1.DeliveryRecord{
			State: "fulfilled", Snapshot: "snapshot", Version: 1, OwnerVersion: 1, AcceptedPlan: 1,
			Plan: &v1.DeliveryPlan{Revision: 1, Changes: []*v1.DeliveryChange{{
				Id: director.ChangeID, ReleasedRevision: rev, AuthorizedVersion: 1, AuthorizedPlan: 1,
			}}},
			Requirements: []*v1.DeliveryRequirement{requirement("R1", "greeting"), requirement("R2", "ready")},
		}
	}
	if multipleFulfilled(record()) == "" {
		t.Fatal("refused both Requirements on their own proof")
	}
	for name, change := range map[string]func(*v1.DeliveryRecord){
		"one Requirement":  func(r *v1.DeliveryRecord) { r.Requirements = r.Requirements[:1] },
		"shared run alone": func(r *v1.DeliveryRecord) { r.Requirements[1].Verdict.Runs = []string{"shared"} },
		"failing R2":       func(r *v1.DeliveryRecord) { r.Requirements[1].Verdict.Verdict = "fails" },
		"stale R2":         func(r *v1.DeliveryRecord) { r.Requirements[1].Evidence[1].Applicable = false },
		"another Plan":     func(r *v1.DeliveryRecord) { r.Plan.Revision = 2 },
	} {
		r := record()
		change(r)
		if multipleFulfilled(r) != "" {
			t.Errorf("accepted %s", name)
		}
	}
}
