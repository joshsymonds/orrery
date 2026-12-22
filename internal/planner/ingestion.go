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
func checkEncodedPlan(value json.RawMessage, ret Return, legacy bool) []string {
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
		if err := decodePlanField(*ret.Verification, &selection, legacy); err != nil {
			failures = append(failures, "verification: "+err.Error())
		}
	}
	var encoded struct {
		Verification json.RawMessage `json:"verification"`
		Calls        string          `json:"question_calls"` //nolint:tagliatelle // Planner wire key.
		Gaps         string          `json:"unresolvable"`
		Tasks        []struct {
			Evidence string `json:"evidence"`
			Depends  string `json:"depends_on"` //nolint:tagliatelle // Planner wire key.
		} `json:"tasks"`
	}
	if err := jsonwire.Unmarshal(value, &encoded); err != nil {
		return append(failures, "planner return: "+err.Error())
	}
	if ret.Verification == nil && (legacy || len(encoded.Verification) != 0) {
		failures = append(failures, "verification: expected a string")
	}
	if !legacy {
		failures = append(failures, encodedActionRefusals(ret)...)
		failures = append(failures, encodedQuestionRefusals(ret)...)
		failures = append(failures, checkList("question_calls", encoded.Calls, new([]QuestionCall))...)
		failures = append(failures, checkList("unresolvable", encoded.Gaps, new([]Unresolvable))...)
	}
	for i, task := range encoded.Tasks {
		if strings.HasPrefix(strings.TrimSpace(task.Depends), "{") {
			var parsed Task
			readDependsOn(&parsed, task.Depends)
			if parsed.DependsOnError != "" {
				failures = append(failures, fmt.Sprintf("tasks[%d] depends_on: %s", i, parsed.DependsOnError))
			}
		} else if !legacy {
			failures = append(
				failures,
				checkList(fmt.Sprintf("tasks[%d] depends_on", i), task.Depends, new([]string))...)
		}
		if err := checkEncodedEvidence(task.Evidence, legacy); err != nil {
			failures = append(failures, fmt.Sprintf("tasks[%d] evidence: %v", i, err))
		}
	}
	return failures
}

func checkList(field, text string, dst any) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if err := decodeFields([]byte(text), dst); err != nil {
		return []string{field + ": " + err.Error()}
	}
	return nil
}

func checkEncodedEvidence(text string, legacy bool) error {
	var slice struct {
		Writer     string          `json:"writer"`
		Why        string          `json:"writer_reason"` //nolint:tagliatelle // The planner wire format uses snake case.
		Primary    evidence.Item   `json:"primary"`
		Additional []evidence.Item `json:"additional_evidence"` //nolint:tagliatelle // The planner wire format uses snake case.
	}
	return decodePlanField(text, &slice, legacy)
}

func decodePlanField(text string, dst any, legacy bool) error {
	if !legacy {
		return decodeFields([]byte(text), dst)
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
		dst,
		jsonwire.RejectUnknownMembers(true),
		jsonwire.WithUnmarshalers(booleans),
	); err != nil {
		return fmt.Errorf("read fields: %w", err)
	}
	return nil
}
