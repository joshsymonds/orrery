package planner

import (
	"encoding/json"
	jsonwire "encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/kinds"
)

// The planner grammar carries these objects as JSON strings. Check the wire
// fields on fresh returns only. Parse also reads historical and partial rows.
// Leave gate coverage, mandatory floors and the meaning of a skip to kinds.
func checkEncodedPlan(value json.RawMessage, ret Return) []string {
	var failures []string
	if ret.Verification != nil && strings.TrimSpace(*ret.Verification) != "" {
		var selection struct {
			Gates []struct {
				Gate   string `json:"gate"`
				Run    bool   `json:"run"`
				Reason string `json:"reason"`
			} `json:"gates"`
			Reproductions []kinds.ReproductionChoice `json:"reproductions"`
		}
		if err := jsonwire.Unmarshal(
			[]byte(*ret.Verification),
			&selection,
			jsonwire.RejectUnknownMembers(true),
		); err != nil {
			failures = append(failures, "verification: "+err.Error())
		}
	}
	var encoded struct {
		Verification json.RawMessage `json:"verification"`
		Tasks        []struct {
			Evidence string `json:"evidence"`
		} `json:"tasks"`
	}
	if err := jsonwire.Unmarshal(value, &encoded); err != nil {
		return append(failures, "planner return: "+err.Error())
	}
	if ret.Verification == nil && len(encoded.Verification) != 0 {
		failures = append(failures, "verification: omit or give a string")
	}
	for i, task := range encoded.Tasks {
		if err := checkEncodedEvidence(task.Evidence); err != nil {
			failures = append(failures, fmt.Sprintf("tasks[%d] evidence: %v", i, err))
		}
	}
	return failures
}

func checkEncodedEvidence(text string) error {
	var slice struct {
		Writer     string          `json:"writer"`
		Why        string          `json:"writer_reason"` //nolint:tagliatelle // The planner wire format uses snake case.
		Primary    evidence.Item   `json:"primary"`
		Additional []evidence.Item `json:"additional_evidence"` //nolint:tagliatelle // The planner wire format uses snake case.
	}
	// A null afterRelease would silently become false. Omission keeps its
	// ordinary default, including on additional items.
	booleans := jsonwire.UnmarshalFunc(func(raw []byte, dst *bool) error {
		if string(raw) == "null" {
			return errors.New("expected a boolean or omit the field")
		}
		if err := jsonwire.Unmarshal(raw, dst); err != nil {
			return fmt.Errorf("read boolean: %w", err)
		}
		return nil
	})
	if err := jsonwire.Unmarshal(
		[]byte(text),
		&slice,
		jsonwire.RejectUnknownMembers(true),
		jsonwire.WithUnmarshalers(booleans),
	); err != nil {
		return fmt.Errorf("read proof fields: %w", err)
	}
	return nil
}
