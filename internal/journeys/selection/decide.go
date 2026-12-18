// Package selection is the scripted verifier of the delivery journey's proof selection. It runs as the verifier role
// in a real read-only step session that enginehost.ProofModel.DecideSelections starts for a stage's inventory. That
// prompt pins a proof snapshot to the session, names the prefix of the stage's record IDs and closes with one row per
// pending selection. Decide reads each row's obligation, expectation and manifest, and every prior the row cites, with
// the session's own proof_get tool at the pinned snapshot. It checks them against the tiny project's declared proof
// and chooses per row: reuse of a prior run of the same measurement at the candidate when the obligation's policy
// allows it, and a fresh run otherwise. It judges only a batch selection. Every other request is refused with an
// error, as is a prompt or proof context that is malformed, incomplete or not the project's, so the step ends without
// a result.
package selection

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// ErrUnsupported refuses a request other than a batch selection, such as a review, an applicability or recovery
// ruling, or a single selection bound to its receiver.
var ErrUnsupported = errors.New("selection: the verifier judges only a batch selection of evidence")

var (
	// errMalformed refuses a prompt without its pinned snapshot, record prefix or rows.
	errMalformed = errors.New("selection: the prompt names no pinned snapshot, record prefix and rows")
	// errIncomplete refuses an inventory whose cited records the session does not answer at the pinned snapshot.
	errIncomplete = errors.New("selection: the proof context is incomplete")
	// errUndeclared refuses an inventory that does not match the project's declared proof.
	errUndeclared = errors.New("selection: the inventory does not match the project's declared proof")
)

const orreryBin = "/bin/orrery"

// declaration is one required obligation of the tiny project's .orrery/proofs.toml: its recipe, its witness and
// member, and the phases its scope covers.
type declaration struct {
	recipe, witness, member string
	phases                  []string
}

// declared returns the project's declaration of the obligation id. Each declared obligation names a witness and
// member of its own ID.
func declared(id string) (declaration, bool) {
	switch id {
	case "greeting-test":
		return declaration{recipe: "greeting", witness: id, member: id, phases: []string{"check"}}, true
	case "accepted-claim":
		return declaration{recipe: "claims", witness: id, member: id, phases: []string{"claim", "red", "green"}}, true
	default:
		return declaration{}, false
	}
}

// row is one pending selection as DecideSelections indexes it. Obligation, Expectation and Manifest are record IDs
// trimmed of the stage's prefix. Prior holds the full IDs of the evidence cited after them. DecideSelections writes
// the Go field names as keys, which encoding/json matches to these tags without regard to case.
type row struct {
	Index       int      `json:"index"`
	Obligation  string   `json:"obligation"`
	Expectation string   `json:"expectation"`
	Manifest    string   `json:"manifest"`
	Recipe      string   `json:"recipe"`
	Member      string   `json:"member"`
	Phase       string   `json:"phase"`
	Exclusion   bool     `json:"exclusion"`
	Fresh       bool     `json:"fresh"`
	Required    bool     `json:"required"`
	Always      bool     `json:"always"`
	Risks       []string `json:"risks"`
	Prior       []string `json:"prior"`
}

// choice is one row of the step's structured return, with the fields the selection schema requires and no others.
type choice struct {
	Index          int      `json:"index"`
	Action         string   `json:"action"`
	Reason         string   `json:"reason"`
	Observation    string   `json:"observation"`
	Basis          string   `json:"basis"`
	Uncertainties  []string `json:"uncertainties"`
	SeparateSample bool     `json:"separateSample"`
}

// answer is the step's structured return for a batch selection. The schema takes doubts per row, not for the batch.
type answer struct {
	Status  string   `json:"status"`
	Reason  string   `json:"reason"`
	Choices []choice `json:"choices"`
}

// Decide chooses evidence for every row of the batch selection the prompt asks for from reads made through call, and
// returns the step's structured return. It returns an error, and no choices, for a prompt that is malformed or asks
// for anything but a batch selection, for a proof context that is incomplete or not the project's, and when ctx ends.
func Decide(ctx context.Context, call Call, prompt string) (json.RawMessage, error) {
	v, rows, err := parse(prompt)
	if err != nil {
		return nil, err
	}
	v.call = call
	choices := make([]choice, 0, len(rows))
	for _, r := range rows {
		c, chooseErr := v.choose(ctx, r)
		if chooseErr != nil {
			return nil, chooseErr
		}
		choices = append(choices, c)
	}
	out, err := json.Marshal(answer{
		Status: "done", Choices: choices,
		Reason: fmt.Sprintf("Chose evidence for %d obligations at candidate %s from reads at snapshot %s.",
			len(choices), v.candidate, v.snapshot),
	})
	if err != nil {
		return nil, fmt.Errorf("selection: encode choices: %w", err)
	}
	return out, nil
}

var (
	// pinnedIndex matches the snapshot ProofModel pins in the prompt and the index page it read at that snapshot.
	pinnedIndex = regexp.MustCompile(`Snapshot (\S+) index (.*)$`)
	// recordPrefix matches the prefix DecideSelections trims from each row's record IDs.
	recordPrefix = regexp.MustCompile(`record IDs prepend (\S+/) `)
)

// parse returns a verifier pinned to the prompt's snapshot, change, candidate and record prefix, and the prompt's
// rows. ProofModel closes the prompt with three lines: the request in protobuf text, its citations and its evidence
// in JSON. A batch selection's request is an inventory summary without a receiver, and its evidence is the rows.
func parse(prompt string) (*verifier, []row, error) {
	lines := strings.Split(strings.TrimRight(prompt, "\n"), "\n")
	const tail = 3
	if len(lines) <= tail {
		return nil, nil, errMalformed
	}
	head, closing := lines[:len(lines)-tail], lines[len(lines)-tail:]
	text, isRequest := strings.CutPrefix(closing[0], "Request ")
	_, isCitations := strings.CutPrefix(closing[1], "Citations ")
	evidence, isEvidence := strings.CutPrefix(closing[2], "Evidence ")
	req := new(v1.ProofRecord)
	if !isRequest || !isCitations || !isEvidence || prototext.Unmarshal([]byte(text), req) != nil {
		return nil, nil, errMalformed
	}
	if req.GetRequest().GetSelection() == nil || req.GetRequest().GetReceiver() != nil {
		return nil, nil, ErrUnsupported
	}
	v := &verifier{change: req.GetScope().GetChange(), candidate: req.GetScope().GetCandidate()}
	prefixes := recordPrefix.FindAllStringSubmatch(strings.Join(head, "\n"), -1)
	if v.change == "" || v.candidate == "" || len(prefixes) != 1 {
		return nil, nil, errMalformed
	}
	v.prefix = prefixes[0][1]
	if v.snapshot = pinned(head); v.snapshot == "" {
		return nil, nil, errMalformed
	}
	rows, err := decodeRows(evidence)
	if err != nil {
		return nil, nil, err
	}
	return v, rows, nil
}

// pinned returns the snapshot of the last index line in head whose page was read at that snapshot, or "".
func pinned(head []string) string {
	for _, line := range slices.Backward(head) {
		match := pinnedIndex.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		index := new(v1.ProofsGetResponse)
		if prototext.Unmarshal([]byte(match[2]), index) != nil || index.GetSnapshot() != match[1] {
			return ""
		}
		return match[1]
	}
	return ""
}

// decodeRows decodes the evidence as exactly one non-empty JSON array of rows indexed from 1, each naming its records.
func decodeRows(evidence string) ([]row, error) {
	dec := json.NewDecoder(strings.NewReader(evidence))
	dec.DisallowUnknownFields()
	var rows []row
	if dec.Decode(&rows) != nil || len(rows) == 0 {
		return nil, errMalformed
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errMalformed
	}
	for i, r := range rows {
		if r.Index != i+1 || r.Obligation == "" || r.Expectation == "" || r.Manifest == "" {
			return nil, errMalformed
		}
	}
	return rows, nil
}

// verifier reads one Change's proof at one snapshot through the step session's proof_get.
type verifier struct {
	call                                Call
	change, candidate, snapshot, prefix string
}

// record reads the record id at the pinned snapshot. It returns errIncomplete when the session refuses the read,
// answers at another snapshot or for another Change, or holds no such record, and the context's error once ctx ends.
func (v *verifier) record(ctx context.Context, id string) (*v1.ProofRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("selection: proof_get %s: %w", id, err)
	}
	input, err := json.Marshal(stepmcp.ProofQuery{Change: v.change, Snapshot: v.snapshot, RecordID: id})
	if err != nil {
		return nil, fmt.Errorf("selection: encode proof_get input: %w", err)
	}
	out, err := v.call(input, orreryBin, "tool", "proof_get")
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("selection: proof_get %s: %w", id, ctxErr)
		}
		return nil, fmt.Errorf("%w: proof_get %s at snapshot %s: %w", errIncomplete, id, v.snapshot, err)
	}
	page := new(v1.ProofsGetResponse)
	if protojson.Unmarshal(bytes.TrimSpace(out), page) != nil || page.GetSnapshot() != v.snapshot {
		return nil, fmt.Errorf("%w: proof_get %s was not answered at snapshot %s", errIncomplete, id, v.snapshot)
	}
	i := slices.IndexFunc(page.GetRecords(), func(r *v1.ProofRecord) bool { return r.GetId() == id })
	if i < 0 || page.GetRecords()[i].GetScope().GetChange() != v.change {
		return nil, fmt.Errorf("%w: no record %s of %s at snapshot %s", errIncomplete, id, v.change, v.snapshot)
	}
	return page.GetRecords()[i], nil
}

// choose reads row r's records, checks them against the project's declaration and chooses its evidence.
func (v *verifier) choose(ctx context.Context, r row) (choice, error) {
	owed, decl, err := v.obligation(ctx, r)
	if err != nil {
		return choice{}, err
	}
	exp, err := v.expectation(ctx, r, owed, decl)
	if err != nil {
		return choice{}, err
	}
	measured, err := v.manifest(ctx, v.prefix+r.Manifest, decl)
	if err != nil {
		return choice{}, err
	}
	obligationID := owed.GetConsumer().GetObligation()
	c := choice{Index: r.Index, Action: "run", Uncertainties: []string{}, Basis: fmt.Sprintf(
		"Manifest %s runs recipe %s at candidate %s.", v.prefix+r.Manifest, decl.recipe, v.candidate)}
	why := "no cited prior is a successful run of the same measurement at this candidate"
	switch {
	case r.Fresh || r.Always:
		why = "its policy asks for a fresh run"
	case r.Exclusion:
		why = "the project declares it required, so a discovery exclusion is not taken as inapplicability"
	case len(r.Risks) > 0:
		why = "a fresh run measures its open risks: " + strings.Join(r.Risks, "; ")
	default:
		for _, prior := range r.Prior {
			basis, reusable, readErr := v.reusable(ctx, prior, measured, exp)
			if readErr != nil {
				return choice{}, readErr
			}
			if reusable {
				c.Action, c.Observation, c.Basis = "reuse", prior, basis
				c.Reason = fmt.Sprintf("Reuse %s for obligation %s, phase %s: it already measured candidate %s.",
					prior, obligationID, r.Phase, v.candidate)
				return c, nil
			}
		}
	}
	c.Reason = fmt.Sprintf("Run recipe %s for obligation %s, phase %s, at candidate %s: %s.",
		decl.recipe, obligationID, r.Phase, v.candidate, why)
	return c, nil
}

// obligation reads row r's obligation and returns it with its declaration when the project declares it, required,
// with the row's recipe and phase, for a receiver at the candidate.
func (v *verifier) obligation(ctx context.Context, r row) (*v1.ProofRecord_Obligation, declaration, error) {
	id := v.prefix + r.Obligation
	rec, err := v.record(ctx, id)
	if err != nil {
		return nil, declaration{}, err
	}
	owed := rec.GetObligation()
	decl, known := declared(owed.GetConsumer().GetObligation())
	if owed == nil || !known || !v.binds(r, owed, decl) {
		return nil, declaration{}, fmt.Errorf("%w: row %d's obligation %s (%q, recipe %q, phase %q)",
			errUndeclared, r.Index, id, owed.GetConsumer().GetObligation(), owed.GetRecipe(), r.Phase)
	}
	return owed, decl, nil
}

// binds reports whether owed is required with decl's recipe, for a receiver at the candidate in a phase decl covers,
// and agrees with row r on recipe, phase, policy and expectation.
func (v *verifier) binds(r row, owed *v1.ProofRecord_Obligation, decl declaration) bool {
	receiver := owed.GetConsumer()
	return owed.GetRequired() && r.Required && owed.GetRecipe() == decl.recipe && r.Recipe == decl.recipe &&
		receiver.GetPhase() == r.Phase && slices.Contains(decl.phases, r.Phase) &&
		owed.GetFresh() == r.Fresh && owed.GetAlways() == r.Always &&
		receiver.GetScope().GetChange() == v.change && receiver.GetScope().GetCandidate() == v.candidate &&
		slices.Contains(owed.GetExpectationIds(), v.prefix+r.Expectation)
}

// expectation reads row r's expectation and returns it when it binds the obligation's receiver to its declared
// witness and member.
func (v *verifier) expectation(ctx context.Context, r row, owed *v1.ProofRecord_Obligation, decl declaration) (
	*v1.ProofRecord_Expectation, error,
) {
	id := v.prefix + r.Expectation
	rec, err := v.record(ctx, id)
	if err != nil {
		return nil, err
	}
	exp := rec.GetExpectation()
	if exp == nil || !proto.Equal(exp.GetConsumer(), owed.GetConsumer()) || exp.GetWitness() != decl.witness ||
		exp.GetMember() != decl.member || r.Member != decl.member {
		return nil, fmt.Errorf("%w: row %d's expectation %s does not bind witness %s, member %s to its receiver",
			errUndeclared, r.Index, id, decl.witness, decl.member)
	}
	return exp, nil
}

// manifest reads the manifest id and returns it when it runs the declared recipe at the candidate.
func (v *verifier) manifest(ctx context.Context, id string, decl declaration) (*v1.ProofRecord_Manifest, error) {
	rec, err := v.record(ctx, id)
	if err != nil {
		return nil, err
	}
	m := rec.GetManifest()
	if m == nil || m.GetRecipe() != decl.recipe || !measures(m, v.candidate) {
		return nil, fmt.Errorf("%w: manifest %s does not run recipe %s at candidate %s",
			errUndeclared, id, decl.recipe, v.candidate)
	}
	return m, nil
}

// reusable reads the cited prior id and reports whether it is a complete, successful run at the candidate of the
// measurement the row's manifest describes, with the expected member succeeding for its witness. basis explains a
// reusable prior.
func (v *verifier) reusable(ctx context.Context, id string, measured *v1.ProofRecord_Manifest,
	exp *v1.ProofRecord_Expectation,
) (basis string, reusable bool, err error) {
	rec, err := v.record(ctx, id)
	if err != nil {
		return "", false, err
	}
	obs := rec.GetObservation()
	if rec.GetScope().GetCandidate() != v.candidate || !succeeded(obs, exp) {
		return "", false, nil
	}
	prior, err := v.record(ctx, obs.GetManifestId())
	if err != nil {
		return "", false, err
	}
	if !sameMeasurement(prior.GetManifest(), measured) {
		return "", false, nil
	}
	basis = fmt.Sprintf("Observation %s ran manifest %s: the recipe %s, argv, directory, environment and selection "+
		"bases of this row's manifest, at candidate %s. It exited 0 with integrity, and member %s succeeded for "+
		"witness %s.", id, obs.GetManifestId(), measured.GetRecipe(), v.candidate, exp.GetMember(), exp.GetWitness())
	return basis, true, nil
}

// succeeded reports whether obs is a complete run that exited 0 with integrity and reported exp's member succeeding
// for its witness.
func succeeded(obs *v1.ProofRecord_Observation, exp *v1.ProofRecord_Expectation) bool {
	member := func(m *v1.ProofRecord_Member) bool {
		return m.GetName() == exp.GetMember() && m.GetWitness() == exp.GetWitness() &&
			m.GetState() == v1.ProofRecord_OUTCOME_SUCCEEDED
	}
	return obs != nil && obs.ExitCode != nil && obs.GetExitCode() == 0 && !obs.GetTruncated() &&
		!obs.GetTimedOut() && obs.GetIntegrity() == v1.ProofRecord_OUTCOME_SUCCEEDED &&
		slices.ContainsFunc(obs.GetMembers(), member)
}

// measures reports whether m measured candidate as both the candidate and HEAD selection bases.
func measures(m *v1.ProofRecord_Manifest, candidate string) bool {
	bases := map[string]string{}
	for _, in := range m.GetSelectionBases() {
		bases[in.GetName()] = in.GetIdentity()
	}
	return bases["candidate"] == candidate && bases["HEAD"] == candidate
}

// sameMeasurement reports whether prior runs the same command in the same pinned environment over the same
// selection bases as current.
func sameMeasurement(prior, current *v1.ProofRecord_Manifest) bool {
	equal := func(a, b *v1.ProofRecord_Input) bool { return proto.Equal(a, b) }
	return prior != nil && prior.GetRecipe() == current.GetRecipe() &&
		slices.Equal(prior.GetArgv(), current.GetArgv()) && prior.GetDirectory() == current.GetDirectory() &&
		slices.EqualFunc(prior.GetEnvironment(), current.GetEnvironment(), equal) &&
		slices.EqualFunc(prior.GetSelectionBases(), current.GetSelectionBases(), equal)
}
