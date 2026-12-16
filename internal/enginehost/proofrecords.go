package enginehost

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/reviewedrecords"
)

// reviewedRecordsPrivate is the private path of the reviewed records stream. Only a mapping that approves this exact path as a
// returned output makes its return a records return. Any other path, however close, is an ordinary member.
const reviewedRecordsPrivate = reviewedMembersPrefix + reviewedrecords.Name

// reportOutputMissing reports whether the report marks an output missing with no digest. Such an output has no record and is
// a coverage gap, not an integrity failure.
func reportOutputMissing(out *v1.ProofRecord_Output) bool {
	return out.GetIntegrity() == proofMissing && out.GetSha256() == ""
}

// reviewedRecordsOutputs unpacks a records return's stream in memory and returns the payload of each report output that is
// not marked missing, keyed by name. The stream must be the return's sole member. It must hold exactly one record for each such
// output, whose size and digest match the report, and no other record. Every framing, name or duplicate failure is an integrity
// failure. Nothing is written and nothing is retained before the whole stream has passed.
func reviewedRecordsOutputs(outputs []*v1.ProofRecord_Output, members map[string][]byte) (map[string][]byte, error) {
	stream, present := members[reviewedrecords.Name]
	if !present || len(members) != 1 {
		return nil, fmt.Errorf("%w: records return must carry only %s", proof.ErrIntegrity, reviewedrecords.Name)
	}
	want := make(map[string]*v1.ProofRecord_Output)
	for _, out := range outputs {
		if reportOutputMissing(out) {
			continue
		}
		if _, dup := want[out.GetName()]; dup {
			return nil, fmt.Errorf("%w: report names %q twice", proof.ErrIntegrity, out.GetName())
		}
		want[out.GetName()] = out
	}
	payloads := make(map[string][]byte, len(want))
	err := reviewedrecords.Walk(stream, func(name string, payload []byte) error {
		out, expected := want[name]
		if !expected {
			return fmt.Errorf("%w: unexpected record %q", proof.ErrIntegrity, name)
		}
		if out.Size == nil || out.GetSize() != int64(len(payload)) || out.GetSha256() == "" ||
			fmt.Sprintf("%x", sha256.Sum256(payload)) != out.Sha256 {
			return fmt.Errorf("%w: record %q does not match the report", proof.ErrIntegrity, name)
		}
		payloads[name] = payload
		return nil
	})
	if errors.Is(err, reviewedrecords.ErrMalformed) {
		return nil, fmt.Errorf("%w: %w", proof.ErrIntegrity, err)
	}
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", reviewedrecords.Name, err)
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if _, ok := payloads[name]; !ok {
			return nil, fmt.Errorf("%w: no record for %q", proof.ErrIntegrity, name)
		}
	}
	return payloads, nil
}
