package delivery

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// reportBody is the retained capture: the reporter's complete observation and
// every byte it cites, by output name. encoding/json is the exchange's own
// decoding of the observation, writes struct fields in order and sorts map keys.
type reportBody struct {
	Observation *v1.ProofRecord_Observation `json:"observation"`
	Outputs     map[string][]byte           `json:"outputs"`
}

func encodeReport(body reportBody) (string, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("%w: encode report: %w", ErrInvalid, err)
	}
	return string(data), nil
}

// Report retains one ordinary shared check exactly as the reviewed reporter
// returned it. The measurement comes from discovery and the host Git identity, the attempt from
// the bound observation and the producer from the caller. Every expected member
// must be reported with its witness and evidence, and every cited output must
// arrive with its exact bytes. Any measured outcome is kept, including a failed
// or absent witness and a command that never exited: judging it belongs to the
// reviewer. The capture confers no credit.
func Report(
	id, producer string,
	auth proof.RunAuthority,
	run proof.RecipeRequest,
	git Candidate,
	obs *v1.ProofRecord_Observation,
	outputs map[string][]byte,
) (Capture, error) {
	m, err := CheckMeasurement(id, auth, run, git)
	if err != nil {
		return Capture{}, err
	}
	if blank(producer) {
		return Capture{}, fmt.Errorf("%w: report names no producer", ErrInvalid)
	}
	if checkErr := bound(run, obs); checkErr != nil {
		return Capture{}, checkErr
	}
	if checkErr := cited(obs, outputs); checkErr != nil {
		return Capture{}, checkErr
	}
	content, err := encodeReport(reportBody{Observation: obs, Outputs: outputs})
	if err != nil {
		return Capture{}, err
	}
	c := Capture{
		Observation: Observation{Measurement: m, Attempt: obs.AttemptId, Producer: producer, Artifact: Digest(content)},
		Content:     content,
	}
	// A judge reads only the retained form, so it must carry the observation unchanged.
	kept, _, err := ReadReport(c)
	if err != nil || !proto.Equal(kept, obs) {
		return Capture{}, errors.Join(fmt.Errorf("%w: observation does not survive retention", ErrInvalid), err)
	}
	return c, nil
}

// ReadReport gives a judge a private copy of the observation and the bytes it
// cites, after checking them against the receipt.
func ReadReport(c Capture) (*v1.ProofRecord_Observation, map[string][]byte, error) {
	if Digest(c.Content) != c.Artifact {
		return nil, nil, fmt.Errorf("capture of attempt %q differs from receipt: %w", c.Attempt, ErrCorrupt)
	}
	var body reportBody
	if err := json.Unmarshal([]byte(c.Content), &body); err != nil {
		return nil, nil, fmt.Errorf("%w: decode report: %w", ErrInvalid, err)
	}
	// Only the canonical encoding is a report. Re-encoding drops unknown
	// fields and repeated keys, and normalizes spacing.
	canonical, err := encodeReport(body)
	if err != nil {
		return nil, nil, err
	}
	if canonical != c.Content || blank(c.Attempt) || body.Observation.GetAttemptId() != c.Attempt {
		return nil, nil, fmt.Errorf("%w: capture is not the report of attempt %q", ErrInvalid, c.Attempt)
	}
	if checkErr := cited(body.Observation, body.Outputs); checkErr != nil {
		return nil, nil, checkErr
	}
	return body.Observation, body.Outputs, nil
}

// bound checks that obs answers run: its attempt, manifest and coverage, then
// each expected member in order with its witness, a reported outcome and evidence.
// The outcome itself may be anything the reporter measured.
func bound(run proof.RecipeRequest, obs *v1.ProofRecord_Observation) error {
	cov := obs.GetCoverage()
	switch {
	case obs == nil:
		return fmt.Errorf("%w: no observation", ErrInvalid)
	case blank(run.AttemptID) || obs.AttemptId != run.AttemptID:
		return fmt.Errorf("%w: observation of attempt %q for attempt %q", ErrInvalid, obs.AttemptId, run.AttemptID)
	case obs.ManifestId != run.Manifest.Digest:
		return fmt.Errorf("%w: observation of manifest %q for %q", ErrInvalid, obs.ManifestId, run.Manifest.Digest)
	case cov.GetKind() != run.Phase || cov.GetBasis() != run.Base ||
		!slices.Equal(cov.GetMembers(), run.Manifest.Coverage.Members):
		return fmt.Errorf("%w: observation covers %v, not the requested check", ErrInvalid, cov)
	case obs.Truncated || !reported(obs.Integrity):
		return fmt.Errorf("%w: incomplete observation, integrity %v", ErrInvalid, obs.Integrity)
	case len(obs.Members) != len(run.Expected):
		return fmt.Errorf("%w: %d members for %d expected", ErrInvalid, len(obs.Members), len(run.Expected))
	}
	return boundMembers(run.Expected, obs.Members)
}

func boundMembers(expected []proof.RecipeExpected, members []*v1.ProofRecord_Member) error {
	for i, item := range expected {
		m := members[i]
		if m.GetName() != item.Member || m.GetWitness() != item.Witness || !reported(m.GetState()) ||
			len(m.GetOutputs()) == 0 {
			return fmt.Errorf("%w: member %d does not report witness %s of %s with evidence", ErrInvalid, i,
				item.Witness, item.Member)
		}
	}
	return nil
}

// reported is any outcome the protocol defines, success or not.
func reported(o v1.ProofRecord_Outcome) bool {
	_, known := v1.ProofRecord_Outcome_name[int32(o)]
	return known && o != v1.ProofRecord_OUTCOME_UNSPECIFIED
}

// cited checks that outputs holds exactly the bytes obs cites, by name, length
// and SHA-256, and that each member cites only outputs of the observation.
func cited(obs *v1.ProofRecord_Observation, outputs map[string][]byte) error {
	if obs == nil {
		return fmt.Errorf("%w: no observation", ErrInvalid)
	}
	refs := make(map[string]*v1.ProofRecord_Output, len(obs.Outputs))
	for _, out := range obs.Outputs {
		if out == nil || out.Run != obs.AttemptId || !fs.ValidPath(out.Name) || out.Name == "." ||
			refs[out.Name] != nil || out.Size == nil || out.Integrity != v1.ProofRecord_OUTCOME_SUCCEEDED {
			return fmt.Errorf("%w: output %q is not a distinct intact artifact of attempt %q", ErrInvalid,
				out.GetName(), obs.AttemptId)
		}
		data, ok := outputs[out.Name]
		if !ok {
			return fmt.Errorf("output %s of attempt %q: %w", out.Name, obs.AttemptId, ErrMissing)
		}
		if int64(len(data)) != *out.Size || Digest(string(data)) != out.Sha256 {
			return fmt.Errorf("%w: output %s differs from its bytes", ErrInvalid, out.Name)
		}
		refs[out.Name] = out
	}
	if len(outputs) != len(refs) {
		return fmt.Errorf("%w: %d outputs retained for %d cited", ErrInvalid, len(outputs), len(refs))
	}
	return checkMemberOutputs(obs.Members, refs)
}

func checkMemberOutputs(members []*v1.ProofRecord_Member, refs map[string]*v1.ProofRecord_Output) error {
	for _, m := range members {
		for _, out := range m.GetOutputs() {
			if out == nil || !proto.Equal(refs[out.Name], out) {
				return fmt.Errorf("%w: member %s cites an output the observation does not hold", ErrInvalid,
					m.GetName())
			}
		}
	}
	return nil
}
