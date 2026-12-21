package kinds

import (
	"encoding/json"
	"strings"
)

// ReleaseStepSchema identifies effects that can succeed at an unchanged
// local HEAD. Commit facts come from the writing checks, including on resume.
const ReleaseStepSchema = `{"type":"object","additionalProperties":false,"properties":{` +
	`"status":{"type":"string","enum":["done","blocked"]},"evidence":{"type":"string"}},` +
	`"required":["status","evidence"]}`

// ReleaseJudgeSchema leaves uncovered to negative verdicts.
const ReleaseJudgeSchema = `{"type":"object","additionalProperties":false,"properties":{` +
	`"status":{"type":"string","enum":["done"]},"released":{"type":"boolean"},` +
	`"uncovered":{"type":"array","items":{"type":"string"}}},"required":["status","released"]}`

// ReleaseAnswerFailure checks restored fields without taking over the
// general step judge or judging the evidence. Older offers retain their rules.
func ReleaseAnswerFailure(schema string, raw json.RawMessage) string {
	switch schema {
	case ReleaseStepSchema:
		var step struct {
			Evidence string `json:"evidence"`
		}
		if json.Unmarshal(raw, &step) != nil || strings.TrimSpace(step.Evidence) == "" {
			return "Give evidence of the observed effect or the blocker."
		}
	case ReleaseJudgeSchema:
		var judge struct {
			Released  bool     `json:"released"`
			Uncovered []string `json:"uncovered"`
		}
		if json.Unmarshal(raw, &judge) != nil {
			return "Return released and list any uncovered postconditions."
		}
		if judge.Released && judge.Uncovered != nil {
			return "Omit uncovered when released, or set released false and name each gap."
		}
		if !judge.Released && len(judge.Uncovered) == 0 {
			return "Name each uncovered postcondition when released is false."
		}
		for _, gap := range judge.Uncovered {
			if strings.TrimSpace(gap) == "" {
				return "Name the uncovered postcondition instead of a blank entry."
			}
		}
	}
	return ""
}
