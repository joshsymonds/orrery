package kinds

import (
	"encoding/json"
)

// withPlanner records a planner turn for a batch and any conflict rounds. These fixtures exercise
// mandatory execution of all gates that are absent from the record.
func withPlanner(result string, rounds ...[2]int64) string {
	choice := Verification{Step: PlannedSource(plannedTurn()), Turn: 1, Deferred: DeferredToRelease}
	recorded := make([]RoundVerification, 0, len(rounds))
	for _, round := range rounds {
		recorded = append(recorded, RoundVerification{Task: round[0], Round: round[1], Verification: choice})
	}
	return withRecorded(result, &choice, recorded)
}

// withRecorded returns result with batch recorded as its verification, when it is not nil, and rounds as its round
// verifications. A result that is not a JSON object is returned as it is.
func withRecorded(result string, batch *Verification, rounds []RoundVerification) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(result), &fields) != nil {
		return result
	}
	if batch != nil {
		encoded, err := json.Marshal(batch)
		if err != nil {
			return result
		}
		fields["verification"] = encoded
	}
	if len(rounds) > 0 {
		encoded, err := json.Marshal(rounds)
		if err != nil {
			return result
		}
		fields["roundVerifications"] = encoded
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return result
	}
	return string(out)
}
