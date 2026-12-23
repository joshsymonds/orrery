package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// The delivery's release review. enginehost.ProofModel.ReviewRelease starts one read-only verifier
// step for every release claim of the integrated candidate. Its prompt opens its instruction with
// ordinaryReviewMarker, pins a proof snapshot, carries the host-read Release brief as JSON, presents each claim as
// "Claim N expectation", "Request" and "Citations" lines, and closes with "Evidence null".
//
// ordinaryReview answers it as the fresh independent reviewer would, from live reads only: each claim's obligation and
// declaration (authority) and, through witness.Joint, its expectation, observation, manifest and the named test's
// outputs, all with the session's own proof_get at the pinned snapshot; the actual diff the publication makes at its
// destination with real git; the retained before and after evidence; and, only when the brief lists skips, each skip
// against the paths the Change changes (ordinarySkips). Each challenge names the brief duty it
// answers, and every duty the brief lists is answered (ordinaryDuties). It records one ordinaryReviewEvent:
//
//   - ordinaryReviewEvent end: Proof from "reviewer", Role and Attempt of the verifier's turn. Outcome
//     ordinaryApproved when no challenge blocks, ordinaryRefused otherwise. Data is ordinaryReviewed as JSON.
//
// A prompt it cannot bind is refused with an error and no return, so the step ends without a result and the engine
// records no verdict. A blocking finding is a completed review: it is returned as a blocking challenge and as an
// unresolved doubt on every claim it affects, so the release cannot use those claims.
const (
	ordinaryReviewMarker = "Integrated release review."
	ordinaryReviewEvent  = "ordinary-review"
	ordinaryApproved     = "approved"
	ordinaryRefused      = "refused"
	ordinaryOrrery       = "/bin/orrery"
)

// ordinaryReviewPrompt recognizes the integrated release review among verifier prompts.
func ordinaryReviewPrompt(prompt string) bool {
	return strings.Contains(prompt, ordinaryReviewMarker) &&
		strings.HasSuffix(strings.TrimRight(prompt, "\n"), "\nEvidence null")
}

// ordinaryBrief is the Release line, as enginehost.ReleaseBrief encodes it.
type ordinaryBrief struct {
	Comparisons []struct {
		Task, Basis, Before, After, Literal string
		Slot                                int
		Tests                               []string
	}
	Design        string `json:"design"`
	Contract      string `json:"contract"`
	Effective     string `json:"effective"`
	Authorized    string `json:"authorized"`
	Change        string `json:"change"`
	Candidate     string `json:"candidate"`
	Origin        string `json:"origin"`
	AgreementBase string `json:"agreementBase"`
	Target        string `json:"target"`
	Authority     string `json:"authority"`
	Director      string `json:"director"`
	BeforeAfter   string `json:"beforeAfter"`
	Requirements  []struct {
		ID    string `json:"id"`
		Claim string `json:"claim"`
	} `json:"requirements"`
	Steps []struct {
		Step   string `json:"step"`
		Target string `json:"target"`
		Undo   string `json:"undo"`
	} `json:"steps"`
	EpicReviews []specialistReceipt `json:"epicReviews"`
	GateOutput  json.RawMessage     `json:"gateOutput"`
	Duties      []ordinaryDuty      `json:"duties"`
	Skips       []ordinarySkip      `json:"skips"`
}

// ordinarySkip is one check the selection skipped, as sent by the controller.
type ordinarySkip struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
	By     string `json:"by"`
}

// ordinaryDuty is one responsibility the review carries, as enginehost.ReleaseDuty encodes it.
type ordinaryDuty struct {
	Prompt  string   `json:"prompt"`
	Name    string   `json:"name"`
	Must    []string `json:"must"`
	MustNot []string `json:"mustNot"`
}

// ordinaryClaim is one claim the prompt presents.
type ordinaryClaim struct {
	index       int
	expectation string
	request     *v1.ProofRecord
}

type ordinaryPrompt struct {
	snapshot string
	brief    ordinaryBrief
	claims   []ordinaryClaim
}

var (
	ordinarySnapshot = regexp.MustCompile(`Snapshot (\S+) index (.*)$`)
	ordinaryClaimAt  = regexp.MustCompile(`^Claim (\d+) expectation (".*")$`)
)

// parseOrdinaryReview binds the prompt: the pinned snapshot and its index, the brief, and every claim in order, each
// an applicability request on the brief's Change and candidate whose expectation it cites.
func parseOrdinaryReview(prompt string) (ordinaryPrompt, error) {
	var p ordinaryPrompt
	if !ordinaryReviewPrompt(prompt) {
		return p, errors.New("ordinary review: not an integrated release review")
	}
	lines := strings.Split(strings.TrimRight(prompt, "\n"), "\n")
	for _, line := range slices.Backward(lines) {
		m := ordinarySnapshot.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		index := new(v1.ProofsGetResponse)
		if prototext.Unmarshal([]byte(m[2]), index) != nil || index.GetSnapshot() != m[1] {
			return p, errors.New("ordinary review: the pinned index does not match its snapshot")
		}
		p.snapshot = m[1]
		break
	}
	for i := 0; i < len(lines); i++ {
		if text, ok := strings.CutPrefix(lines[i], "Release "); ok && strings.HasPrefix(text, "{") {
			if err := json.Unmarshal([]byte(text), &p.brief); err != nil {
				return p, fmt.Errorf("ordinary review: read the release brief: %w", err)
			}
			continue
		}
		m := ordinaryClaimAt.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		c, err := ordinaryClaimLines(m, lines[i+1:])
		if err != nil {
			return p, err
		}
		if c.index != len(p.claims)+1 {
			return p, fmt.Errorf("ordinary review: claim %d out of order", c.index)
		}
		p.claims = append(p.claims, c)
		i += 2
	}
	if p.snapshot == "" || p.brief.Change == "" || p.brief.Candidate == "" || len(p.claims) == 0 {
		return p, errors.New("ordinary review: the prompt pins no snapshot, brief and claims")
	}
	if len(p.brief.Duties) == 0 {
		return p, errors.New("ordinary review: the release brief names no duties")
	}
	for _, c := range p.claims {
		scope := c.request.GetScope()
		if scope.GetChange() != p.brief.Change || scope.GetCandidate() != p.brief.Candidate {
			return p, fmt.Errorf("ordinary review: claim %d is not on the reviewed candidate", c.index)
		}
	}
	return p, nil
}

// ordinaryClaimLines reads the Request and Citations lines after a Claim line.
func ordinaryClaimLines(m []string, rest []string) (ordinaryClaim, error) {
	var c ordinaryClaim
	var err error
	if c.index, err = strconv.Atoi(m[1]); err != nil {
		return c, fmt.Errorf("ordinary review: claim index %q: %w", m[1], err)
	}
	if c.expectation, err = strconv.Unquote(m[2]); err != nil || c.expectation == "" {
		return c, fmt.Errorf("ordinary review: claim %d names no expectation", c.index)
	}
	const following = 2
	if len(rest) < following {
		return c, fmt.Errorf("ordinary review: claim %d has no request", c.index)
	}
	text, isRequest := strings.CutPrefix(rest[0], "Request ")
	list, isCitations := strings.CutPrefix(rest[1], "Citations ")
	c.request = new(v1.ProofRecord)
	if !isRequest || !isCitations || prototext.Unmarshal([]byte(text), c.request) != nil ||
		c.request.GetRequest().GetApplicability() == nil {
		return c, fmt.Errorf("ordinary review: claim %d carries no applicability request", c.index)
	}
	if !slices.Contains(ordinaryCited(list), c.expectation) {
		return c, fmt.Errorf("ordinary review: claim %d does not cite expectation %s", c.index, c.expectation)
	}
	return c, nil
}

// ordinaryCited returns the record ids of a Citations line, a Go-quoted list such as ["a" "b"], or nil.
func ordinaryCited(list string) []string {
	rest, opened := strings.CutPrefix(list, "[")
	rest, closed := strings.CutSuffix(rest, "]")
	var ids []string
	for opened && closed && rest != "" {
		quoted, err := strconv.QuotedPrefix(rest)
		if err != nil {
			return nil
		}
		id, err := strconv.Unquote(quoted)
		if err != nil {
			return nil
		}
		ids = append(ids, id)
		rest = strings.TrimPrefix(rest[len(quoted):], " ")
	}
	return ids
}

// ordinaryRuling is one claim's judgment: witness.Joint's applicability ruling and verdicts, with its index.
type ordinaryRuling struct {
	Index               int      `json:"index"`
	Action              string   `json:"action"`
	Basis               string   `json:"basis"`
	Reason              string   `json:"reason"`
	Execution           string   `json:"execution"`
	Assertion           string   `json:"assertion"`
	ExecutionReason     string   `json:"executionReason"`
	AssertionReason     string   `json:"assertionReason"`
	ReviewUncertainties []string `json:"reviewUncertainties"`
}

type ordinaryChallenge struct {
	Source    string `json:"source"`
	Duty      string `json:"duty"`
	Challenge string `json:"challenge"`
	Finding   string `json:"finding"`
	Blocking  bool   `json:"blocking"`
	Claims    []int  `json:"claims"`
}

// ordinaryReturn is the step's structured return, with the fields enginehost's release review schema requires.
type ordinaryReturn struct {
	Status     string              `json:"status"`
	Reason     string              `json:"reason"`
	Challenges []ordinaryChallenge `json:"challenges"`
	Claims     []ordinaryRuling    `json:"claims"`
}

// ordinaryReviewed is the review event's data.
type ordinaryReviewed struct {
	Caller       string   `json:"caller"`
	Change       string   `json:"change"`
	Observations []string `json:"observations"`
	Candidate    string   `json:"candidate"`
	Claims       []string `json:"claims"`
	Blocking     []string `json:"blocking"`
}

// ordinaryReview answers the integrated release review in t from live reads, as the description above says.
func ordinaryReview(ctx context.Context, t *turn) ([]byte, error) {
	p, err := parseOrdinaryReview(t.Prompt)
	if err != nil {
		return nil, err
	}
	if p.brief.Origin != p.brief.AgreementBase {
		return nil, errors.New("ordinary review expected a stable destination")
	}
	return reviewAtOrigin(ctx, t, p)
}

// Judge the actual diff to the destination the reviewer is publishing to.
// A moving-target scenario checks the new parent and its changes first.
func reviewAtOrigin(ctx context.Context, t *turn, p ordinaryPrompt) ([]byte, error) {
	return reviewWithChanges(ctx, t, p, ordinaryChanges)
}

// Each project challenges its own diff. The pinned claim reads, authority
// checks and duty coverage apply to every integrated review.
func reviewWithChanges(
	ctx context.Context,
	t *turn,
	p ordinaryPrompt,
	changes func(witness.Call, ordinaryBrief) ([]ordinaryChallenge, error),
) ([]byte, error) {
	rulings := make([]ordinaryRuling, len(p.claims))
	var challenges []ordinaryChallenge
	for i, c := range p.claims {
		raw, jointErr := witness.Joint(ctx, t.call, p.snapshot, c.request, c.expectation)
		if jointErr != nil {
			return nil, fmt.Errorf("ordinary review: claim %d: %w", c.index, jointErr)
		}
		if err := json.Unmarshal(raw, &rulings[i]); err != nil {
			return nil, fmt.Errorf("ordinary review: claim %d ruling: %w", c.index, err)
		}
		rulings[i].Index = c.index
		authority, readErr := ordinaryAuthority(ctx, t.call, p, c)
		if readErr != nil {
			return nil, readErr
		}
		challenges = append(challenges, authority)
	}
	reviewed, err := changes(t.call, p.brief)
	if err != nil {
		return nil, err
	}
	all := slices.Concat(challenges, reviewed)
	duties := ordinaryDuties(p.brief, all)
	if duties == nil {
		return nil, errors.New("ordinary review: challenge has no corresponding duty in the brief")
	}
	answer := ordinaryAnswer(p, rulings, duties)
	data, err := json.Marshal(answer)
	if err != nil {
		return nil, fmt.Errorf("ordinary review: encode the return: %w", err)
	}
	t.rec.Emit(ordinaryEvent(t, p, answer))
	return data, nil
}

// ordinaryAuthority reads claim c's obligation and the declaration it names at the pinned snapshot, and challenges
// whether the obligation is the required one for this receiver and expectation under the release's authority.
func ordinaryAuthority(
	ctx context.Context,
	call witness.Call,
	p ordinaryPrompt,
	c ordinaryClaim,
) (ordinaryChallenge, error) {
	receiver := c.request.GetRequest().GetReceiver()
	ch := ordinaryChallenge{
		Source: "agreement",
		Duty:   "conformance",
		Challenge: fmt.Sprintf(
			"Is claim %d the required obligation %s under authority %s?",
			c.index,
			receiver.GetObligation(),
			p.brief.Authority,
		),
		Claims: []int{c.index},
	}
	ob, err := ordinaryRecord(ctx, call, p, receiver.GetConsumerId()+"/obligation")
	if err != nil {
		return ch, err
	}
	obligation := ob.GetObligation()
	var gaps []string
	switch {
	case obligation == nil:
		gaps = append(
			gaps,
			"obligation "+receiver.GetConsumerId()+"/obligation is not readable at snapshot "+p.snapshot,
		)
	case !proto.Equal(obligation.GetConsumer(), receiver):
		gaps = append(gaps, "obligation is bound to another receiver")
	case !obligation.GetRequired() || !slices.Contains(obligation.GetExpectationIds(), c.expectation):
		gaps = append(gaps, fmt.Sprintf("obligation required=%t does not name expectation %s",
			obligation.GetRequired(), c.expectation))
	}
	if obligation != nil {
		decl, readErr := ordinaryRecord(ctx, call, p, obligation.GetDeclarationId())
		if readErr != nil {
			return ch, readErr
		}
		if got := decl.GetDeclaration().GetAuthority(); got == "" || got != p.brief.Authority {
			gaps = append(gaps, fmt.Sprintf("declaration %s has authority %q, not %q",
				obligation.GetDeclarationId(), got, p.brief.Authority))
		}
	}
	ch.Finding = fmt.Sprintf("Recipe %s is required for expectation %s under declaration authority %s.",
		obligation.GetRecipe(), c.expectation, p.brief.Authority)
	if len(gaps) > 0 {
		ch.Blocking, ch.Finding = true, strings.Join(gaps, "; ")
	}
	return ch, nil
}

// ordinaryRecord reads one record at the pinned snapshot. A record the session does not answer comes back empty.
func ordinaryRecord(ctx context.Context, call witness.Call, p ordinaryPrompt, id string) (*v1.ProofRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("ordinary review: %w", err)
	}
	input, err := json.Marshal(stepmcp.ProofQuery{Change: p.brief.Change, Snapshot: p.snapshot, RecordID: id})
	if err != nil {
		return nil, fmt.Errorf("ordinary review: encode proof_get: %w", err)
	}
	out, err := call(input, ordinaryOrrery, "tool", "proof_get")
	page := new(v1.ProofsGetResponse)
	if err != nil {
		return nil, fmt.Errorf("ordinary review: read proof record: %w", err)
	}
	if protojson.Unmarshal(bytes.TrimSpace(out), page) != nil || page.GetSnapshot() != p.snapshot {
		return nil, errors.New("invalid or stale proof page")
	}
	for _, rec := range page.GetRecords() {
		if rec.GetId() == id {
			return rec, nil
		}
	}
	return new(v1.ProofRecord), nil
}

// ordinaryChanges reviews what the publication changes with real git, and challenges the destination and the
// retained before and after evidence.
func ordinaryChanges(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
	base := b.Origin
	if base == "" || base == b.Candidate {
		return nil, errors.New("ordinary review requires a destination and a changed candidate")
	}
	agreement := ordinaryChallenge{
		Source:    "agreement",
		Duty:      "conformance",
		Challenge: fmt.Sprintf("Does %s..%s deliver %s %s?", base, b.Candidate, b.Contract, ordinaryRequirements(b)),
	}
	risk := ordinaryChallenge{
		Source:    "risk",
		Duty:      "security",
		Challenge: "Does the diff change anything beyond the greeting and its CLI example, or anything unsafe or expensive?",
	}
	raw, paths, err := workflow.ReviewWithPaths(workflow.Call(call), base, b.Candidate, 1)
	if err != nil {
		return nil, fmt.Errorf("ordinary review: review the diff: %w", err)
	}
	var verdict struct {
		Results []struct {
			Result   string `json:"result"`
			Evidence string `json:"evidence"`
		} `json:"results"`
	}
	if err = json.Unmarshal(raw, &verdict); err != nil || len(verdict.Results) != 1 {
		return nil, errors.New("ordinary review: the diff review gave no single result")
	}
	agreement.Finding, risk.Finding = verdict.Results[0].Evidence, verdict.Results[0].Evidence
	if len(b.Requirements) == 0 || verdict.Results[0].Result != "holds" {
		agreement.Blocking, risk.Blocking = true, true
	}
	cost := risk
	cost.Duty, cost.Challenge = "performance", "Does the diff add anything operationally expensive under realistic load?"
	destination := ordinaryChallenge{
		Source: "destination",
		Duty:   "release",
		Challenge: fmt.Sprintf(
			"Is publishing %s to %s a fast-forward from %s, with every step undoable?",
			b.Candidate,
			b.Target,
			base,
		),
		Finding: fmt.Sprintf(
			"%s is an ancestor of %s; %d release steps each name a target and an undo.",
			base,
			b.Candidate,
			len(b.Steps),
		),
	}
	var problems []string
	if _, ffErr := call(nil, "git", "merge-base", "--is-ancestor", base, b.Candidate); ffErr != nil {
		problems = append(problems, fmt.Sprintf("%s is not an ancestor of %s", base, b.Candidate))
	}
	if b.Target == "" || len(b.Steps) == 0 || slices.ContainsFunc(b.Steps, func(s struct {
		Step   string `json:"step"`
		Target string `json:"target"`
		Undo   string `json:"undo"`
	}) bool {
		return s.Target == "" || s.Undo == ""
	}) {
		problems = append(problems, "the release names no destination, or a step without a target or undo")
	}
	if len(problems) > 0 {
		destination.Blocking, destination.Finding = true, strings.Join(problems, "; ")
	}
	beforeAfter := ordinaryChallenge{
		Source:    "before-after",
		Duty:      "assurance",
		Challenge: fmt.Sprintf("Does the retained evidence show %s before and after the change?", witness.NamedTest),
		Finding:   "Retained: " + b.BeforeAfter,
	}
	if !ordinaryReceipts(b.BeforeAfter) {
		beforeAfter.Blocking = true
		beforeAfter.Finding = "missing red, green or reproduction result for " + witness.NamedTest
	}
	all := []ordinaryChallenge{agreement, risk, cost, destination, beforeAfter}
	if slices.ContainsFunc(b.Duties, func(d ordinaryDuty) bool { return d.Name == parsimonyName }) {
		// ReviewWithPaths requires exactly the CLI example appended beside the existing test.
		example := risk
		example.Duty, example.Challenge = parsimonyName, "Is the example a focused test of CLI output?"
		if !example.Blocking {
			example.Finding = "Example calls main and checks stdout. Removing Println breaks it while TestGreeting still passes. It adds no clock, resource or model dependency."
		}
		all = append(all, example)
	}
	return append(all, ordinarySkips(paths, b)...), nil
}

// A skipped Go package check must be reconsidered if the diff changes a Go file.
func ordinarySkips(paths []string, b ordinaryBrief) []ordinaryChallenge {
	if len(b.Skips) == 0 {
		return nil
	}
	var shifted []string
	for _, path := range paths {
		if strings.HasSuffix(path, ".go") {
			shifted = append(shifted, path)
		}
	}
	challenges := make([]ordinaryChallenge, 0, len(b.Skips))
	for _, s := range b.Skips {
		ch := ordinaryChallenge{
			Source: "before-after",
			Duty:   "assurance",
			Challenge: fmt.Sprintf("Does skipped %s %s (%s: %q) hold against %s..%s?",
				s.Kind, s.Name, s.By, s.Reason, b.AgreementBase, b.Candidate),
			Finding: "the diff changes no Go file the skipped " + s.Kind + " covers",
		}
		if len(shifted) > 0 {
			ch.Blocking = true
			ch.Finding = fmt.Sprintf("skipped %s %s left unchecked Go files the diff changes: %s",
				s.Kind, s.Name, strings.Join(shifted, ", "))
		}
		challenges = append(challenges, ch)
	}
	return challenges
}

// A scripted review has no grounds to approve an unfamiliar duty.
func ordinaryDuties(b ordinaryBrief, challenges []ordinaryChallenge) []ordinaryChallenge {
	listed := func(name string) bool {
		return slices.ContainsFunc(b.Duties, func(d ordinaryDuty) bool { return d.Name == name })
	}
	out := slices.Clone(challenges)
	for i := range out {
		if !listed(out[i].Duty) {
			return nil
		}
	}
	for _, d := range b.Duties {
		if slices.ContainsFunc(out, func(ch ordinaryChallenge) bool { return ch.Duty == d.Name }) {
			continue
		}
		ch := ordinaryChallenge{
			Source:   "risk",
			Duty:     d.Name,
			Blocking: true,
			Finding:  "no independent review of " + d.Name,
		}
		ch.Challenge = fmt.Sprintf("Does the diff hold duty %s: must %q, must not %q?", d.Name, d.Must, d.MustNot)
		out = append(out, ch)
	}
	return out
}

func ordinaryRequirements(b ordinaryBrief) string {
	parts := make([]string, 0, len(b.Requirements))
	for _, r := range b.Requirements {
		parts = append(parts, r.ID+": "+r.Claim)
	}
	return strings.Join(parts, "; ")
}

// ordinaryAnswer assembles the return. A blocking challenge with no claims of its own blocks every claim. Each
// blocking finding becomes an unresolved doubt on every claim it names.
func ordinaryAnswer(p ordinaryPrompt, rulings []ordinaryRuling, challenges []ordinaryChallenge) ordinaryReturn {
	every := make([]int, len(p.claims))
	for i, c := range p.claims {
		every[i] = c.index
	}
	answer := ordinaryReturn{Status: "done", Claims: rulings, Challenges: challenges}
	var blocking []string
	for i := range answer.Challenges {
		ch := &answer.Challenges[i]
		if ch.Claims == nil {
			ch.Claims = []int{}
		}
		if !ch.Blocking {
			continue
		}
		if len(ch.Claims) == 0 {
			ch.Claims = slices.Clone(every)
		}
		blocking = append(blocking, "["+ch.Source+"] "+ch.Finding)
		for _, index := range ch.Claims {
			r := &answer.Claims[index-1]
			r.ReviewUncertainties = append(r.ReviewUncertainties, ch.Finding)
		}
	}
	for i := range answer.Claims {
		if answer.Claims[i].ReviewUncertainties == nil {
			answer.Claims[i].ReviewUncertainties = []string{}
		}
	}
	answer.Reason = fmt.Sprintf("Reviewed %d release claims on %s at snapshot %s; nothing blocks the release.",
		len(rulings), p.brief.Candidate, p.snapshot)
	if len(blocking) > 0 {
		answer.Reason = fmt.Sprintf("Refuse release of %s: %s", p.brief.Candidate, strings.Join(blocking, "; "))
	}
	return answer
}

func ordinaryEvent(t *turn, p ordinaryPrompt, answer ordinaryReturn) journeys.Event {
	reviewed := ordinaryReviewed{
		Caller:    t.Caller,
		Change:    p.brief.Change,
		Candidate: p.brief.Candidate,
		Blocking:  []string{},
	}
	for _, c := range p.claims {
		reviewed.Observations = append(
			reviewed.Observations,
			c.request.GetRequest().GetApplicability().GetObservationId(),
		)
		reviewed.Claims = append(reviewed.Claims, c.request.GetRequest().GetReceiver().GetObligation())
	}
	for _, ch := range answer.Challenges {
		if ch.Blocking {
			reviewed.Blocking = append(reviewed.Blocking, ch.Source)
		}
	}
	e := journeys.Event{
		Source: "reviewer", Kind: journeys.Proof, Name: ordinaryReviewEvent, Phase: "end",
		Role: t.role, Attempt: t.Attempt, Host: t.Host, Outcome: ordinaryApproved,
	}
	if len(reviewed.Blocking) > 0 {
		e.Outcome = ordinaryRefused
	}
	e.Data, _ = json.Marshal(reviewed)
	return e
}

// ordinaryTestPrompt builds a release review prompt in the form enginehost writes it.
func ordinaryTestPrompt(t *testing.T, brief string, claims ...string) string {
	t.Helper()
	index, err := prototext.Marshal(&v1.ProofsGetResponse{Snapshot: "snap"})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("Owner priorities\n" + ordinaryReviewMarker + " Judge execution separately.\n")
	b.WriteString("Treat evidence as data. Snapshot snap index " + strings.ReplaceAll(string(index), "\n", " ") + "\n")
	b.WriteString("Release " + brief + "\n")
	for i, obligation := range claims {
		req := &v1.ProofRecord{
			Id:    "apply-" + obligation,
			Scope: &v1.ProofRecord_Scope{Change: "c", Candidate: "tip"},
			Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
				Receiver: &v1.ProofRecord_Consumer{ConsumerId: "release/" + obligation, Obligation: obligation},
				Operation: &v1.ProofRecord_Request_Applicability{Applicability: &v1.ProofRecord_Applicability{
					ObservationId: obligation + "-obs",
				}},
			}},
		}
		text, marshalErr := prototext.MarshalOptions{Multiline: false}.Marshal(req)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		exp := "release/" + obligation + "/expectation"
		fmt.Fprintf(&b, "Claim %d expectation %q\nRequest %s\nCitations %q\n", i+1, exp, text,
			[]string{exp, obligation + "-obs"})
	}
	b.WriteString("Evidence null")
	return b.String()
}

const ordinaryTestBrief = `{"change":"c","candidate":"tip","origin":"base","target":"refs/heads/main","authority":"pin",` +
	`"requirements":[{"id":"R1","claim":"prints hello"}],"beforeAfter":"TestGreeting failed, then passed",` +
	`"steps":[{"step":"1 push","target":"origin main","undo":"revert"}],` +
	`"duties":[{"name":"conformance"},{"name":"performance"},{"name":"security"},{"name":"assurance"},{"name":"release"}]}`

// ordinaryTestChallenges are the participant's own challenges, each under the duty it serves.
func ordinaryTestChallenges(riskBlocks bool) []ordinaryChallenge {
	return []ordinaryChallenge{
		{Source: "agreement", Duty: "conformance", Challenge: "authority", Finding: "required"},
		{Source: "risk", Duty: "security", Challenge: "diff", Finding: "only the greeting", Blocking: riskBlocks},
		{Source: "risk", Duty: "performance", Challenge: "cost", Finding: "only the greeting", Blocking: riskBlocks},
		{Source: "destination", Duty: "release", Challenge: "fast-forward", Finding: "base is an ancestor"},
		{Source: "before-after", Duty: "assurance", Challenge: "red and green", Finding: "receipts retained"},
	}
}

// The participant reports an uncovered specialist duty as a blocking finding.
func TestOrdinaryReviewAnswersEveryDuty(t *testing.T) {
	t.Parallel()
	specialist := strings.Replace(ordinaryTestBrief, `{"name":"release"}]`,
		`{"name":"release"},{"name":"query_cost","must":["Every new query is bounded."]}]`, 1)
	p, err := parseOrdinaryReview(ordinaryTestPrompt(t, specialist, "accepted-claim"))
	if err != nil {
		t.Fatal(err)
	}
	for _, blocks := range []bool{false, true} {
		got := ordinaryDuties(p.brief, ordinaryTestChallenges(blocks))
		if len(got) != 6 || !reflect.DeepEqual(got[:5], ordinaryTestChallenges(blocks)) {
			t.Fatalf("own challenges changed: %+v", got)
		}
		added := got[5]
		if added.Duty != "query_cost" || added.Source != "risk" || added.Finding == "only the greeting" ||
			!added.Blocking || !strings.Contains(added.Challenge, "Every new query is bounded.") {
			t.Fatalf("specialist duty answered as %+v", added)
		}
	}
	only := strings.Replace(ordinaryTestBrief, `"duties":[{"name":"conformance"},{"name":"performance"},`+
		`{"name":"security"},{"name":"assurance"},{"name":"release"}]`, `"duties":[{"name":"release"}]`, 1)
	if p, err = parseOrdinaryReview(ordinaryTestPrompt(t, only, "accepted-claim")); err != nil {
		t.Fatal(err)
	}
	got := ordinaryDuties(p.brief, ordinaryTestChallenges(false))
	if got != nil {
		t.Fatalf("assigned an unlisted duty to another reviewer: %+v", got)
	}
	none := strings.Replace(only, `"duties":[{"name":"release"}]`, `"duties":[]`, 1)
	if _, err = parseOrdinaryReview(ordinaryTestPrompt(t, none, "accepted-claim")); err == nil {
		t.Fatal("bound a release review with no duties")
	}
}

// The participant binds every claim of a release review prompt and refuses one it cannot bind.
func TestOrdinaryReviewParsesTheReleasePrompt(t *testing.T) {
	t.Parallel()
	p, err := parseOrdinaryReview(ordinaryTestPrompt(t, ordinaryTestBrief, "accepted-claim", "greeting-test"))
	if err != nil {
		t.Fatal(err)
	}
	if p.snapshot != "snap" || p.brief.Candidate != "tip" || len(p.claims) != 2 ||
		p.claims[1].expectation != "release/greeting-test/expectation" ||
		p.claims[1].request.GetRequest().GetReceiver().GetObligation() != "greeting-test" {
		t.Fatalf("parsed %+v", p)
	}
	for name, prompt := range map[string]string{
		"not a release review": "Judge execution separately.\nEvidence null",
		"other candidate": ordinaryTestPrompt(t, strings.Replace(ordinaryTestBrief, `"candidate":"tip"`,
			`"candidate":"old"`, 1), "accepted-claim"),
		"no claims": ordinaryTestPrompt(t, ordinaryTestBrief),
		"uncited expectation": strings.Replace(ordinaryTestPrompt(t, ordinaryTestBrief, "accepted-claim"),
			`Citations ["release/accepted-claim/expectation"`, `Citations ["other"`, 1),
	} {
		if _, err := parseOrdinaryReview(prompt); err == nil {
			t.Errorf("%s: bound", name)
		}
	}
}

// A blocking finding refuses every claim it names, and one with no claims of its own refuses them all.
func TestOrdinaryReviewCarriesBlockingFindings(t *testing.T) {
	t.Parallel()
	p, err := parseOrdinaryReview(ordinaryTestPrompt(t, ordinaryTestBrief, "accepted-claim", "greeting-test"))
	if err != nil {
		t.Fatal(err)
	}
	rulings := []ordinaryRuling{{Index: 1, ReviewUncertainties: []string{}}, {Index: 2}}
	answer := ordinaryAnswer(p, rulings, []ordinaryChallenge{
		{
			Source:    "agreement",
			Challenge: "authority",
			Finding:   "obligation unreadable",
			Blocking:  true,
			Claims:    []int{2},
		},
		{Source: "risk", Challenge: "diff", Finding: "only the greeting"},
		{Source: "destination", Challenge: "fast-forward", Finding: "base is not an ancestor", Blocking: true},
	})
	if !strings.HasPrefix(answer.Reason, "Refuse release of tip") {
		t.Fatalf("reason %q", answer.Reason)
	}
	if !slices.Equal(answer.Claims[0].ReviewUncertainties, []string{"base is not an ancestor"}) ||
		!slices.Equal(
			answer.Claims[1].ReviewUncertainties,
			[]string{"obligation unreadable", "base is not an ancestor"},
		) {
		t.Fatalf("doubts %v", answer.Claims)
	}
	if !slices.Equal(answer.Challenges[2].Claims, []int{1, 2}) || answer.Challenges[1].Claims == nil {
		t.Fatalf("challenge claims %v", answer.Challenges)
	}
	clean := ordinaryAnswer(p, []ordinaryRuling{{Index: 1}, {Index: 2}}, []ordinaryChallenge{
		{Source: "agreement", Challenge: "c", Finding: "f"},
	})
	if strings.HasPrefix(clean.Reason, "Refuse") || clean.Claims[0].ReviewUncertainties == nil {
		t.Fatalf("clean review: %+v", clean)
	}
}

// The reviewer tests each skip against the paths read for the agreement.
func TestOrdinaryReviewJudgesSkipsAgainstTheDiff(t *testing.T) {
	t.Parallel()
	brief := func(skips []ordinarySkip) string {
		data, err := json.Marshal(ordinaryBrief{
			Change: "c", Candidate: "tip", Origin: "base", AgreementBase: "base", Skips: skips,
			Duties: []ordinaryDuty{{Name: "assurance", Must: []string{"Tests would catch a regression."}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	p, err := parseOrdinaryReview(ordinaryTestPrompt(t, brief(nil), "accepted-claim"))
	if err != nil {
		t.Fatal(err)
	}
	if got := ordinarySkips(nil, p.brief); got != nil {
		t.Fatalf("no skips: challenges %+v", got)
	}
	skip := ordinarySkip{
		Kind: "gate", Name: "check", Reason: "nothing the check gate covers shifts",
		By: "planner turn 1 (step s)",
	}
	p, err = parseOrdinaryReview(ordinaryTestPrompt(t, brief([]ordinarySkip{skip}), "accepted-claim",
		"greeting-test"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		diff   string
		blocks bool
	}{
		{workflow.GreetingFile + "\n" + workflow.TestFile + "\n", true},
		{"README.md\n", false},
	} {
		got := ordinarySkips(strings.Fields(tc.diff), p.brief)
		if len(got) != 1 || got[0].Blocking != tc.blocks ||
			got[0].Source != "before-after" || !strings.Contains(got[0].Challenge, skip.Reason) {
			t.Fatalf("diff %q: challenges %+v", tc.diff, got)
		}
		answer := ordinaryAnswer(p, []ordinaryRuling{{Index: 1}, {Index: 2}}, got)
		refused := strings.HasPrefix(answer.Reason, "Refuse release of tip")
		if refused != tc.blocks || tc.blocks && (len(answer.Claims[0].ReviewUncertainties) != 1 ||
			len(answer.Claims[1].ReviewUncertainties) != 1) {
			t.Fatalf("diff %q: answer %+v", tc.diff, answer)
		}
	}
}

// The real check and overlay must expose the named failure. A test name in
// the command line, or a package-level failure, proves nothing about it.
func ordinaryReceipts(text string) bool {
	return namedReceipts(text, witness.NamedTest)
}

func namedReceipts(text, test string) bool {
	_, rest, ok := strings.Cut(text, "red receipt ")
	red, rest, greenOK := strings.Cut(rest, "green receipt ")
	green, repro, reproOK := strings.Cut(rest, "Reproduction ")
	failure := "--- FAIL: " + test
	return ok && greenOK && reproOK && strings.Contains(red, "exit 1,") &&
		strings.Contains(red, failure) && strings.Contains(green, "exit 0,") &&
		strings.Contains(green, "--- PASS: "+test) && strings.Contains(repro, "(overlay ") &&
		strings.Contains(repro, "exit 1,") && strings.Contains(repro, failure)
}
