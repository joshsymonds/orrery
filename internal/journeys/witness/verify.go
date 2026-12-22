// Package witness is the scripted verifier of the delivery journey's proof. It runs as the verifier role in a real
// read-only step session that enginehost.ProofModel starts for a stage review. That prompt pins a proof snapshot to
// the session and closes with the review request, its citations and its evidence. Verify reads the request from the
// prompt. It then reads the cited expectation, observation, manifest and member outputs with the session's own
// proof_get tool at the pinned snapshot and rules on TestGreeting at the receiver's candidate from what it read. It
// judges a stage review, or a joint request: an applicability request whose prompt also names one cited expectation
// to review, answered with the applicability ruling and both verdicts from one set of reads. Every other request is
// refused with an error, so the step ends without a result.
package witness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/selection"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// Call runs argv in the verifier's step session with input on its standard input and returns its standard output.
type Call func(input []byte, argv ...string) ([]byte, error)

// NamedTest is the Go test that witnesses the greeting.
const NamedTest = "TestGreeting"

const done = "done"
const orreryBin = "/bin/orrery"

// The outcomes a review verdict takes, as the review's return schema names them.
const (
	succeeded     = "SUCCEEDED"
	failed        = "FAILED"
	missing       = "MISSING"
	contradictory = "CONTRADICTORY"
)

// ErrUnsupported refuses a request other than a stage review of cited observations or a joint request, such as a
// selection, a plain applicability or recovery ruling, a claim identification or a witness review that carries its own
// evidence.
var ErrUnsupported = errors.New("witness: the verifier judges only a stage review of cited observations")

// errUnread marks a proof_get the session refused, or answered other than at the pinned snapshot.
var errUnread = errors.New("witness: proof_get unread")

// ruling is the step's structured return for a stage review, with the fields enginehost.ProofModel's review schema
// requires and no others.
type ruling struct {
	Status          string   `json:"status"`
	Reason          string   `json:"reason"`
	Uncertainties   []string `json:"uncertainties"`
	Execution       string   `json:"execution"`
	Assertion       string   `json:"assertion"`
	ExecutionReason string   `json:"executionReason"`
	AssertionReason string   `json:"assertionReason"`
}

// Verify judges the stage review the prompt asks for from reads made through call, and returns the step's structured
// return. It returns an error, and no ruling, for a prompt that pins no snapshot or asks for anything but a stage
// review, and when ctx ends.
func Verify(ctx context.Context, call Call, prompt string) (json.RawMessage, error) {
	snapshot, req, expectation, err := parse(prompt)
	if err != nil {
		return nil, err
	}
	v := &verifier{call: call, change: req.GetScope().GetChange(), snapshot: snapshot}
	if expectation != "" {
		return v.joint(ctx, req, expectation)
	}
	if req.GetRequest().GetReview() == nil {
		return nil, ErrUnsupported
	}
	r, err := v.review(ctx, req.GetRequest().GetReceiver(), req.GetRequest().GetReview())
	if err != nil {
		return nil, err
	}
	return encode("ruling", r)
}

// encode is the step's structured return of value, what it is naming any encoding failure.
func encode(what string, value any) (json.RawMessage, error) {
	out, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("witness: encode %s: %w", what, err)
	}
	return out, nil
}

// pinnedIndex matches the snapshot ProofModel pins in the prompt and the index page it read at that snapshot.
var pinnedIndex = regexp.MustCompile(`Snapshot (\S+) index (.*)$`)

// Receiver identifies the exact consumer addressed by this pinned witness question.
func Receiver(prompt string) (*v1.ProofRecord_Consumer, error) {
	_, req, _, err := parse(prompt)
	if err != nil {
		return nil, err
	}
	receiver := req.GetRequest().GetReceiver()
	if receiver == nil {
		return nil, errors.New("witness: missing receiver")
	}
	return receiver, nil
}

// parse returns the pinned snapshot, the request and, for a joint request, the expectation it names for review.
// ProofModel closes the prompt with three lines: the request in protobuf text, its citations and its evidence in JSON.
// A stage review or joint request carries no evidence of its own.
func parse(prompt string) (snapshot string, req *v1.ProofRecord, expectation string, err error) {
	q, err := parseRequest(prompt)
	if err == nil && q.evidence != noEvidence {
		err = ErrUnsupported
	}
	if err != nil {
		return "", nil, "", err
	}
	return q.snapshot, q.req, q.expectation, nil
}

// noEvidence closes a prompt whose verifier must read the evidence itself.
const noEvidence = "null"

// question is what a ProofModel prompt pins.
type question struct {
	snapshot, expectation, evidence string
	req                             *v1.ProofRecord
}

func parseRequest(prompt string) (question, error) {
	var zero question
	malformed := errors.New("witness: the prompt names no pinned snapshot and request")
	lines := strings.Split(strings.TrimRight(prompt, "\n"), "\n")
	const tail = 3
	if len(lines) <= tail {
		return zero, malformed
	}
	closing := lines[len(lines)-tail:]
	text, isRequest := strings.CutPrefix(closing[0], "Request ")
	citations, isCitations := strings.CutPrefix(closing[1], "Citations ")
	evidence, isEvidence := strings.CutPrefix(closing[2], "Evidence ")
	req := new(v1.ProofRecord)
	if !isRequest || !isCitations || !isEvidence || prototext.Unmarshal([]byte(text), req) != nil {
		return zero, malformed
	}
	for i, line := range slices.Backward(lines[:len(lines)-tail]) {
		match := pinnedIndex.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		index := new(v1.ProofsGetResponse)
		if prototext.Unmarshal([]byte(match[2]), index) != nil || index.GetSnapshot() != match[1] {
			return zero, malformed
		}
		expectation, err := reviewed(prompt, lines[:i], req, citations)
		if err != nil {
			return zero, err
		}
		return question{
			snapshot:    match[1],
			expectation: expectation,
			evidence:    strings.TrimSpace(evidence),
			req:         req,
		}, nil
	}
	return zero, malformed
}

// The instructions a joint request carries: ProofModel's applicability and review instructions, and the line before
// the pinned snapshot that names, in Go quoting, the expectation to review.
const (
	applicabilityInstruction = "Compare both exact manifests"
	reviewInstruction        = "Judge execution separately"
	reviewLine               = "Review expectation "
)

// reviewed returns the expectation a joint request names for review, or "" for any other request. A joint request is
// an applicability request whose prompt carries both instructions and, before the pinned snapshot, exactly one review
// line naming an expectation among its citations. A prompt with only some of these is malformed.
func reviewed(prompt string, before []string, req *v1.ProofRecord, citations string) (string, error) {
	malformed := errors.New("witness: a joint request needs both instructions, an applicability request and one " +
		"cited expectation to review")
	var ids []string
	for _, line := range before {
		quoted, named := strings.CutPrefix(line, reviewLine)
		if !named {
			continue
		}
		id, err := strconv.Unquote(quoted)
		if err != nil || id == "" || strconv.Quote(id) != quoted {
			return "", malformed
		}
		ids = append(ids, id)
	}
	both := strings.Contains(prompt, applicabilityInstruction) && strings.Contains(prompt, reviewInstruction)
	if len(ids) == 0 && !both {
		return "", nil
	}
	if len(ids) != 1 || !both || req.GetRequest().GetApplicability() == nil ||
		!slices.Contains(cited(citations), ids[0]) {
		return "", malformed
	}
	return ids[0], nil
}

// cited returns the record ids of a Citations line, a Go-quoted list such as ["a" "b"], or nil if it does not decode.
func cited(list string) []string {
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

// verifier reads one Change's proof through a session pinned to one snapshot.
type verifier struct {
	call             Call
	change, snapshot string
	// shared holds the records this prompt's reads already answered at the snapshot, so a joint request's
	// applicability and review checks read each once. It is nil, and nothing is shared, for any other request. A read
	// that fails or finds nothing is never held.
	shared map[string]*v1.ProofRecord
}

// read runs proof_get with q at the pinned snapshot in the participant's session.
func (v *verifier) read(ctx context.Context, q stepmcp.ProofQuery) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("witness: proof_get: %w", err)
	}
	q.Change, q.Snapshot = v.change, v.snapshot
	input, err := json.Marshal(q)
	if err != nil {
		return nil, fmt.Errorf("witness: encode proof_get input: %w", err)
	}
	out, err := v.call(input, orreryBin, "tool", "proof_get")
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("witness: proof_get: %w", ctxErr)
		}
		return nil, errUnread
	}
	return out, nil
}

func (v *verifier) get(ctx context.Context, q stepmcp.ProofQuery) (*v1.ProofsGetResponse, error) {
	out, err := v.read(ctx, q)
	if err != nil {
		return nil, err
	}
	page := new(v1.ProofsGetResponse)
	if protojson.Unmarshal(bytes.TrimSpace(out), page) != nil || page.GetSnapshot() != v.snapshot {
		return nil, errUnread
	}
	return page, nil
}

// record reads the record id, or returns the one this prompt already read when the verifier shares reads. found is
// false when the session did not answer it at the pinned snapshot.
func (v *verifier) record(ctx context.Context, id string) (rec *v1.ProofRecord, found bool, err error) {
	if held, ok := v.shared[id]; ok {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, false, fmt.Errorf("witness: proof_get: %w", ctxErr)
		}
		return held, true, nil
	}
	page, err := v.get(ctx, stepmcp.ProofQuery{RecordID: id})
	if errors.Is(err, errUnread) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	i := slices.IndexFunc(page.GetRecords(), func(r *v1.ProofRecord) bool { return r.GetId() == id })
	if i < 0 {
		return nil, false, nil
	}
	rec = page.GetRecords()[i]
	if v.shared != nil {
		v.shared[id] = rec
	}
	return rec, true, nil
}

// judgment collects what the reads established about one review.
type judgment struct {
	// subject names the tests the review rules on.
	candidate, snapshot, subject, requirement string
	red                                       bool
	// gaps are evidence that is unreadable or belongs to another receiver, candidate or member. Any gap leaves the
	// review without applicable evidence.
	gaps []string
	// executed describes each cited observation that ran at the candidate.
	executed []string
	// outcomes and findings are the assertion's outcome and its evidence in each cited member.
	outcomes, findings []string
	// doubts are findings that leave the assertion unresolved.
	doubts []string
}

func (j *judgment) gapf(format string, args ...any) {
	j.gaps = append(j.gaps, fmt.Sprintf(format, args...))
}

// review judges review for receiver: execution from the cited observations and their manifests, and the assertion
// from NamedTest's result in the outputs of the expected member.
func (v *verifier) review(ctx context.Context,
	receiver *v1.ProofRecord_Consumer, review *v1.ProofRecord_Review,
) (ruling, error) {
	candidate := receiver.GetScope().GetCandidate()
	if candidate == "" || v.change == "" || len(review.GetObservationIds()) == 0 ||
		len(review.GetExpectationIds()) == 0 {
		return ruling{}, ErrUnsupported
	}
	j := &judgment{
		red:         receiver.GetPhase() == "red",
		requirement: receiver.GetRequirement(),
		candidate:   candidate,
		snapshot:    v.snapshot,
		subject:     "the tests each member selected",
	}
	bound, err := v.expectations(ctx, review.GetExpectationIds(), receiver, j)
	if err != nil {
		return ruling{}, err
	}
	for _, id := range review.GetObservationIds() {
		if readErr := v.observation(ctx, id, bound, j); readErr != nil {
			return ruling{}, readErr
		}
	}
	assertion := review.GetAssertion()
	if assertion == "" && len(bound) == 1 {
		assertion = bound[0].GetAssertion()
	}
	return j.rule(receiver.GetObligation(), assertion), nil
}

// expectations reads each cited expectation and returns those bound to receiver.
func (v *verifier) expectations(ctx context.Context,
	ids []string, receiver *v1.ProofRecord_Consumer, j *judgment,
) ([]*v1.ProofRecord_Expectation, error) {
	var bound []*v1.ProofRecord_Expectation
	for _, id := range ids {
		rec, found, err := v.record(ctx, id)
		if err != nil {
			return nil, err
		}
		exp := rec.GetExpectation()
		switch {
		case !found || exp == nil:
			j.gapf("expectation %s is not readable at snapshot %s", id, j.snapshot)
		case !proto.Equal(exp.GetConsumer(), receiver):
			j.gapf("expectation %s is bound to obligation %s at candidate %s, not to this receiver", id,
				exp.GetConsumer().GetObligation(), exp.GetConsumer().GetScope().GetCandidate())
		default:
			bound = append(bound, exp)
		}
	}
	return bound, nil
}

// observation reads the cited observation id and its manifest, and judges NamedTest in each bound member it reports.
func (v *verifier) observation(ctx context.Context, id string, bound []*v1.ProofRecord_Expectation, j *judgment) error {
	rec, found, err := v.record(ctx, id)
	if err != nil {
		return err
	}
	obs := rec.GetObservation()
	if !found || obs == nil {
		j.gapf("observation %s is not readable at snapshot %s", id, j.snapshot)
		return nil
	}
	if at := rec.GetScope(); at.GetCandidate() != j.candidate || at.GetChange() != v.change {
		j.gapf("observation %s was filed for candidate %s, not %s", id, at.GetCandidate(), j.candidate)
		return nil
	}
	if readErr := v.manifest(ctx, id, obs.GetManifestId(), j); readErr != nil {
		return readErr
	}
	if obs.ExitCode == nil {
		j.gapf("observation %s records no exit status", id)
		return nil
	}
	j.executed = append(j.executed, fmt.Sprintf("observation %s ran manifest %s at candidate %s and exited %d",
		id, obs.GetManifestId(), j.candidate, obs.GetExitCode()))
	for _, exp := range bound {
		i := slices.IndexFunc(obs.GetMembers(), func(m *v1.ProofRecord_Member) bool {
			return m.GetName() == exp.GetMember()
		})
		if i < 0 {
			j.gapf("observation %s reports no member %s", id, exp.GetMember())
			continue
		}
		m := obs.GetMembers()[i]
		if m.GetWitness() != exp.GetWitness() {
			j.gapf(
				"member %s of observation %s witnesses %s, not %s",
				m.GetName(),
				id,
				m.GetWitness(),
				exp.GetWitness(),
			)
			continue
		}
		tests, readErr := v.results(ctx, id, m, j)
		if readErr != nil {
			return readErr
		}
		if len(tests) == 0 {
			j.judge(missing, "no recorded command selected a test by its exact name", m.GetName(), id)
		}
		for _, t := range tests {
			outcome, why := t.assess(m.GetState(), obs.GetExitCode(), j.red)
			j.judge(outcome, why, m.GetName(), id)
		}
	}
	return nil
}

// judge records the assertion's outcome in member of observation, and why.
func (j *judgment) judge(outcome, why, member, observation string) {
	finding := fmt.Sprintf("%s in member %s of observation %s at candidate %s", why, member, observation, j.candidate)
	j.outcomes, j.findings = append(j.outcomes, outcome), append(j.findings, finding)
	if outcome == missing || outcome == contradictory {
		j.doubts = append(j.doubts, finding)
	}
}

// tested is the terminal results one test reported in a member's outputs.
type tested struct {
	name    string
	actions []string
	exit    *int32
}

// manifest reads the manifest id of the observation and checks that it measured the candidate, as both the
// candidate and HEAD selection bases.
func (v *verifier) manifest(ctx context.Context, observation, id string, j *judgment) error {
	rec, found, err := v.record(ctx, id)
	if err != nil {
		return err
	}
	m := rec.GetManifest()
	if !found || m == nil {
		j.gapf("manifest %s of observation %s is not readable at snapshot %s", id, observation, j.snapshot)
		return nil
	}
	measured := map[string]string{}
	for _, in := range m.GetSelectionBases() {
		measured[in.GetName()] = in.GetIdentity()
	}
	if measured["candidate"] != j.candidate || measured["HEAD"] != j.candidate {
		j.gapf("manifest %s measured candidate %q and HEAD %q, not %s", id, measured["candidate"], measured["HEAD"],
			j.candidate)
	}
	return nil
}

// The reporter saves stdout, stderr and command in that order. Judge every
// exact selection against its own stdout and require the agreed witness.
func (v *verifier) results(
	ctx context.Context,
	observation string,
	m *v1.ProofRecord_Member,
	j *judgment,
) ([]tested, error) {
	var stdout []byte
	var selected []tested
	for _, out := range m.GetOutputs() {
		data, err := v.output(ctx, stepmcp.ProofQuery{
			ObservationID: observation, Run: out.GetRun(), Kind: out.GetKind(), Name: out.GetName(),
		})
		if errors.Is(err, errUnread) {
			j.gapf("output %s of observation %s is not readable at snapshot %s", out.GetName(), observation, j.snapshot)
			continue
		}
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != out.GetSha256() {
			j.gapf("output %s of observation %s does not match its recorded digest", out.GetName(), observation)
			continue
		}
		switch name := out.GetName(); {
		case strings.HasSuffix(name, "-stdout"):
			stdout = data
		case strings.HasSuffix(name, "-command"):
			var command struct {
				ExitCode *int32 `json:"exitCode"`
			}
			if decodeErr := json.Unmarshal(data, &command); decodeErr != nil {
				j.gapf("unreadable command %s", name)
				continue
			}
			for _, test := range selectedTests(data) {
				selected = append(
					selected,
					tested{exit: command.ExitCode, name: test, actions: resultsOf(stdout, test)},
				)
			}
		}
	}
	for _, required := range v.requiredTests(m.GetName(), j.requirement) {
		if !slices.ContainsFunc(selected, func(test tested) bool { return test.name == required }) {
			j.gapf("member %s did not select %s", m.GetName(), required)
		}
	}
	return selected, nil
}

// The release recipe checks all the Change's claims. Fulfillment asks about
// each Requirement separately, including both claims of the successor.
func (v *verifier) requiredTests(member, requirement string) []string {
	if member == "accepted-claim" {
		if v.change == director.CorrectiveChangeID && requirement == "" {
			return []string{NamedTest, "TestFarewell"}
		}
		if v.change == director.JointChangeID || (v.change == director.CorrectiveChangeID && requirement == "R2") {
			return []string{"TestFarewell"}
		}
	}
	return []string{NamedTest}
}

// assess is the assertion's outcome in one member: test's single terminal result, which the member's state and the
// run's exit status must agree with.
func (t tested) assess(state v1.ProofRecord_Outcome, exit int32, red bool) (outcome, why string) {
	// A successful red reporter may wrap a failed capture. Require
	// both the member failure and the digest-checked command status.
	if red && exit == 0 && state == v1.ProofRecord_OUTCOME_FAILED && t.exit != nil && *t.exit == 1 {
		exit = *t.exit
	}
	test, actions := t.name, t.actions
	switch {
	case len(actions) == 0:
		return missing, test + " reported no result, and a passing package does not witness it"
	case len(actions) > 1:
		return missing, fmt.Sprintf("%s reported %d results (%s)", test, len(actions), strings.Join(actions, ", "))
	case actions[0] == "pass" && state == v1.ProofRecord_OUTCOME_SUCCEEDED && exit == 0:
		return succeeded, test + " passed"
	case actions[0] == "fail" && state != v1.ProofRecord_OUTCOME_SUCCEEDED && exit != 0:
		return failed, fmt.Sprintf("%s failed and the run exited %d", test, exit)
	case actions[0] == "skip":
		return missing, test + " was skipped"
	default:
		return contradictory, fmt.Sprintf("%s ended %s, but the member reported %s and the run exited %d",
			test, actions[0], state, exit)
	}
}

// rule is the review's return. A gap leaves both verdicts MISSING. Otherwise execution succeeded and the assertion
// takes its most severe outcome across the cited members.
func (j *judgment) rule(obligation, assertion string) ruling {
	r := ruling{Status: done, Uncertainties: []string{}}
	if len(j.gaps) > 0 {
		gaps := strings.Join(j.gaps, "; ")
		r.Execution, r.Assertion = missing, missing
		r.ExecutionReason = fmt.Sprintf(
			"No applicable run of %s at candidate %s was read: %s",
			j.subject,
			j.candidate,
			gaps,
		)
		r.AssertionReason = fmt.Sprintf(
			"%q has no applicable evidence at candidate %s: %s",
			assertion,
			j.candidate,
			gaps,
		)
		r.Uncertainties = j.gaps
	} else {
		r.Execution = succeeded
		r.ExecutionReason = strings.Join(j.executed, "; ")
		r.Assertion = missing
		for _, outcome := range []string{contradictory, failed, missing, succeeded} {
			if slices.Contains(j.outcomes, outcome) {
				r.Assertion = outcome
				break
			}
		}
		r.AssertionReason = fmt.Sprintf("%s, for %q", strings.Join(j.findings, "; "), assertion)
		r.Uncertainties = append(r.Uncertainties, j.doubts...)
	}
	r.Reason = fmt.Sprintf("Obligation %s at candidate %s, read at snapshot %s: execution %s, assertion %s.",
		obligation, j.candidate, j.snapshot, r.Execution, r.Assertion)
	return r
}

// jointRuling is the step's return for a joint request: the applicability ruling and the review's verdicts, flat, with
// the review's doubts in reviewUncertainties, kept apart from applicability, and no top-level uncertainties.
type jointRuling struct {
	applied
	Execution           string   `json:"execution"`
	Assertion           string   `json:"assertion"`
	ExecutionReason     string   `json:"executionReason"`
	AssertionReason     string   `json:"assertionReason"`
	ReviewUncertainties []string `json:"reviewUncertainties"`
}

// Check coverage before reviewing the named expectation. Both judgments
// use the same snapshot and share reads of the observation and manifest.
func (v *verifier) joint(ctx context.Context, req *v1.ProofRecord, expectation string) (json.RawMessage, error) {
	v.shared = map[string]*v1.ProofRecord{}
	a, err := v.applicability(ctx, req)
	if err != nil {
		return nil, err
	}
	out := jointRuling{applied: a}
	if a.Action != succeeded {
		out.Execution, out.Assertion = missing, missing
		out.ReviewUncertainties = []string{}
		return encode("joint ruling", out)
	}
	r, err := v.review(ctx, req.GetRequest().GetReceiver(), &v1.ProofRecord_Review{
		ObservationIds: []string{req.GetRequest().GetApplicability().GetObservationId()},
		ExpectationIds: []string{expectation},
	})
	if err != nil {
		return nil, err
	}
	out.Execution, out.Assertion = r.Execution, r.Assertion
	out.ExecutionReason, out.AssertionReason = r.ExecutionReason, r.AssertionReason
	out.ReviewUncertainties = r.Uncertainties
	return encode("joint ruling", out)
}

// Choose inspects the single required obligation on a fresh stage inventory, rules on an applicability request, or
// rules on a joint request as Verify does. A prior on a single selection must match exactly.
func Choose(ctx context.Context, call Call, prompt string) (json.RawMessage, error) {
	snapshot, req, expectation, err := parse(prompt)
	if err != nil {
		return nil, err
	}
	v := verifier{call: call, change: req.GetScope().GetChange(), snapshot: snapshot}
	if expectation != "" {
		return v.joint(ctx, req, expectation)
	}
	if req.GetRequest().GetApplicability() != nil {
		a, appErr := v.applicability(ctx, req)
		if appErr != nil {
			return nil, appErr
		}
		return encode("applicability", a)
	}
	return v.choose(ctx, req, prompt)
}

func (v *verifier) choose(ctx context.Context, req *v1.ProofRecord, prompt string) (json.RawMessage, error) {
	sel := req.GetRequest().GetSelection()
	if len(sel.GetObligationIds()) != 1 || len(sel.GetManifestIds()) != 1 {
		return nil, ErrUnsupported
	}
	v.shared = make(map[string]*v1.ProofRecord)
	item, found, err := v.record(ctx, sel.ObligationIds[0])
	if err != nil {
		return nil, err
	}
	obligation := item.GetObligation()
	if !found || !obligation.GetRequired() || !proto.Equal(obligation.GetConsumer(), req.GetRequest().GetReceiver()) {
		return nil, errors.New("selection missing required receiver")
	}
	j := judgment{candidate: req.GetScope().GetCandidate(), snapshot: v.snapshot}
	if manifestErr := v.manifest(ctx, "requested", sel.ManifestIds[0], &j); manifestErr != nil {
		return nil, manifestErr
	}
	if len(j.gaps) > 0 {
		return nil, errors.New("missing live selection manifest")
	}
	if checkErr := v.expectationsPresent(ctx, obligation); checkErr != nil {
		return nil, checkErr
	}
	lines := strings.Split(strings.TrimRight(prompt, "\n"), "\n")
	ids := cited(strings.TrimPrefix(lines[len(lines)-2], "Citations "))
	for _, id := range ids {
		if v.shared[id] != nil {
			continue
		}
		reuse, readErr := v.sameRun(ctx, req, id, obligation, sel.ManifestIds[0])
		if readErr != nil {
			return nil, readErr
		}
		if reuse {
			return encode("reuse", map[string]any{
				"status":         done,
				"action":         "reuse",
				"observation":    id,
				"separateSample": false,
				"uncertainties":  []string{},
				"reason":         "The same measurement succeeded for the requested witness at " + j.candidate,
				"basis":          "The observation has the same manifest as " + sel.ManifestIds[0],
			})
		}
	}
	answer, err := json.Marshal(
		map[string]any{
			"status":         done,
			"reason":         "Measure the required " + obligation.GetRecipe() + " at the inspected candidate.",
			"uncertainties":  []string{},
			"action":         "run",
			"observation":    "",
			"basis":          "",
			"separateSample": false,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("selection: %w", err)
	}
	return answer, nil
}

// sameRun accepts a cited observation only for the same candidate, exact inputs
// and successful witnesses. The new receiver still has to assess the result.
func (v *verifier) sameRun(
	ctx context.Context,
	req *v1.ProofRecord,
	id string,
	ob *v1.ProofRecord_Obligation,
	manifest string,
) (bool, error) {
	rec, ok, err := v.record(ctx, id)
	if err != nil || !ok || rec.GetObservation() == nil ||
		rec.GetScope().GetCandidate() != req.GetRequest().GetReceiver().GetScope().GetCandidate() ||
		rec.GetScope().GetTarget() != req.GetRequest().GetReceiver().GetScope().GetTarget() ||
		rec.GetScope().GetRepository() != req.GetRequest().GetReceiver().GetScope().GetRepository() ||
		rec.GetScope().GetDeliverySnapshot() != req.GetRequest().GetReceiver().GetScope().GetDeliverySnapshot() ||
		rec.GetScope().GetChange() != v.change {
		return false, err
	}
	for _, exp := range ob.GetExpectationIds() {
		if !selection.Succeeded(rec.GetObservation(), v.shared[exp].GetExpectation()) {
			return false, nil
		}
	}
	prior, ok, err := v.record(ctx, rec.GetObservation().GetManifestId())
	return ok && proto.Equal(v.shared[manifest].GetManifest(), prior.GetManifest()), err
}

// applied is the step's return for an applicability request.
type applied struct {
	Action string `json:"action"`
	Basis  string `json:"basis"`
	Reason string `json:"reason"`
	Status string `json:"status"`
}

// applicability requires the observed manifest to cover this exact receiver.
// Evidence quality and test outcomes are separate review decisions.
func (v *verifier) applicability(ctx context.Context, req *v1.ProofRecord) (applied, error) {
	app := req.GetRequest().GetApplicability()
	id := app.GetObservationId()
	rec, found, err := v.record(ctx, id)
	if err != nil {
		return applied{}, err
	}
	obs := rec.GetObservation()
	j := judgment{candidate: req.GetScope().GetCandidate(), snapshot: v.snapshot}
	if !found || obs == nil || obs.GetManifestId() != app.GetSourceManifestId() ||
		rec.GetScope().GetCandidate() != j.candidate ||
		rec.GetScope().GetChange() != v.change ||
		len(req.GetUncertainties()) > 0 {
		j.gapf("unbound observation %s", id)
	}
	for _, member := range app.GetRequired().GetMembers() {
		if !slices.ContainsFunc(
			obs.GetMembers(),
			func(m *v1.ProofRecord_Member) bool { return m.GetName() == member },
		) {
			j.gapf("missing member %s", member)
		}
	}
	if readErr := v.manifest(ctx, id, app.GetSourceManifestId(), &j); readErr != nil {
		return applied{}, readErr
	}
	if checkErr := v.compare(ctx, app, &j); checkErr != nil {
		return applied{}, checkErr
	}
	a := applied{
		Action: succeeded, Basis: app.GetSourceManifestId(), Status: done,
		Reason: "The requested members ran against the same reviewed manifest at " + j.candidate,
	}
	if len(j.gaps) > 0 {
		a.Action, a.Reason = missing, strings.Join(j.gaps, ", ")
	}
	return a, nil
}

func (v *verifier) expectationsPresent(ctx context.Context, obligation *v1.ProofRecord_Obligation) error {
	if len(obligation.GetExpectationIds()) == 0 {
		return errors.New("empty expectation list")
	}
	for _, id := range obligation.GetExpectationIds() {
		exp, ok, readErr := v.record(ctx, id)
		if readErr != nil {
			return readErr
		}
		if !ok || exp.GetExpectation() == nil {
			return errors.New("missing selection expectation")
		}
	}
	return nil
}

func (v *verifier) compare(ctx context.Context, app *v1.ProofRecord_Applicability, j *judgment) error {
	if app.GetSourceManifestId() != app.GetReceiverManifestId() {
		source, _, readErr := v.record(ctx, app.GetSourceManifestId())
		if readErr != nil {
			return readErr
		}
		receiver, ok, readErr := v.record(ctx, app.GetReceiverManifestId())
		if readErr != nil {
			return readErr
		}
		if !ok || !proto.Equal(source.GetManifest(), receiver.GetManifest()) {
			j.gapf("different manifest for %s", app.GetObservationId())
		}
	}
	return nil
}

// Image replies contain a file description without an echoed snapshot.
// results checks its bytes against the member digest read at the pinned snapshot.
func (v *verifier) output(ctx context.Context, q stepmcp.ProofQuery) ([]byte, error) {
	if q.Kind == "artifact" && strings.HasSuffix(q.Name, ".png") {
		out, err := v.read(ctx, q)
		if err != nil {
			return nil, err
		}
		return ReadPNG(out)
	}
	page, err := v.get(ctx, q)
	if err != nil {
		return nil, err
	}
	return page.GetArtifact(), nil
}
