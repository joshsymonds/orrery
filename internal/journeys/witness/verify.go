// Package witness is the scripted verifier of the delivery journey's proof. It runs as the verifier role in a real
// read-only step session that enginehost.ProofModel starts for a stage review. That prompt pins a proof snapshot to
// the session and closes with the review request, its citations and its evidence. Verify reads the request from the
// prompt. It then reads the cited expectation, observation, manifest and member outputs with the session's own
// proof_get tool at the pinned snapshot and rules on TestGreeting at the receiver's candidate from what it read. It
// judges only a stage review. Every other request is refused with an error, so the step ends without a result.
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
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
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

// ErrUnsupported refuses a request other than a stage review of cited observations, such as a selection, an
// applicability or recovery ruling, a claim identification or a witness review that carries its own evidence.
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
	return verify(ctx, call, prompt, false)
}

// verify is Verify, ruling in each cited member on NamedTest, or, when selected, on every test that member's own
// recorded commands selected by exact name.
func verify(ctx context.Context, call Call, prompt string, selected bool) (json.RawMessage, error) {
	snapshot, req, err := parse(prompt)
	if err != nil {
		return nil, err
	}
	v := &verifier{call: call, change: req.GetScope().GetChange(), snapshot: snapshot, selected: selected}
	if req.GetRequest().GetReview() == nil {
		return nil, ErrUnsupported
	}
	r, err := v.review(ctx, req)
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("witness: encode ruling: %w", err)
	}
	return out, nil
}

// pinnedIndex matches the snapshot ProofModel pins in the prompt and the index page it read at that snapshot.
var pinnedIndex = regexp.MustCompile(`Snapshot (\S+) index (.*)$`)

// parse returns the pinned snapshot and the request of a stage review prompt. ProofModel closes the prompt with three
// lines: the request in protobuf text, its citations and its evidence in JSON. A stage review carries no evidence of
// its own.
func parse(prompt string) (string, *v1.ProofRecord, error) {
	malformed := errors.New("witness: the prompt names no pinned snapshot and request")
	lines := strings.Split(strings.TrimRight(prompt, "\n"), "\n")
	const tail = 3
	if len(lines) <= tail {
		return "", nil, malformed
	}
	closing := lines[len(lines)-tail:]
	text, isRequest := strings.CutPrefix(closing[0], "Request ")
	_, isCitations := strings.CutPrefix(closing[1], "Citations ")
	evidence, isEvidence := strings.CutPrefix(closing[2], "Evidence ")
	req := new(v1.ProofRecord)
	if !isRequest || !isCitations || !isEvidence || prototext.Unmarshal([]byte(text), req) != nil {
		return "", nil, malformed
	}
	if strings.TrimSpace(evidence) != "null" {
		return "", nil, ErrUnsupported
	}
	for _, line := range slices.Backward(lines[:len(lines)-tail]) {
		match := pinnedIndex.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		index := new(v1.ProofsGetResponse)
		if prototext.Unmarshal([]byte(match[2]), index) != nil || index.GetSnapshot() != match[1] {
			return "", nil, malformed
		}
		return match[1], req, nil
	}
	return "", nil, malformed
}

// verifier reads one Change's proof at one snapshot through the step session's proof_get. A selected verifier rules on
// the tests each member's commands selected (VerifySelected), and any other on NamedTest.
type verifier struct {
	call             Call
	change, snapshot string
	selected         bool
}

// get runs proof_get with q at the pinned snapshot. It returns errUnread when the session refuses the read or answers
// at another snapshot, and the context's error once ctx ends.
func (v *verifier) get(ctx context.Context, q stepmcp.ProofQuery) (*v1.ProofsGetResponse, error) {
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
	page := new(v1.ProofsGetResponse)
	if protojson.Unmarshal(bytes.TrimSpace(out), page) != nil || page.GetSnapshot() != v.snapshot {
		return nil, errUnread
	}
	return page, nil
}

// record reads the record id. found is false when the session did not answer it at the pinned snapshot.
func (v *verifier) record(ctx context.Context, id string) (rec *v1.ProofRecord, found bool, err error) {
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
	return page.GetRecords()[i], true, nil
}

// judgment collects what the reads established about one review.
type judgment struct {
	// subject names the tests the review rules on.
	candidate, snapshot, subject string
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

// review judges a stage review: execution from the cited observations and their manifests, and the assertion from
// NamedTest's result in the outputs of the expected member.
func (v *verifier) review(ctx context.Context, req *v1.ProofRecord) (ruling, error) {
	receiver := req.GetRequest().GetReceiver()
	review := req.GetRequest().GetReview()
	candidate := receiver.GetScope().GetCandidate()
	if candidate == "" || v.change == "" || len(review.GetObservationIds()) == 0 ||
		len(review.GetExpectationIds()) == 0 {
		return ruling{}, ErrUnsupported
	}
	j := &judgment{candidate: candidate, snapshot: v.snapshot, subject: NamedTest}
	if v.selected {
		j.subject = "the tests each member selected"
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
	return j.rule(receiver.GetObligation(), review.GetAssertion()), nil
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
			outcome, why := assess(t.name, t.actions, m.GetState(), obs.GetExitCode())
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

// results reads every output member m of the observation cites, checks it against its recorded digest and returns
// the tests it rules on with each terminal result go test reported for them. A selected verifier rules on each test a
// recorded command selected (selectedTests), by the stdout that command recorded before it; any other rules on
// NamedTest in every stdout.
func (v *verifier) results(
	ctx context.Context,
	observation string,
	m *v1.ProofRecord_Member,
	j *judgment,
) ([]tested, error) {
	var actions []string
	var stdout []byte
	var selected []tested
	for _, out := range m.GetOutputs() {
		page, err := v.get(ctx, stepmcp.ProofQuery{
			ObservationID: observation, Run: out.GetRun(), Kind: out.GetKind(), Name: out.GetName(),
		})
		if errors.Is(err, errUnread) {
			j.gapf("output %s of observation %s is not readable at snapshot %s", out.GetName(), observation, j.snapshot)
			continue
		}
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(page.GetArtifact())
		if hex.EncodeToString(sum[:]) != out.GetSha256() {
			j.gapf("output %s of observation %s does not match its recorded digest", out.GetName(), observation)
			continue
		}
		switch name := out.GetName(); {
		case strings.HasSuffix(name, "-stdout"):
			stdout = page.GetArtifact()
			actions = append(actions, resultsOf(stdout, NamedTest)...)
		case strings.HasSuffix(name, "-command") && v.selected:
			for _, test := range selectedTests(page.GetArtifact()) {
				selected = append(selected, tested{name: test, actions: resultsOf(stdout, test)})
			}
		}
	}
	if v.selected {
		return selected, nil
	}
	return []tested{{name: NamedTest, actions: actions}}, nil
}

// assess is the assertion's outcome in one member: test's single terminal result, which the member's state and the
// run's exit status must agree with.
func assess(test string, actions []string, state v1.ProofRecord_Outcome, exit int32) (outcome, why string) {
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

// Choose inspects the single required obligation on a fresh stage inventory.
// Selections with prior observation choices use a separate batch protocol.
func Choose(ctx context.Context, call Call, prompt string) (json.RawMessage, error) {
	snapshot, req, err := parse(prompt)
	if err != nil {
		return nil, err
	}
	if req.GetRequest().GetApplicability() != nil {
		v := verifier{call: call, change: req.GetScope().GetChange(), snapshot: snapshot}
		return v.applicability(ctx, req)
	}
	sel := req.GetRequest().GetSelection()
	if len(sel.GetObligationIds()) != 1 || len(sel.GetManifestIds()) != 1 {
		return nil, ErrUnsupported
	}
	v := verifier{call: call, change: req.GetScope().GetChange(), snapshot: snapshot}
	item, found, err := v.record(ctx, sel.ObligationIds[0])
	if err != nil {
		return nil, err
	}
	obligation := item.GetObligation()
	if !found || !obligation.GetRequired() || !proto.Equal(obligation.GetConsumer(), req.GetRequest().GetReceiver()) {
		return nil, errors.New("selection missing required receiver")
	}
	j := judgment{candidate: req.GetScope().GetCandidate(), snapshot: snapshot}
	if manifestErr := v.manifest(ctx, "requested", sel.ManifestIds[0], &j); manifestErr != nil {
		return nil, manifestErr
	}
	if len(j.gaps) > 0 {
		return nil, errors.New("missing live selection manifest")
	}
	if checkErr := v.expectationsPresent(ctx, obligation); checkErr != nil {
		return nil, checkErr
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

// applicability requires the observed manifest to cover this exact receiver.
// Evidence quality and test outcomes are separate review decisions.
func (v *verifier) applicability(ctx context.Context, req *v1.ProofRecord) (json.RawMessage, error) {
	app := req.GetRequest().GetApplicability()
	id := app.GetObservationId()
	rec, found, err := v.record(ctx, id)
	if err != nil {
		return nil, err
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
		return nil, readErr
	}
	if checkErr := v.compare(ctx, app, &j); checkErr != nil {
		return nil, checkErr
	}
	action, reason := succeeded, "The requested members ran against the same reviewed manifest at "+j.candidate
	if len(j.gaps) > 0 {
		action, reason = missing, strings.Join(j.gaps, ", ")
	}
	out, err := json.Marshal(
		map[string]string{"action": action, "status": done, "reason": reason, "basis": app.GetSourceManifestId()},
	)
	if err != nil {
		return nil, fmt.Errorf("applicability: %w", err)
	}
	return out, nil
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
